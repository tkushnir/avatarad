package main

import (
	"bytes"
	"crypto/md5" // #nosec G501
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/go-ldap/ldap/v3"
)

const (
	hashesPerEntry = 2
)

var (
	certsMu   sync.RWMutex
	certsInit = false
	rootCA    *x509.CertPool
	tlsConfig tls.Config
)

func prepareCerts() {
	certsMu.Lock()
	defer certsMu.Unlock()

	certsInit = true
	if !cfg.LdapSSL && !cfg.LdapTLS {
		tlsConfig = tls.Config{} // #nosec G402

		return
	}

	var err error

	rootCA, err = x509.SystemCertPool()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Unable to load system CA pool: %v\n", err)
		rootCA = x509.NewCertPool()
	}

	if len(cfg.CAcrtFile) != 0 {
		caCert, readErr := os.ReadFile(cfg.CAcrtFile)
		if readErr != nil {
			fmt.Fprintf(os.Stderr, "Unable to read CA certificate: %v\n", readErr)
		} else if ok := rootCA.AppendCertsFromPEM(caCert); !ok {
			fmt.Fprintf(os.Stderr, "Unable to add CA certificate\n")
		}
	}

	tlsConfig = tls.Config{
		InsecureSkipVerify: !cfg.LdapVerifyCert, // #nosec G402
		ServerName:         cfg.LdapServerFQDN,
		RootCAs:            rootCA,
	}
}

func currentTLSConfig() *tls.Config {
	certsMu.RLock()
	if certsInit {
		cloned := tlsConfig.Clone()
		certsMu.RUnlock()

		return cloned
	}
	certsMu.RUnlock()

	prepareCerts()

	certsMu.RLock()
	defer certsMu.RUnlock()

	return tlsConfig.Clone()
}

func getEntries() []*ldap.Entry {
	var (
		l   *ldap.Conn
		err error
	)

	tlsCfg := currentTLSConfig()
	ldapServPort := fmt.Sprintf("%s:%d", cfg.LdapServerFQDN, cfg.LdapPort)

	if cfg.LdapSSL {
		l, err = ldap.DialURL("ldaps://"+ldapServPort, ldap.DialWithTLSConfig(tlsCfg))
	} else {
		l, err = ldap.DialURL("ldap://" + ldapServPort)
	}
	panicIf(err, "while connecting to LDAP server "+ldapServPort)
	defer func() {
		err = l.Close()
		panicIf(err, "while closing connection to LDAP server "+ldapServPort)
	}()

	if !cfg.LdapSSL && cfg.LdapTLS {
		err = l.StartTLS(tlsCfg)
		panicIf(err, "while reconnecting to LDAP server "+ldapServPort+" using TLS")
	}

	err = l.Bind(cfg.LdapBindUser, cfg.LdapBindPasswd)
	panicIf(err, "while binding to LDAP server"+ldapServPort)

	searchRequest := ldap.NewSearchRequest(cfg.LdapUserBase,
		ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 0, 0, false,
		cfg.LdapUserFilter, []string{cfg.LdapEmailAttr, cfg.LdapAvatarAttr}, nil)

	sr, err := l.Search(searchRequest)
	panicIf(err, "while searching LDAP database")

	return sr.Entries
}

func storeLDAPEntry(next map[string]avatar, prev *ldapSnapshot, hash string, img []byte, now time.Time) {
	if prev != nil {
		if prevAv, ok := prev.entries[hash]; ok && !bytes.Equal(prevAv.Image, img) {
			renderCache.deleteByHash(hash)
		}
	}

	debugLog(hash + " → LDAP")
	next[hash] = avatar{
		Image:      img,
		LastUpdate: now,
	}
}

func fillHash() {
	entries := getEntries()
	now := time.Now()
	prev := ldapCache.Load()
	next := make(map[string]avatar, len(entries)*hashesPerEntry)

	for _, entry := range entries {
		mail := entry.GetAttributeValue(cfg.LdapEmailAttr)
		if len(mail) == 0 {
			continue
		}

		av := entry.GetRawAttributeValue(cfg.LdapAvatarAttr)
		if len(av) == 0 {
			continue
		}

		md5Hash := fmt.Sprintf("%x", md5.Sum([]byte(mail))) // #nosec G401
		storeLDAPEntry(next, prev, md5Hash, av, now)

		sha256Hash := fmt.Sprintf("%x", sha256.Sum256([]byte(mail)))
		storeLDAPEntry(next, prev, sha256Hash, av, now)
	}

	if prev != nil {
		for h := range prev.entries {
			if _, ok := next[h]; !ok {
				renderCache.deleteByHash(h)
			}
		}
	}

	ldapCache.Store(&ldapSnapshot{
		entries:   next,
		updatedAt: now,
	})
}
