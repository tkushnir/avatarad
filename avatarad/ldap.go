package main

import (
	"bytes"
	"crypto/md5" // #nosec G501
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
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
			fmt.Fprintf(os.Stderr, "Unable to read CA certificate: %v\n", readErr)

			return nil, fmt.Errorf("unable to read CA certificate: %w", readErr)
		}

		pool := x509.NewCertPool()
		if ok := pool.AppendCertsFromPEM(caCert); !ok {
			fmt.Fprintf(os.Stderr, "Unable to add CA certificate\n")

			return nil, errors.New("unable to add CA certificate")
		}

		return pool, nil
	}

	pool, err := x509.SystemCertPool()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Unable to load system CA pool: %v\n", err)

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

func dialLDAP(ldapServPort string) (*ldap.Conn, error) {
	dialer := &net.Dialer{Timeout: ldapDialTimeoutSec * time.Second}

	if cfg.LdapSSL {
		tc, err := currentTLSConfig()
		if err != nil {
			return nil, fmt.Errorf("while preparing TLS for LDAP server %s: %w", ldapServPort, err)
		}

		conn, err := ldap.DialURL("ldaps://"+ldapServPort,
			ldap.DialWithDialer(dialer), ldap.DialWithTLSConfig(tc))
		if err != nil {
			return nil, fmt.Errorf("while connecting to LDAP server %s: %w", ldapServPort, err)
		}

		return conn, nil
	}

	conn, err := ldap.DialURL("ldap://"+ldapServPort, ldap.DialWithDialer(dialer))
	if err != nil {
		return nil, fmt.Errorf("while connecting to LDAP server %s: %w", ldapServPort, err)
	}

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

func getEntries() ([]*ldap.Entry, error) {
	ldapServPort := net.JoinHostPort(cfg.LdapServerFQDN, strconv.Itoa(cfg.LdapPort))

	l, err := dialLDAP(ldapServPort)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := l.Close(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "while closing connection to LDAP server %s: %v\n", ldapServPort, closeErr)
		}
	}()

	l.SetTimeout(ldapReqTimeoutSec * time.Second)

	if err = startLDAPTLS(l, ldapServPort); err != nil {
		return nil, err
	}

	if err = l.Bind(cfg.LdapBindUser, cfg.LdapBindPasswd); err != nil {
		return nil, fmt.Errorf("while binding to LDAP server %s: %w", ldapServPort, err)
	}

	searchRequest := ldap.NewSearchRequest(cfg.LdapUserBase,
		ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 0, ldapSearchTimeSec, false,
		cfg.LdapUserFilter, []string{cfg.LdapEmailAttr, cfg.LdapAvatarAttr}, nil)

	sr, err := l.SearchWithPaging(searchRequest, ldapPageSize)
	if err != nil {
		return nil, fmt.Errorf("while searching LDAP database: %w", err)
	}

	return sr.Entries, nil
}

func indexMailHashes(rawMail string, allowMD5 bool) []string {
	mail := strings.ToLower(strings.TrimSpace(rawMail))
	if len(mail) == 0 {
		return nil
	}

	hashes := make([]string, 0, hashesPerEntry)
	if allowMD5 {
		hashes = append(hashes, fmt.Sprintf("%x", md5.Sum([]byte(mail)))) // #nosec G401
	}

	hashes = append(hashes, fmt.Sprintf("%x", sha256.Sum256([]byte(mail))))

	return hashes
}

func storeLDAPEntry(next map[string]avatar, hash string, img []byte, now time.Time) {
	debugLog(hash + " → LDAP")
	next[hash] = avatar{
		Image:      img,
		LastUpdate: now,
	}
}

func indexLDAPEntry(
	entry *ldap.Entry,
	next map[string]avatar,
	knownNoPhoto map[string]struct{},
	now time.Time,
) {
	mails := entry.GetAttributeValues(cfg.LdapEmailAttr)
	if len(mails) == 0 {
		return
	}

	av := entry.GetRawAttributeValue(cfg.LdapAvatarAttr)
	if len(av) > maxLDAPAvatarBytes {
		fmt.Fprintf(os.Stderr, "Skipping oversized LDAP avatar (%d bytes) for %s\n", len(av), entry.DN)
		av = nil
	}

	for _, rawMail := range mails {
		for _, h := range indexMailHashes(rawMail, cfg.AllowMD5) {
			if len(av) == 0 {
				knownNoPhoto[h] = struct{}{}

				continue
			}

			storeLDAPEntry(next, h, av, now)
		}
	}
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
}

func fillHash() error {
	entries, err := getEntries()
	if err != nil {
		return err
	}

	now := time.Now()
	prev := ldapCache.Load()
	next := make(map[string]avatar, len(entries)*hashesPerEntry)
	knownNoPhoto := make(map[string]struct{})

	for _, entry := range entries {
		indexLDAPEntry(entry, next, knownNoPhoto, now)
	}

	ldapCache.Store(&ldapSnapshot{
		entries:      next,
		knownNoPhoto: knownNoPhoto,
		updatedAt:    now,
	})
	invalidateLDAPRenderCache(prev, next)

	return nil
}
