package main

import (
	"bytes"
	"context"
	"crypto/md5" // #nosec G501
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-ldap/ldap/v3"
)

type tlsConfigKey struct {
	caFile     string
	serverName string
	verifyCert bool
	enabled    bool
}

const (
	hashesPerEntry     = 2
	ldapDialTimeoutSec = 5
	ldapPageSize       = 500
	ldapReqTimeoutSec  = 15
	ldapSearchTimeSec  = 15
	maxLDAPAvatarBytes = 4 * mebibyte
)

var (
	certsMu   sync.RWMutex
	certsInit = false
	certsKey  tlsConfigKey
	rootCA    *x509.CertPool
	tlsConfig tls.Config
)

func makeTLSConfigKey() tlsConfigKey {
	return tlsConfigKey{
		caFile:     cfg.CAcrtFile,
		serverName: cfg.LdapServerFQDN,
		verifyCert: cfg.LdapVerifyCert,
		enabled:    cfg.LdapSSL || cfg.LdapTLS,
	}
}

func loadRootCAPool() (*x509.CertPool, error) {
	if len(cfg.CAcrtFile) != 0 {
		caCert, readErr := os.ReadFile(cfg.CAcrtFile)
		if readErr != nil {
			currentLogger().Error("unable to read CA certificate", logKeyError, readErr)

			return nil, fmt.Errorf("unable to read CA certificate: %w", readErr)
		}

		pool := x509.NewCertPool()
		if ok := pool.AppendCertsFromPEM(caCert); !ok {
			currentLogger().Error("unable to add CA certificate")

			return nil, errors.New("unable to add CA certificate")
		}

		return pool, nil
	}

	pool, err := x509.SystemCertPool()
	if err != nil {
		currentLogger().Warn("unable to load system CA pool", logKeyError, err)

		return x509.NewCertPool(), nil
	}

	return pool, nil
}

func prepareCerts() error {
	certsMu.Lock()
	defer certsMu.Unlock()

	wantKey := makeTLSConfigKey()
	if !wantKey.enabled {
		certsInit = false
		certsKey = wantKey

		return nil
	}

	pool, err := loadRootCAPool()
	if err != nil {
		certsInit = false

		return err
	}

	rootCA = pool
	tlsConfig = tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: !cfg.LdapVerifyCert, // #nosec G402
		ServerName:         cfg.LdapServerFQDN,
		RootCAs:            rootCA,
	}
	certsKey = wantKey
	certsInit = true

	return nil
}

func currentTLSConfig() (*tls.Config, error) {
	wantKey := makeTLSConfigKey()

	certsMu.RLock()
	if certsInit && certsKey == wantKey {
		cloned := tlsConfig.Clone()
		certsMu.RUnlock()

		return cloned, nil
	}
	certsMu.RUnlock()

	if err := prepareCerts(); err != nil {
		return nil, err
	}

	certsMu.RLock()
	defer certsMu.RUnlock()

	return tlsConfig.Clone(), nil
}

func dialLDAP(ctx context.Context, ldapServPort string) (*ldap.Conn, error) {
	dialer := &net.Dialer{Timeout: ldapDialTimeoutSec * time.Second}

	if cfg.LdapSSL {
		tc, err := currentTLSConfig()
		if err != nil {
			return nil, fmt.Errorf("while preparing TLS for LDAP server %s: %w", ldapServPort, err)
		}

		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: tc}
		rawConn, err := tlsDialer.DialContext(ctx, "tcp", ldapServPort)
		if err != nil {
			return nil, fmt.Errorf("while connecting to LDAP server %s: %w", ldapServPort, err)
		}

		conn := ldap.NewConn(rawConn, true)
		conn.Start()

		return conn, nil
	}

	rawConn, err := dialer.DialContext(ctx, "tcp", ldapServPort)
	if err != nil {
		return nil, fmt.Errorf("while connecting to LDAP server %s: %w", ldapServPort, err)
	}

	conn := ldap.NewConn(rawConn, false)
	conn.Start()

	return conn, nil
}

func startLDAPTLS(l *ldap.Conn, ldapServPort string) error {
	if cfg.LdapSSL || !cfg.LdapTLS {
		return nil
	}

	tc, tlsErr := currentTLSConfig()
	if tlsErr != nil {
		return fmt.Errorf("while preparing StartTLS for LDAP server %s: %w", ldapServPort, tlsErr)
	}

	if err := l.StartTLS(tc); err != nil {
		return fmt.Errorf("while reconnecting to LDAP server %s using TLS: %w", ldapServPort, err)
	}

	return nil
}

func isLDAPAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isLDAPAttrChar(c byte) bool {
	return isLDAPAlpha(c) || (c >= '0' && c <= '9') || c == '-'
}

func isSimpleLDAPAttr(attr string) bool {
	if attr == "" || !isLDAPAlpha(attr[0]) {
		return false
	}

	for i := 1; i < len(attr); i++ {
		if !isLDAPAttrChar(attr[i]) {
			return false
		}
	}

	return true
}

func buildLDAPSearchFilter(userFilter, emailAttr, avatarAttr string) string {
	trimmed := strings.TrimSpace(userFilter)
	if trimmed == "" || !strings.HasPrefix(trimmed, "(") || !strings.HasSuffix(trimmed, ")") {
		return userFilter
	}

	if !isSimpleLDAPAttr(emailAttr) || !isSimpleLDAPAttr(avatarAttr) {
		return userFilter
	}

	return "(&" + trimmed + "(" + emailAttr + "=*)(" + avatarAttr + "=*))"
}

func extractPagingCookie(controls []ldap.Control) []byte {
	ctrl := ldap.FindControl(controls, ldap.ControlTypePaging)
	if pagingCtrl, ok := ctrl.(*ldap.ControlPaging); ok {
		return pagingCtrl.Cookie
	}

	return nil
}

func runPagedSearch(ctx context.Context, l *ldap.Conn, onEntry func(*ldap.Entry)) error {
	pagingCtrl := ldap.NewControlPaging(ldapPageSize)
	filter := buildLDAPSearchFilter(cfg.LdapUserFilter, cfg.LdapEmailAttr, cfg.LdapAvatarAttr)
	attrs := []string{cfg.LdapEmailAttr, cfg.LdapAvatarAttr}

	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("while searching LDAP database: %w", err)
		}

		searchRequest := ldap.NewSearchRequest(cfg.LdapUserBase,
			ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 0, ldapSearchTimeSec, false,
			filter, attrs, []ldap.Control{pagingCtrl})

		sr, err := l.Search(searchRequest)
		if err != nil {
			return fmt.Errorf("while searching LDAP database: %w", err)
		}

		for _, entry := range sr.Entries {
			onEntry(entry)
		}

		cookie := extractPagingCookie(sr.Controls)
		if len(cookie) == 0 {
			return nil
		}

		pagingCtrl.SetCookie(cookie)
	}
}

func streamLDAPEntries(ctx context.Context, onEntry func(*ldap.Entry)) error {
	ldapServPort := net.JoinHostPort(cfg.LdapServerFQDN, strconv.Itoa(cfg.LdapPort))

	l, err := dialLDAP(ctx, ldapServPort)
	if err != nil {
		return err
	}

	stopCancel := context.AfterFunc(ctx, func() {
		_ = l.Close()
	})
	defer func() {
		if stopCancel() {
			_ = l.Close()
		}
	}()

	l.SetTimeout(ldapReqTimeoutSec * time.Second)

	if err = startLDAPTLS(l, ldapServPort); err != nil {
		return err
	}

	if err = l.Bind(cfg.LdapBindUser, cfg.LdapBindPasswd); err != nil {
		return fmt.Errorf("while binding to LDAP server %s: %w", ldapServPort, err)
	}

	return runPagedSearch(ctx, l, onEntry)
}

func indexMailHashes(rawMail string, allowMD5 bool) []string {
	mail := strings.ToLower(strings.TrimSpace(rawMail))
	if len(mail) == 0 {
		return nil
	}

	hashes := make([]string, 0, hashesPerEntry)
	if allowMD5 {
		md5Sum := md5.Sum([]byte(mail)) // #nosec G401
		hashes = append(hashes, hex.EncodeToString(md5Sum[:]))
	}

	shaSum := sha256.Sum256([]byte(mail))
	hashes = append(hashes, hex.EncodeToString(shaSum[:]))

	return hashes
}

func storeLDAPEntry(next map[string]avatar, hash string, img []byte, now time.Time) {
	debugLogPair(hash, " → LDAP")
	next[hash] = avatar{
		Image:      img,
		LastUpdate: now,
	}
}

func collectEntryHashes(mails []string, allowMD5 bool) []string {
	hashes := make([]string, 0, len(mails)*hashesPerEntry)
	for _, rawMail := range mails {
		hashes = append(hashes, indexMailHashes(rawMail, allowMD5)...)
	}

	return hashes
}

func resolveLDAPAvatarBytes(dn string, hashes []string, av []byte, prev *ldapSnapshot) ([]byte, bool) {
	if prev != nil {
		for _, h := range hashes {
			if prevAv, ok := prev.entries[h]; ok && bytes.Equal(prevAv.Image, av) {
				return prevAv.Image, true
			}
		}
	}

	if !isDecodableAvatar(av) {
		currentLogger().Warn("skipping invalid LDAP avatar", "dn", dn)

		return nil, false
	}

	return bytes.Clone(av), true
}

func indexLDAPEntryWithPrev(entry *ldap.Entry, prev *ldapSnapshot, next map[string]avatar, now time.Time) {
	mails := entry.GetAttributeValues(cfg.LdapEmailAttr)
	if len(mails) == 0 {
		return
	}

	av := entry.GetRawAttributeValue(cfg.LdapAvatarAttr)
	if len(av) == 0 {
		return
	}

	if len(av) > maxLDAPAvatarBytes {
		currentLogger().Warn("skipping oversized LDAP avatar", "dn", entry.DN, "bytes", len(av))

		return
	}

	hashes := collectEntryHashes(mails, cfg.AllowMD5)
	if len(hashes) == 0 {
		return
	}

	img, ok := resolveLDAPAvatarBytes(entry.DN, hashes, av, prev)
	if !ok {
		return
	}

	for _, h := range hashes {
		storeLDAPEntry(next, h, img, now)
	}
}

func indexLDAPEntry(entry *ldap.Entry, next map[string]avatar, now time.Time) {
	indexLDAPEntryWithPrev(entry, nil, next, now)
}

func invalidateLDAPRenderCache(prev *ldapSnapshot, next map[string]avatar) {
	if prev == nil {
		return
	}

	for h, prevAv := range prev.entries {
		nextAv, ok := next[h]
		if !ok || !bytes.Equal(prevAv.Image, nextAv.Image) {
			renderCache.deleteByHash(h)
		}
	}

	for h := range next {
		if _, existed := prev.entries[h]; !existed {
			renderCache.deleteByHash(h)
			extKey := cacheKey{hash: h, size: rawAvatarKeySize}
			extCache.delete(extKey)
			extNegCache.delete(extKey)
		}
	}
}

func fillHashContext(ctx context.Context) error {
	prev := ldapCache.Load()
	initCap := 0
	if prev != nil {
		initCap = len(prev.entries)
	}

	now := time.Now()
	next := make(map[string]avatar, initCap)

	if err := streamLDAPEntries(ctx, func(entry *ldap.Entry) {
		indexLDAPEntryWithPrev(entry, prev, next, now)
	}); err != nil {
		metrics.ldapRefreshErrors.Add(1)

		return err
	}

	ldapCache.Store(&ldapSnapshot{
		entries:   next,
		updatedAt: now,
	})
	metrics.ldapRefreshTotal.Add(1)
	invalidateLDAPRenderCache(prev, next)

	return nil
}

func fillHash() error {
	return fillHashContext(context.Background())
}
