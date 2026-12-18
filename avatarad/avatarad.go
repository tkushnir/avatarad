// Main package for avatarad service
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/caarlos0/env/v11"
	"golang.org/x/image/draw"
	"golang.org/x/sync/singleflight"
)

type config struct {
	CAcrtFile              string `env:"LDAP_SSL_CACERT_FILE"`
	LdapServerFQDN         string `env:"LDAP_SERVER_FQDN,required"`
	LdapPort               int    `env:"LDAP_PORT"                   envDefault:"636"`
	LdapSSL                bool   `env:"LDAP_SSL"                    envDefault:"true"`
	LdapTLS                bool   `env:"LDAP_TLS"                    envDefault:"false"`
	LdapVerifyCert         bool   `env:"LDAP_VERIFY_CERT"            envDefault:"true"`
	LdapBindUser           string `env:"LDAP_BIND_USER,required"`
	LdapBindPasswd         string `env:"LDAP_BIND_PASSWORD,required"`
	LdapUserBase           string `env:"LDAP_USER_BASE,required"`
	LdapUserFilter         string `env:"LDAP_USER_FILTER"            envDefault:"(objectclass=inetOrgPerson)"`
	LdapAvatarAttr         string `env:"LDAP_AVATAR_ATTRIBUTE"       envDefault:"jpegPhoto"`
	LdapEmailAttr          string `env:"LDAP_EMAIL_ATTRIBUTE"        envDefault:"mail"`
	GravatarEnabled        bool   `env:"GRAVATAR_ENABLED"            envDefault:"false"`
	GravatarURL            string `env:"GRAVATAR_URL"                envDefault:"https://secure.gravatar.com/avatar"`
	GravatarRPS            int    `env:"GRAVATAR_RPS"                envDefault:"30"`
	ListenAddr             string `env:"LISTEN_ADDR"                 envDefault:":8080"`
	AllowMD5               bool   `env:"ALLOW_MD5"                   envDefault:"true"`
	VersionEndpointEnabled bool   `env:"VERSION_ENDPOINT_ENABLED"    envDefault:"true"`
	MetricsEndpointEnabled bool   `env:"METRICS_ENDPOINT_ENABLED"    envDefault:"false"`
	Debug                  bool   `env:"DEBUG"                       envDefault:"false"`
	LogLevel               string `env:"LOG_LEVEL"`
	LogFormat              string `env:"LOG_FORMAT"                  envDefault:"text"`

	CacheTTL              time.Duration `env:"CACHE_TTL"               envDefault:"30m"`
	CacheMaxEntries       int           `env:"CACHE_MAX_ENTRIES"       envDefault:"4096"`
	CacheMaxBytes         int           `env:"CACHE_MAX_BYTES"         envDefault:"67108864"`
	MaxConcurrentRenders  int           `env:"MAX_CONCURRENT_RENDERS"  envDefault:"16"`
	MaxConcurrentGravatar int           `env:"MAX_CONCURRENT_GRAVATAR" envDefault:"16"`
}

type service struct {
	httpServer *http.Server
	Running    chan struct{}
	stopCh     chan struct{}
	stopOnce   sync.Once
	wg         sync.WaitGroup
}

type avatar struct {
	Image      []byte
	LastUpdate time.Time
}

type extFetchResult struct {
	av        avatar
	isDefault bool
	transient bool
}

type extBytesResult struct {
	data      []byte
	isDefault bool
	cacheable bool
	transient bool
}

type avatarResult struct {
	item    cacheItem
	status  int
	noStore bool
}

type cachedGravatarURL struct {
	raw  string
	base string
}

type pngBufferPool struct {
	pool sync.Pool
}

type versionResponse struct {
	Version string `json:"version"`
}

type gravatarStatus uint8

type avatarQueryParamKind uint8

type avatarQueryParams struct {
	size         int
	defaultParam string
	forceDefault bool
	rating       string
	initials     string
	name         string
}

const (
	gravatarTransientErr gravatarStatus = iota
	gravatarNotFound
	gravatarFound
)

const (
	queryParamUnknown avatarQueryParamKind = iota
	queryParamSize
	queryParamDefault
	queryParamForceDefault
	queryParamRating
	queryParamInitials
	queryParamName
)

const (
	acceptHeaderValue        = "image/jpeg, image/png"
	asciiTableSize           = 256
	avatarCacheControl       = "public, max-age=1800"
	cacheControlHeader       = "Cache-Control"
	contentLengthHeader      = "Content-Length"
	contentType              = "Content-Type"
	contentTypeOptionsHeader = "X-Content-Type-Options"
	contentTypeOptionsValue  = "nosniff"
	cspHeader                = "Content-Security-Policy"
	cspValue                 = "default-src 'none'; frame-ancestors 'none'"
	defaultAvatarSize        = 80
	defaultCacheHash         = "default"
	defaultCacheTTL          = 30 * time.Minute
	defaultGravatarRPS       = 30
	defaultIdleTimeout       = 60
	defaultJpegQuality       = 90
	defaultMaxHeaderSize     = 16 * kibibyte
	defaultNegCacheMaxMem    = mebibyte
	defaultParam404          = "404"
	defaultParamBlank        = "blank"
	defaultParamColor        = "color"
	defaultParamIdenticon    = "identicon"
	defaultParamInitials     = "initials"
	defaultParamMM           = "mm"
	defaultParamMP           = "mp"
	defaultParamMonsterID    = "monsterid"
	defaultParamRetro        = "retro"
	defaultParamRobohash     = "robohash"
	defaultParamWavatar      = "wavatar"
	defaultReadTimeout       = 5
	defaultTimeout           = 3
	defaultWriteTimeout      = 10
	exitCodeError            = 1
	forceDefaultYes          = "y"
	formatJPEG               = "jpeg"
	formatPNG                = "png"
	frameOptionsHeader       = "X-Frame-Options"
	frameOptionsValue        = "DENY"
	healthzBody              = "OK"
	healthzBodyLen           = "2"
	idleConnTimeoutSec       = 90
	initialBufCap            = 8 * kibibyte
	ldapRetryBackoffSec      = 30
	logCached                = " → cached"
	logDefault               = " → default"
	logFormatJSON            = "json"
	logFormatText            = "text"
	logGravatar              = " → Gravatar"
	logKeyError              = "error"
	logMissGravatar          = " × Gravatar"
	logMissLDAP              = " × LDAP"
	maxAvatarSize            = 2048
	maxConcurrentGravatar    = 16
	maxConcurrentRenders     = 16
	maxDrainBytes            = 4 * kibibyte
	maxIdleConns             = 128
	maxIdleConnsPerHost      = 32
	maxPooledBufCap          = 256 * kibibyte
	maxRawAvatarBytes        = 4 * mebibyte
	maxSourceDim             = 4096
	maxSourcePixels          = maxSourceDim * maxSourceDim
	md5HexLen                = 32
	minAvatarSize            = 1
	minRefreshMs             = 50
	noCacheControlValue      = "no-cache, no-store, no-transform, must-revalidate, private, max-age=0"
	noStoreCacheControl      = "no-store"
	notReadyBody             = "NOT READY"
	notReadyBodyLen          = "9"
	periodicSkipDivisor      = 2
	plainTextContentType     = "text/plain"
	refreshDivisor           = 2
	serverPort               = ":8080"
	sfLDAPKey                = "ldap-refresh"
	sha256HexLen             = 64
)

var (
	cfg = config{
		GravatarRPS:            defaultGravatarRPS,
		ListenAddr:             serverPort,
		AllowMD5:               true,
		VersionEndpointEnabled: true,
		CacheTTL:               defaultCacheTTL,
		CacheMaxEntries:        defaultCacheMaxEntries,
		CacheMaxBytes:          defaultCacheMaxBytes,
		MaxConcurrentRenders:   maxConcurrentRenders,
		MaxConcurrentGravatar:  maxConcurrentGravatar,
	}
	//go:embed media/default.png
	defaultAvatar    []byte
	appLogger        atomic.Pointer[slog.Logger]
	debugEnabled     atomic.Bool
	exitFunc         = os.Exit
	ldapCache        atomic.Pointer[ldapSnapshot]
	gravatarURLCache atomic.Pointer[cachedGravatarURL]
	lastLDAPFailNano atomic.Int64
	extCache         = newShardedCache(defaultCacheMaxEntries, defaultCacheMaxBytes, defaultMaxItemBytes)
	extNegCache      = newShardedCache(defaultCacheMaxEntries, defaultNegCacheMaxMem, defaultMaxItemBytes)
	renderCache      = newShardedCache(defaultCacheMaxEntries, defaultCacheMaxBytes, defaultMaxItemBytes)
	gravatarLimiter  = newTokenBucket(defaultGravatarRPS)
	gravatarSem      = make(chan struct{}, maxConcurrentGravatar)
	renderSem        = make(chan struct{}, maxConcurrentRenders)
	byteBufPool      sync.Pool
	pngBufPool       pngBufferPool
	pngEnc           = png.Encoder{BufferPool: &pngBufPool}
	sfLDAP           singleflight.Group
	sfFetch          singleflight.Group
	sfRender         singleflight.Group
	maxTime          time.Duration
	pkgVersion       string
	epoch            = time.Unix(0, 0).Format(time.RFC1123)
	errNotFound      = errors.New("avatar not found")
	errRenderBusy    = errors.New("avatar render queue busy")
	errTempNotFound  = errors.New("avatar temporarily not found")
)

var gravatarClient = &http.Client{
	Timeout: defaultTimeout * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
	Transport: &http.Transport{
		ForceAttemptHTTP2:     true,
		DisableCompression:    true,
		MaxIdleConns:          maxIdleConns,
		MaxIdleConnsPerHost:   maxIdleConnsPerHost,
		IdleConnTimeout:       idleConnTimeoutSec * time.Second,
		TLSHandshakeTimeout:   defaultTimeout * time.Second,
		ResponseHeaderTimeout: defaultTimeout * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	},
}

var hexCharTable = [asciiTableSize]byte{
	'0': '0', '1': '1', '2': '2', '3': '3',
	'4': '4', '5': '5', '6': '6', '7': '7',
	'8': '8', '9': '9',
	'a': 'a', 'b': 'b', 'c': 'c', 'd': 'd', 'e': 'e', 'f': 'f',
	'A': 'a', 'B': 'b', 'C': 'c', 'D': 'd', 'E': 'e', 'F': 'f',
}

func (p *pngBufferPool) Get() *png.EncoderBuffer {
	if buf, ok := p.pool.Get().(*png.EncoderBuffer); ok {
		return buf
	}

	return nil
}

func (p *pngBufferPool) Put(b *png.EncoderBuffer) {
	p.pool.Put(b)
}

func acquireBuffer() *bytes.Buffer {
	if buf, ok := byteBufPool.Get().(*bytes.Buffer); ok {
		buf.Reset()

		return buf
	}

	return bytes.NewBuffer(make([]byte, 0, initialBufCap))
}

func releaseBuffer(buf *bytes.Buffer) {
	if buf.Cap() <= maxPooledBufCap {
		buf.Reset()
		byteBufPool.Put(buf)
	}
}

func currentLogger() *slog.Logger {
	if l := appLogger.Load(); l != nil {
		return l
	}

	return slog.Default()
}

func parseLogLevel(raw string, debug bool) (slog.Level, error) {
	level := strings.ToLower(strings.TrimSpace(raw))
	if level == "" {
		if debug {
			return slog.LevelDebug, nil
		}

		return slog.LevelInfo, nil
	}

	switch level {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case logKeyError:
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid LOG_LEVEL %q: must be debug, info, warn, or error", raw)
	}
}

func newLogger(w io.Writer, level slog.Level, rawFormat string) (*slog.Logger, error) {
	opts := &slog.HandlerOptions{Level: level}

	switch strings.ToLower(strings.TrimSpace(rawFormat)) {
	case "", logFormatText:
		return slog.New(slog.NewTextHandler(w, opts)), nil
	case logFormatJSON:
		return slog.New(slog.NewJSONHandler(w, opts)), nil
	default:
		return nil, fmt.Errorf("invalid LOG_FORMAT %q: must be text or json", rawFormat)
	}
}

func configureLogger(w io.Writer) error {
	level, err := parseLogLevel(cfg.LogLevel, cfg.Debug)
	if err != nil {
		return err
	}

	l, err := newLogger(w, level, cfg.LogFormat)
	if err != nil {
		return err
	}

	appLogger.Store(l)
	debugEnabled.Store(level <= slog.LevelDebug)
	slog.SetDefault(l)

	return nil
}

func debugLog(msg string) {
	if !debugEnabled.Load() {
		return
	}

	currentLogger().Debug(msg)
}

func debugLogPair(prefix, suffix string) {
	if !debugEnabled.Load() {
		return
	}

	currentLogger().Debug(prefix + suffix)
}

func resetCaches() {
	ldapCache.Store(nil)
	gravatarURLCache.Store(nil)
	lastLDAPFailNano.Store(0)
	extCache.clear()
	extNegCache.clear()
	renderCache.clear()
	gravatarLimiter.reset()
}

func purgeExpiredCaches(now time.Time) {
	renderCache.purgeExpired(now)
	extCache.purgeExpired(now)
	extNegCache.purgeExpired(now)
}

func writeNoCacheHeaders(w http.ResponseWriter) {
	hdr := w.Header()
	hdr.Set("Expires", epoch)
	hdr.Set(cacheControlHeader, noCacheControlValue)
	hdr.Set("Pragma", "no-cache")
	hdr.Set("X-Accel-Expires", "0")
}

func writeSecurityHeaders(w http.ResponseWriter) {
	hdr := w.Header()
	hdr.Set(contentTypeOptionsHeader, contentTypeOptionsValue)
	hdr.Set(frameOptionsHeader, frameOptionsValue)
	hdr.Set(cspHeader, cspValue)
}

func ensureReadMethod(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeSecurityHeaders(w)
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)

		return false
	}

	return true
}

func refreshInterval() time.Duration {
	minInterval := minRefreshMs * time.Millisecond
	if maxTime <= 0 {
		return defaultTimeout * time.Second
	}

	return max(minInterval, maxTime/refreshDivisor)
}

func nextRefreshDelay(base time.Duration, failed bool) time.Duration {
	if !failed {
		return base
	}

	return min(base, ldapRetryBackoffSec*time.Second)
}

func shouldRetryLDAP(now time.Time) bool {
	lastFail := lastLDAPFailNano.Load()
	if lastFail == 0 {
		return true
	}

	return now.Sub(time.Unix(0, lastFail)) >= ldapRetryBackoffSec*time.Second
}

func shouldSkipLDAPRefresh(cur *ldapSnapshot, expected *ldapSnapshot, force bool, minAge time.Duration) bool {
	if cur == nil {
		return false
	}

	if expected != nil && cur != expected {
		return true
	}

	if minAge > 0 && time.Since(cur.updatedAt) < minAge {
		return true
	}

	return !force && time.Since(cur.updatedAt) <= maxTime
}

func doRefreshLDAP(ctx context.Context, expected *ldapSnapshot, force bool, minAge time.Duration) error {
	_, err, _ := sfLDAP.Do(sfLDAPKey, func() (any, error) {
		if shouldSkipLDAPRefresh(ldapCache.Load(), expected, force, minAge) {
			return struct{}{}, nil
		}

		if fillErr := fillHashContext(ctx); fillErr != nil {
			if ctx.Err() == nil {
				lastLDAPFailNano.Store(time.Now().UnixNano())
			}

			return struct{}{}, fillErr
		}

		lastLDAPFailNano.Store(0)

		return struct{}{}, nil
	})

	return err
}

func refreshLDAPContext(ctx context.Context, force bool) error {
	return doRefreshLDAP(ctx, nil, force, 0)
}

func refreshLDAP(force bool) error {
	return refreshLDAPContext(context.Background(), force)
}

func safeRefreshLDAPContext(ctx context.Context) bool {
	minAge := refreshInterval() / periodicSkipDivisor
	if err := doRefreshLDAP(ctx, nil, true, minAge); err != nil {
		if ctx.Err() == nil {
			currentLogger().Error("LDAP background refresh failed", logKeyError, err)
		}

		return false
	}

	return true
}

func newService() *service {
	mux := http.NewServeMux()

	mux.HandleFunc("/version", versionHandler)
	mux.HandleFunc("/healthz", healthzHandler)
	mux.HandleFunc("/readyz", readyzHandler)
	mux.HandleFunc("/metrics", metricsHandler)
	mux.HandleFunc("/avatar/", avatarHandler)

	addr := cfg.ListenAddr
	if addr == "" {
		addr = serverPort
	}

	return &service{
		httpServer: &http.Server{
			Addr:              addr,
			Handler:           mux,
			MaxHeaderBytes:    defaultMaxHeaderSize,
			ReadHeaderTimeout: defaultTimeout * time.Second,
			ReadTimeout:       defaultReadTimeout * time.Second,
			WriteTimeout:      defaultWriteTimeout * time.Second,
			IdleTimeout:       defaultIdleTimeout * time.Second,
		},
		Running: make(chan struct{}),
		stopCh:  make(chan struct{}),
	}
}

func (s *service) startBackgroundRefreshContext(parentCtx context.Context) {
	s.wg.Go(func() {
		stopCtx, stopCancel := context.WithCancel(parentCtx)
		defer stopCancel()

		go func() {
			select {
			case <-s.stopCh:
				stopCancel()
			case <-stopCtx.Done():
			}
		}()

		timer := time.NewTimer(refreshInterval())
		defer timer.Stop()

		for {
			select {
			case <-stopCtx.Done():
				return
			case <-timer.C:
				purgeExpiredCaches(time.Now())
				failed := !safeRefreshLDAPContext(stopCtx)
				if stopCtx.Err() != nil {
					return
				}

				timer.Reset(nextRefreshDelay(refreshInterval(), failed))
			}
		}
	})
}

func (s *service) startBackgroundRefresh() {
	s.startBackgroundRefreshContext(context.Background())
}

func (s *service) runContext(ctx context.Context) error {
	s.startBackgroundRefreshContext(ctx)
	close(s.Running)
	err := s.httpServer.ListenAndServe()

	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()

	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}

func (s *service) run() error {
	return s.runContext(context.Background())
}

func (s *service) shutdown(ctx context.Context) error {
	s.stopOnce.Do(func() { close(s.stopCh) })

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultTimeout*time.Second)
	defer cancel()

	err := s.httpServer.Shutdown(shutdownCtx)
	s.wg.Wait()

	return err
}

func runWithContext(ctx context.Context, svc *service) error {
	errCh := make(chan error, 1)
	go func() {
		errCh <- svc.runContext(ctx)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		<-svc.Running
		if shutErr := svc.shutdown(ctx); shutErr != nil {
			return shutErr
		}

		return <-errCh
	}
}

func applyRuntimeConfig() error {
	if cfg.CacheTTL <= 0 {
		return errors.New("CACHE_TTL must be positive")
	}

	if cfg.CacheMaxEntries <= 0 {
		return errors.New("CACHE_MAX_ENTRIES must be positive")
	}

	if cfg.CacheMaxBytes <= 0 {
		return errors.New("CACHE_MAX_BYTES must be positive")
	}

	if cfg.MaxConcurrentRenders <= 0 {
		return errors.New("MAX_CONCURRENT_RENDERS must be positive")
	}

	if cfg.MaxConcurrentGravatar <= 0 {
		return errors.New("MAX_CONCURRENT_GRAVATAR must be positive")
	}

	maxTime = cfg.CacheTTL
	extCache.reconfigure(cfg.CacheMaxEntries, cfg.CacheMaxBytes, defaultMaxItemBytes)
	extNegCache.reconfigure(cfg.CacheMaxEntries, defaultNegCacheMaxMem, defaultMaxItemBytes)
	renderCache.reconfigure(cfg.CacheMaxEntries, cfg.CacheMaxBytes, defaultMaxItemBytes)
	gravatarSem = make(chan struct{}, cfg.MaxConcurrentGravatar)
	renderSem = make(chan struct{}, cfg.MaxConcurrentRenders)

	return nil
}

func runMain() error {
	if err := env.Parse(&cfg); err != nil {
		return fmt.Errorf("reading configuration: %w", err)
	}

	if err := configureLogger(os.Stderr); err != nil {
		return fmt.Errorf("configuring logger: %w", err)
	}

	if err := applyRuntimeConfig(); err != nil {
		return fmt.Errorf("applying runtime configuration: %w", err)
	}

	if cfg.GravatarEnabled {
		baseURL, urlErr := validateGravatarURL(cfg.GravatarURL)
		if urlErr != nil {
			return fmt.Errorf("validating Gravatar URL: %w", urlErr)
		}

		if strings.HasPrefix(baseURL, "http://") {
			currentLogger().Warn("GRAVATAR_URL uses unencrypted HTTP; prefer HTTPS", "url", baseURL)
		}
	}

	resetCaches()
	if err := fillHash(); err != nil {
		return fmt.Errorf("loading LDAP avatars: %w", err)
	}

	svc := newService()
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	currentLogger().Info("starting avatarad", "addr", svc.httpServer.Addr, "version", pkgVersion)
	if err := runWithContext(sigCtx, svc); err != nil {
		return err
	}

	currentLogger().Info("avatarad stopped")

	return nil
}

func main() {
	if err := runMain(); err != nil {
		currentLogger().Error("avatarad exited with error", logKeyError, err)
		exitFunc(exitCodeError)
	}
}

func versionHandler(w http.ResponseWriter, r *http.Request) {
	if w == nil || r == nil {
		return
	}

	writeNoCacheHeaders(w)
	writeSecurityHeaders(w)

	if !cfg.VersionEndpointEnabled {
		w.WriteHeader(http.StatusNotFound)

		return
	}

	if !ensureReadMethod(w, r) {
		return
	}

	w.Header().Set(contentType, "application/json; charset=utf-8")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)

		return
	}

	enc := json.NewEncoder(w)
	if err := enc.Encode(versionResponse{Version: pkgVersion}); err != nil {
		currentLogger().Error("failed to encode version response", logKeyError, err)
	}
}

func healthzHandler(w http.ResponseWriter, r *http.Request) {
	if w == nil || r == nil {
		return
	}

	writeNoCacheHeaders(w)
	writeSecurityHeaders(w)

	if !ensureReadMethod(w, r) {
		return
	}

	w.Header().Set(contentType, plainTextContentType)
	w.Header().Set(contentLengthHeader, healthzBodyLen)
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)

		return
	}

	if _, err := io.WriteString(w, healthzBody); err != nil {
		currentLogger().Error("failed to write healthz response", logKeyError, err)
	}
}

func isLDAPSnapshotReady(now time.Time) bool {
	snap := ldapCache.Load()
	if snap == nil {
		return false
	}

	if maxTime > 0 && now.Sub(snap.updatedAt) > maxTime {
		return false
	}

	return true
}

func readyzHandler(w http.ResponseWriter, r *http.Request) {
	if w == nil || r == nil {
		return
	}

	writeNoCacheHeaders(w)
	writeSecurityHeaders(w)

	if !ensureReadMethod(w, r) {
		return
	}

	w.Header().Set(contentType, plainTextContentType)
	if !isLDAPSnapshotReady(time.Now()) {
		w.Header().Set(contentLengthHeader, notReadyBodyLen)
		w.WriteHeader(http.StatusServiceUnavailable)
		if r.Method == http.MethodHead {
			return
		}

		if _, err := io.WriteString(w, notReadyBody); err != nil {
			currentLogger().Error("failed to write readyz response", logKeyError, err)
		}

		return
	}

	w.Header().Set(contentLengthHeader, healthzBodyLen)
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)

		return
	}

	if _, err := io.WriteString(w, healthzBody); err != nil {
		currentLogger().Error("failed to write readyz response", logKeyError, err)
	}
}

func sanitizeHexHash(h string) (string, bool) {
	if len(h) != md5HexLen && len(h) != sha256HexLen {
		return "", false
	}

	hasUpper := false
	for i := range len(h) {
		c := h[i]
		mapped := hexCharTable[c]
		if mapped == 0 {
			return "", false
		}

		if mapped != c {
			hasUpper = true
		}
	}

	if !hasUpper {
		return h, true
	}

	var buf [sha256HexLen]byte
	for i := range len(h) {
		buf[i] = hexCharTable[h[i]]
	}

	return string(buf[:len(h)]), true
}

func validateGravatarURL(rawURL string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid GRAVATAR_URL: %w", err)
	}

	if (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return "", errors.New("GRAVATAR_URL must use http or https with a valid host")
	}

	return trimmed, nil
}

func resolveGravatarBaseURL() (string, error) {
	raw := cfg.GravatarURL
	if cached := gravatarURLCache.Load(); cached != nil && cached.raw == raw {
		return cached.base, nil
	}

	base, err := validateGravatarURL(raw)
	if err != nil {
		return "", err
	}

	gravatarURLCache.Store(&cachedGravatarURL{raw: raw, base: base})

	return base, nil
}

func isAllowedImageContentType(rawCT string) bool {
	mediaType := strings.ToLower(strings.TrimSpace(rawCT))
	mediaType, _, _ = strings.Cut(mediaType, ";")
	mediaType = strings.TrimSpace(mediaType)

	switch mediaType {
	case "", "image/jpeg", "image/png", "application/octet-stream":
		return true
	default:
		return false
	}
}

func isDecodableAvatar(data []byte) bool {
	if len(data) == 0 {
		return false
	}

	imgCfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != formatJPEG && format != formatPNG) {
		return false
	}

	return validateAvatarDimensions(imgCfg.Width, imgCfg.Height) == nil
}

func acquireGravatarSlot(ctx context.Context) bool {
	select {
	case gravatarSem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func drainGravatarBody(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, maxDrainBytes))
	_ = body.Close()
}

func readGravatarImageBody(body io.ReadCloser) ([]byte, gravatarStatus) {
	buf := acquireBuffer()
	defer releaseBuffer(buf)

	_, readErr := buf.ReadFrom(io.LimitReader(body, maxRawAvatarBytes+1))
	closeErr := body.Close()
	if readErr != nil || closeErr != nil {
		return nil, gravatarTransientErr
	}

	raw := buf.Bytes()
	if len(raw) > maxRawAvatarBytes || !isDecodableAvatar(raw) {
		return nil, gravatarNotFound
	}

	return bytes.Clone(raw), gravatarFound
}

func classifyGravatarHeadAndRead(res *http.Response) ([]byte, gravatarStatus) {
	switch res.StatusCode {
	case http.StatusOK:
		if res.ContentLength > maxRawAvatarBytes || !isAllowedImageContentType(res.Header.Get(contentType)) {
			_ = res.Body.Close()

			return nil, gravatarNotFound
		}

		return readGravatarImageBody(res.Body)
	case http.StatusNotFound:
		drainGravatarBody(res.Body)

		return nil, gravatarNotFound
	default:
		drainGravatarBody(res.Body)

		return nil, gravatarTransientErr
	}
}

func buildGravatarRequestURL(baseURL, safeHash string, extKey cacheKey) string {
	if extKey.defaultParam == "" {
		return baseURL + "/" + safeHash + "?s=490&d=" + strconv.Itoa(http.StatusNotFound)
	}

	var b strings.Builder
	_, _ = b.WriteString(baseURL)
	_ = b.WriteByte('/')
	_, _ = b.WriteString(safeHash)
	_, _ = b.WriteString("?s=490&d=")
	_, _ = b.WriteString(url.QueryEscape(extKey.defaultParam))
	_, _ = b.WriteString("&f=y")

	if extKey.defaultParam == defaultParamInitials {
		if extKey.initials != "" {
			_, _ = b.WriteString("&initials=")
			_, _ = b.WriteString(url.QueryEscape(extKey.initials))
		}

		if extKey.name != "" {
			_, _ = b.WriteString("&name=")
			_, _ = b.WriteString(url.QueryEscape(extKey.name))
		}
	}

	return b.String()
}

func fetchGravatarWithKey(ctx context.Context, extKey cacheKey) ([]byte, gravatarStatus) {
	safeHash, valid := sanitizeHexHash(extKey.hash)
	if !valid {
		return nil, gravatarNotFound
	}

	baseURL, urlErr := resolveGravatarBaseURL()
	if urlErr != nil {
		return nil, gravatarTransientErr
	}

	reqCtx, cancel := context.WithTimeout(ctx, defaultTimeout*time.Second)
	defer cancel()

	if !acquireGravatarSlot(reqCtx) {
		return nil, gravatarTransientErr
	}
	defer func() { <-gravatarSem }()

	reqURL := buildGravatarRequestURL(baseURL, safeHash, extKey)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, nil) // #nosec G704
	if err != nil {
		return nil, gravatarTransientErr
	}

	req.Header.Set("Accept", acceptHeaderValue)

	metrics.gravatarRequests.Add(1)
	res, err := gravatarClient.Do(req) // #nosec G704
	if err != nil {
		metrics.gravatarErrors.Add(1)

		return nil, gravatarTransientErr
	}

	data, status := classifyGravatarHeadAndRead(res)
	if status == gravatarTransientErr {
		metrics.gravatarErrors.Add(1)
	}

	return data, status
}

func fetchGravatar(ctx context.Context, cleanHash string) ([]byte, gravatarStatus) {
	return fetchGravatarWithKey(ctx, cacheKey{hash: cleanHash, size: rawAvatarKeySize})
}

func ensureFreshLDAPSnapshot(ctx context.Context) *ldapSnapshot {
	snap := ldapCache.Load()
	if snap != nil && time.Since(snap.updatedAt) <= maxTime {
		return snap
	}

	if snap == nil || shouldRetryLDAP(time.Now()) {
		if err := refreshLDAPContext(context.WithoutCancel(ctx), false); err != nil {
			currentLogger().Error("failed to refresh LDAP snapshot", logKeyError, err)
		}

		snap = ldapCache.Load()
	}

	return snap
}

func refreshStaleLDAPEntry(ctx context.Context, snap *ldapSnapshot, h string, av avatar) (avatar, bool) {
	if time.Since(av.LastUpdate) <= maxTime || !shouldRetryLDAP(time.Now()) {
		return av, true
	}

	if err := doRefreshLDAP(context.WithoutCancel(ctx), snap, true, 0); err != nil {
		currentLogger().Error("failed to refresh stale LDAP entry", logKeyError, err)

		return av, true
	}

	updated := ldapCache.Load()
	if updated == nil {
		updated = snap
	}

	refreshed, ok := updated.entries[h]

	return refreshed, ok && len(refreshed.Image) > 0
}

func lookupLDAPAvatarContext(ctx context.Context, h string) (avatar, bool) {
	snap := ensureFreshLDAPSnapshot(ctx)
	if snap == nil {
		return avatar{}, false
	}

	av, ok := snap.entries[h]
	if !ok || len(av.Image) == 0 {
		return avatar{}, false
	}

	return refreshStaleLDAPEntry(ctx, snap, h, av)
}

func lookupLDAPAvatar(h string) (avatar, bool) {
	return lookupLDAPAvatarContext(context.Background(), h)
}

func cachedExtResult(cached cacheItem) extFetchResult {
	if cached.isDefault {
		return extFetchResult{
			av:        avatar{Image: defaultAvatar, LastUpdate: cached.updatedAt},
			isDefault: true,
		}
	}

	return extFetchResult{
		av:        avatar{Image: cached.data, LastUpdate: cached.updatedAt},
		isDefault: false,
	}
}

func resolveExternalBytesWithKey(ctx context.Context, extKey cacheKey) extBytesResult {
	cleanHash, valid := sanitizeHexHash(extKey.hash)
	if !valid {
		debugLog("invalid × LDAP")
		debugLog("invalid → default")

		return extBytesResult{data: defaultAvatar, isDefault: true}
	}

	debugLogPair(cleanHash, logMissLDAP)

	if !cfg.GravatarEnabled {
		debugLogPair(cleanHash, logDefault)

		return extBytesResult{data: defaultAvatar, isDefault: true}
	}

	extKey.hash = cleanHash
	body, status := fetchGravatarWithKey(ctx, extKey)
	switch status {
	case gravatarFound:
		debugLogPair(cleanHash, logGravatar)

		return extBytesResult{data: body, cacheable: true}
	case gravatarNotFound:
		debugLogPair(cleanHash, logMissGravatar)
		debugLogPair(cleanHash, logDefault)

		return extBytesResult{data: defaultAvatar, isDefault: true, cacheable: true}
	case gravatarTransientErr:
		debugLogPair(cleanHash, logMissGravatar)
		debugLogPair(cleanHash, logDefault)

		return extBytesResult{data: defaultAvatar, isDefault: true, transient: true}
	}

	return extBytesResult{data: defaultAvatar, isDefault: true, transient: true}
}

func resolveExternalBytes(ctx context.Context, h string) extBytesResult {
	return resolveExternalBytesWithKey(ctx, cacheKey{hash: h, size: rawAvatarKeySize})
}

func lookupExtCache(extKey cacheKey, now time.Time) (extFetchResult, bool) {
	if cached, ok := extCache.get(extKey, now); ok {
		metrics.extCacheHits.Add(1)

		return cachedExtResult(cached), true
	}

	if cached, ok := extNegCache.get(extKey, now); ok {
		metrics.extNegCacheHits.Add(1)

		return cachedExtResult(cached), true
	}

	return extFetchResult{}, false
}

func allowGravatarRequest(now time.Time) bool {
	return gravatarLimiter.allowAtRate(cfg.GravatarRPS, now)
}

func storeExternalCache(extKey cacheKey, imgBytes []byte, isDefault bool, writeNow time.Time) {
	if isDefault {
		extNegCache.set(extKey, cacheItem{
			updatedAt: writeNow,
			expiresAt: writeNow.Add(maxTime),
			isDefault: true,
		})

		return
	}

	extCache.set(extKey, cacheItem{
		data:      imgBytes,
		updatedAt: writeNow,
		expiresAt: writeNow.Add(maxTime),
	})
}

func doExternalFetch(ctx context.Context, cleanHash string, extKey cacheKey) (any, error) {
	sharedCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultTimeout*time.Second)
	defer cancel()

	checkNow := time.Now()
	if out, ok := lookupExtCache(extKey, checkNow); ok {
		return out, nil
	}

	if !allowGravatarRequest(checkNow) {
		metrics.gravatarRateLimited.Add(1)
		debugLogPair(cleanHash, logMissGravatar)
		debugLogPair(cleanHash, logDefault)

		return extFetchResult{
			av:        avatar{Image: defaultAvatar, LastUpdate: checkNow},
			isDefault: true,
			transient: true,
		}, nil
	}

	resolved := resolveExternalBytesWithKey(sharedCtx, extKey)

	writeNow := time.Now()
	if resolved.cacheable {
		storeExternalCache(extKey, resolved.data, resolved.isDefault, writeNow)
	}

	return extFetchResult{
		av:        avatar{Image: resolved.data, LastUpdate: writeNow},
		isDefault: resolved.isDefault,
		transient: resolved.transient,
	}, nil
}

func fetchExternalAvatarWithKey(ctx context.Context, extKey cacheKey) extFetchResult {
	cleanHash := extKey.hash
	if !cfg.GravatarEnabled {
		debugLogPair(cleanHash, logMissLDAP)
		debugLogPair(cleanHash, logDefault)

		return extFetchResult{av: avatar{Image: defaultAvatar}, isDefault: true}
	}

	now := time.Now()
	if out, ok := lookupExtCache(extKey, now); ok {
		debugLogPair(cleanHash, logCached)

		return out
	}

	if ctx.Err() != nil {
		return extFetchResult{av: avatar{Image: defaultAvatar}, isDefault: true, transient: true}
	}

	ch := sfFetch.DoChan(extKey.singleflightKey(), func() (any, error) {
		return doExternalFetch(ctx, cleanHash, extKey)
	})

	select {
	case res := <-ch:
		out, _ := res.Val.(extFetchResult)

		return out
	case <-ctx.Done():
		return extFetchResult{av: avatar{Image: defaultAvatar}, isDefault: true, transient: true}
	}
}

func fetchExternalAvatar(ctx context.Context, cleanHash string) extFetchResult {
	return fetchExternalAvatarWithKey(ctx, cacheKey{hash: cleanHash, size: rawAvatarKeySize})
}

func getAvatar(ctx context.Context, cleanHash string) extFetchResult {
	if av, found := lookupLDAPAvatarContext(ctx, cleanHash); found {
		debugLogPair(cleanHash, logCached)

		return extFetchResult{av: av}
	}

	return fetchExternalAvatar(ctx, cleanHash)
}

func validateAvatarDimensions(width, height int) error {
	if width <= 0 || height <= 0 {
		return errors.New("avatar image has non-positive dimensions")
	}

	if width > maxSourceDim || height > maxSourceDim ||
		int64(width)*int64(height) > maxSourcePixels {
		return fmt.Errorf("avatar dimensions %dx%d exceed limits", width, height)
	}

	return nil
}

func decodeAvatar(data []byte) (image.Image, string, error) {
	imgCfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", errors.New(err.Error() + " while decoding avatar config")
	}

	if dimErr := validateAvatarDimensions(imgCfg.Width, imgCfg.Height); dimErr != nil {
		return nil, "", dimErr
	}

	img, decFormat, decErr := image.Decode(bytes.NewReader(data))
	if decErr != nil {
		return nil, "", errors.New(decErr.Error() + " while decoding avatar")
	}

	if decFormat == "" {
		decFormat = format
	}

	return img, decFormat, nil
}

func encodeAvatar(img image.Image, format string) ([]byte, error) {
	var err error

	buf := acquireBuffer()
	defer releaseBuffer(buf)

	switch format {
	case formatJPEG:
		err = jpeg.Encode(buf, img, &jpeg.Options{Quality: defaultJpegQuality})
	case formatPNG:
		err = pngEnc.Encode(buf, img)
	default:
		return nil, fmt.Errorf("unsupported avatar format %q", format)
	}

	if err != nil {
		return nil, err
	}

	return bytes.Clone(buf.Bytes()), nil
}

func parseSizeValue(qSize string) int {
	const (
		decimalBase   = 10
		decimalDigits = "0123456789"
	)

	if qSize == "" {
		return defaultAvatarSize
	}

	val := 0
	clamped := false
	for i := range len(qSize) {
		d := strings.IndexByte(decimalDigits, qSize[i])
		if d < 0 {
			return defaultAvatarSize
		}

		if !clamped {
			val = val*decimalBase + d
			if val > maxAvatarSize {
				val = maxAvatarSize
				clamped = true
			}
		}
	}

	return val
}

func unescapeQueryToken(tok string) (string, bool) {
	if strings.IndexByte(tok, '%') < 0 && strings.IndexByte(tok, '+') < 0 {
		return tok, true
	}

	unescaped, err := url.QueryUnescape(tok)
	if err != nil {
		return "", false
	}

	return unescaped, true
}

func classifyAvatarQueryKey(key string) avatarQueryParamKind {
	switch key {
	case "s", "size":
		return queryParamSize
	case "d", "default":
		return queryParamDefault
	case "f", "forcedefault":
		return queryParamForceDefault
	case "r", "rating":
		return queryParamRating
	case defaultParamInitials:
		return queryParamInitials
	case "name":
		return queryParamName
	default:
		return queryParamUnknown
	}
}

func parseAvatarQueryPair(part string) (avatarQueryParamKind, string, bool) {
	if part == "" {
		return queryParamUnknown, "", false
	}

	rawKey, rawVal, _ := strings.Cut(part, "=")
	key, okKey := unescapeQueryToken(rawKey)
	if !okKey {
		return queryParamUnknown, "", false
	}

	kind := classifyAvatarQueryKey(key)
	if kind == queryParamUnknown {
		return queryParamUnknown, "", false
	}

	val, okVal := unescapeQueryToken(rawVal)
	if !okVal {
		return queryParamUnknown, "", false
	}

	return kind, val, true
}

func applyAvatarQueryParam(params *avatarQueryParams, kind avatarQueryParamKind, val string) {
	switch kind {
	case queryParamSize:
		params.size = parseSizeValue(val)
	case queryParamDefault:
		params.defaultParam = val
	case queryParamForceDefault:
		params.forceDefault = strings.EqualFold(val, forceDefaultYes)
	case queryParamRating:
		params.rating = val
	case queryParamInitials:
		params.initials = val
	case queryParamName:
		params.name = val
	case queryParamUnknown:
	}
}

func parseAvatarQuery(rawQuery string) avatarQueryParams {
	params := avatarQueryParams{size: defaultAvatarSize}
	if rawQuery == "" {
		return params
	}

	for part := range strings.SplitSeq(rawQuery, "&") {
		kind, val, ok := parseAvatarQueryPair(part)
		if !ok {
			continue
		}

		applyAvatarQueryParam(&params, kind, val)
	}

	return params
}

func resizeAvatar(img image.Image, targetWidth int) image.Image {
	srcBounds := img.Bounds()
	srcWidth := srcBounds.Dx()
	srcHeight := srcBounds.Dy()

	if targetWidth <= 0 || srcWidth <= 0 || srcHeight <= 0 {
		return img
	}

	dstWidth := min(targetWidth, maxAvatarSize)
	scaledHeight := int(math.Round(float64(srcHeight) * float64(dstWidth) / float64(srcWidth)))
	dstHeight := max(minAvatarSize, scaledHeight)

	if dstHeight > maxAvatarSize {
		dstHeight = maxAvatarSize
		scaledWidth := int(math.Round(float64(srcWidth) * float64(dstHeight) / float64(srcHeight)))
		dstWidth = max(minAvatarSize, scaledWidth)
	}

	if dstWidth == srcWidth && dstHeight == srcHeight {
		return img
	}

	dst := image.NewRGBA(image.Rect(0, 0, dstWidth, dstHeight))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, srcBounds, draw.Src, nil)

	return dst
}

func extractAvatarHash(urlPath string) string {
	trimmed := strings.TrimPrefix(urlPath, "/avatar/")
	segment, _, _ := strings.Cut(trimmed, "/")
	hash, _, _ := strings.Cut(segment, ".")

	return hash
}

func normalizeRequestHash(urlPath string) string {
	rawHash := extractAvatarHash(urlPath)
	hash, valid := sanitizeHexHash(rawHash)
	if !valid {
		debugLog("invalid × hash")

		return defaultCacheHash
	}

	if !cfg.AllowMD5 && len(hash) == md5HexLen {
		return defaultCacheHash
	}

	return hash
}

func decodeAndResizeAvatar(data []byte, size int) (image.Image, string, error) {
	img, imgFormat, decErr := decodeAvatar(data)
	if decErr != nil {
		return nil, "", decErr
	}

	return resizeAvatar(img, size), imgFormat, nil
}

func newRenderedCacheItem(data []byte, imgFormat string, lastUpdate, now time.Time) cacheItem {
	expiresAt := now.Add(maxTime)
	if !lastUpdate.IsZero() {
		srcExp := lastUpdate.Add(maxTime)
		if srcExp.Before(expiresAt) {
			expiresAt = srcExp
		}
	}

	return cacheItem{
		data:        data,
		contentType: "image/" + imgFormat,
		contentLen:  strconv.Itoa(len(data)),
		etag:        computeETag(data),
		updatedAt:   now,
		expiresAt:   expiresAt,
	}
}

func renderAvatarBytes(ctx context.Context, av avatar, size int, now time.Time) (cacheItem, error) {
	select {
	case renderSem <- struct{}{}:
		defer func() { <-renderSem }()
	case <-ctx.Done():
		return cacheItem{}, errRenderBusy
	}

	resizedImg, imgFormat, decErr := decodeAndResizeAvatar(av.Image, size)
	if decErr != nil {
		return cacheItem{}, decErr
	}

	resizedAvatar, encErr := encodeAvatar(resizedImg, imgFormat)
	if encErr != nil {
		return cacheItem{}, errors.New(encErr.Error() + " while encoding image")
	}

	return newRenderedCacheItem(resizedAvatar, imgFormat, av.LastUpdate, now), nil
}

func normalizeBlankSize(size int) int {
	if size <= 0 {
		return defaultAvatarSize
	}

	return min(size, maxAvatarSize)
}

func generateBlankPNG(size int) ([]byte, error) {
	dim := normalizeBlankSize(size)
	img := image.NewPaletted(image.Rect(0, 0, dim, dim), color.Palette{color.Transparent})

	return encodeAvatar(img, formatPNG)
}

func renderBlankBytes(ctx context.Context, size int, now time.Time) (cacheItem, error) {
	select {
	case renderSem <- struct{}{}:
		defer func() { <-renderSem }()
	case <-ctx.Done():
		return cacheItem{}, errRenderBusy
	}

	encoded, err := generateBlankPNG(size)
	if err != nil {
		return cacheItem{}, errors.New(err.Error() + " while encoding blank avatar")
	}

	return newRenderedCacheItem(encoded, formatPNG, time.Time{}, now), nil
}

func doRenderWith(
	ctx context.Context,
	key cacheKey,
	renderFn func(context.Context, time.Time) (cacheItem, error),
) (any, error) {
	sharedCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultWriteTimeout*time.Second)
	defer cancel()

	now := time.Now()
	if cached, ok := renderCache.get(key, now); ok {
		return cached, nil
	}

	item, renderErr := renderFn(sharedCtx, now)
	if renderErr != nil {
		metrics.renderErrors.Add(1)

		return cacheItem{}, renderErr
	}

	metrics.rendersTotal.Add(1)
	renderCache.set(key, item)

	return item, nil
}

func doRenderAvatar(ctx context.Context, key cacheKey, av avatar) (any, error) {
	return doRenderWith(ctx, key, func(renderCtx context.Context, now time.Time) (cacheItem, error) {
		return renderAvatarBytes(renderCtx, av, key.size, now)
	})
}

func renderAndCacheWith(
	ctx context.Context,
	key cacheKey,
	renderFn func(context.Context, time.Time) (cacheItem, error),
) (cacheItem, error) {
	if cached, ok := renderCache.get(key, time.Now()); ok {
		return cached, nil
	}

	if ctx.Err() != nil {
		return cacheItem{}, errRenderBusy
	}

	ch := sfRender.DoChan(key.singleflightKey(), func() (any, error) {
		return doRenderWith(ctx, key, renderFn)
	})

	select {
	case res := <-ch:
		if res.Err != nil {
			return cacheItem{}, res.Err
		}

		item, _ := res.Val.(cacheItem)

		return item, nil
	case <-ctx.Done():
		return cacheItem{}, errRenderBusy
	}
}

func renderAndCache(ctx context.Context, key cacheKey, av avatar) (cacheItem, error) {
	return renderAndCacheWith(ctx, key, func(renderCtx context.Context, now time.Time) (cacheItem, error) {
		return renderAvatarBytes(renderCtx, av, key.size, now)
	})
}

func renderBlankAvatar(ctx context.Context, size int) (cacheItem, error) {
	dim := normalizeBlankSize(size)
	key := cacheKey{hash: defaultCacheHash, size: dim, defaultParam: defaultParamBlank}

	return renderAndCacheWith(ctx, key, func(renderCtx context.Context, now time.Time) (cacheItem, error) {
		return renderBlankBytes(renderCtx, dim, now)
	})
}

func canonicalNativeDefault(raw string) string {
	switch {
	case raw == defaultParam404:
		return defaultParam404
	case strings.EqualFold(raw, defaultParamBlank):
		return defaultParamBlank
	case strings.EqualFold(raw, defaultParamIdenticon):
		return defaultParamIdenticon
	case raw == "" || strings.EqualFold(raw, defaultParamMP) || strings.EqualFold(raw, defaultParamMM):
		return defaultParamMP
	default:
		return ""
	}
}

func canonicalProxyGravatarGenerator(raw string) string {
	switch strings.ToLower(raw) {
	case defaultParamMonsterID:
		return defaultParamMonsterID
	case defaultParamWavatar:
		return defaultParamWavatar
	case defaultParamRetro:
		return defaultParamRetro
	case defaultParamRobohash:
		return defaultParamRobohash
	case defaultParamInitials:
		return defaultParamInitials
	case defaultParamColor:
		return defaultParamColor
	default:
		return ""
	}
}

func proxyGeneratorCacheKey(hash, gen string, size int, query avatarQueryParams) cacheKey {
	key := cacheKey{
		hash:         hash,
		size:         size,
		defaultParam: gen,
	}
	if gen == defaultParamInitials {
		key.initials = query.initials
		key.name = query.name
	}

	return key
}

func canProxyGenerator(gen, hash string, transient bool) bool {
	return gen != "" && cfg.GravatarEnabled && !transient && hash != defaultCacheHash
}

func renderDefaultAvatar(ctx context.Context, size int) (cacheItem, error) {
	key := cacheKey{hash: defaultCacheHash, size: size}

	return renderAndCache(ctx, key, avatar{Image: defaultAvatar})
}

func renderProxyOrDefaultAvatar(
	ctx context.Context,
	hash string,
	query avatarQueryParams,
	transient bool,
) (cacheItem, error) {
	gen := canonicalProxyGravatarGenerator(query.defaultParam)
	if !canProxyGenerator(gen, hash, transient) {
		return renderDefaultAvatar(ctx, query.size)
	}

	renderKey := proxyGeneratorCacheKey(hash, gen, query.size, query)
	if cached, ok := renderCache.get(renderKey, time.Now()); ok {
		metrics.renderCacheHits.Add(1)

		return cached, nil
	}

	metrics.renderCacheMisses.Add(1)

	extKey := proxyGeneratorCacheKey(hash, gen, rawAvatarKeySize, query)
	res := fetchExternalAvatarWithKey(ctx, extKey)
	if res.isDefault {
		return renderDefaultAvatar(ctx, query.size)
	}

	item, err := renderAndCache(ctx, renderKey, res.av)
	if err != nil {
		if errors.Is(err, errRenderBusy) {
			return cacheItem{}, err
		}

		extCache.delete(extKey)
		currentLogger().Error("failed to render proxied generator avatar", logKeyError, err)

		return renderDefaultAvatar(ctx, query.size)
	}

	return item, nil
}

func renderDefaultOrNotFound(
	ctx context.Context,
	hash string,
	query avatarQueryParams,
	transient bool,
) (cacheItem, error) {
	switch canonicalNativeDefault(query.defaultParam) {
	case defaultParam404:
		if transient {
			return cacheItem{}, errTempNotFound
		}

		return cacheItem{}, errNotFound
	case defaultParamBlank:
		return renderBlankAvatar(ctx, query.size)
	case defaultParamIdenticon:
		return renderIdenticonAvatar(ctx, hash, query.size)
	case defaultParamMP:
		return renderDefaultAvatar(ctx, query.size)
	default:
		return renderProxyOrDefaultAvatar(ctx, hash, query, transient)
	}
}

func getRenderedAvatar(ctx context.Context, hash string, query avatarQueryParams) (cacheItem, error) {
	if query.forceDefault || hash == defaultCacheHash {
		return renderDefaultOrNotFound(ctx, hash, query, false)
	}

	key := cacheKey{hash: hash, size: query.size}
	if cached, ok := renderCache.get(key, time.Now()); ok {
		metrics.renderCacheHits.Add(1)

		return cached, nil
	}

	metrics.renderCacheMisses.Add(1)

	res := getAvatar(ctx, hash)
	if res.isDefault {
		return renderDefaultOrNotFound(ctx, hash, query, res.transient)
	}

	item, err := renderAndCache(ctx, key, res.av)
	if err != nil && !errors.Is(err, errRenderBusy) {
		extCache.delete(cacheKey{hash: hash, size: rawAvatarKeySize})
	}

	return item, err
}

func resolveAvatarItem(ctx context.Context, hash string, query avatarQueryParams) avatarResult {
	item, err := getRenderedAvatar(ctx, hash, query)
	if err == nil {
		return avatarResult{item: item, status: http.StatusOK}
	}

	if errors.Is(err, errTempNotFound) {
		return avatarResult{status: http.StatusNotFound, noStore: true}
	}

	if errors.Is(err, errNotFound) {
		return avatarResult{status: http.StatusNotFound}
	}

	if errors.Is(err, errRenderBusy) {
		return avatarResult{status: http.StatusServiceUnavailable}
	}

	currentLogger().Error("failed to render avatar", logKeyError, err)
	fallback, fbErr := renderDefaultOrNotFound(ctx, hash, query, false)
	if fbErr != nil {
		if errors.Is(fbErr, errNotFound) {
			return avatarResult{status: http.StatusNotFound}
		}

		currentLogger().Error("failed to render fallback avatar", logKeyError, fbErr)

		return avatarResult{status: http.StatusInternalServerError}
	}

	return avatarResult{item: fallback, status: http.StatusOK}
}

func avatarHandler(w http.ResponseWriter, r *http.Request) {
	if w == nil || r == nil {
		return
	}

	if !ensureReadMethod(w, r) {
		return
	}

	query := parseAvatarQuery(r.URL.RawQuery)
	hash := normalizeRequestHash(r.URL.Path)

	res := resolveAvatarItem(r.Context(), hash, query)
	if res.status != http.StatusOK {
		writeSecurityHeaders(w)
		if res.noStore {
			w.Header().Set(cacheControlHeader, noStoreCacheControl)
		}
		w.WriteHeader(res.status)

		return
	}

	writeSecurityHeaders(w)
	w.Header().Set(cacheControlHeader, avatarCacheControl)
	w.Header().Set("ETag", res.item.etag)

	if etagMatches(r.Header.Get("If-None-Match"), res.item.etag) {
		w.WriteHeader(http.StatusNotModified)

		return
	}

	w.Header().Set(contentType, res.item.contentType)
	w.Header().Set(contentLengthHeader, res.item.contentLen)

	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)

		return
	}

	if _, err := w.Write(res.item.data); err != nil {
		currentLogger().Error("failed to write avatar response", logKeyError, err)
	}
}
