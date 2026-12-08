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
	"image/jpeg"
	"image/png"
	"io"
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
	Debug                  bool   `env:"DEBUG"                       envDefault:"false"`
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
}

type gravatarStatus uint8

const (
	gravatarTransientErr gravatarStatus = iota
	gravatarNotFound
	gravatarFound
)

const (
	avatarCacheControl       = "public, max-age=1800"
	contentType              = "Content-Type"
	contentTypeOptionsHeader = "X-Content-Type-Options"
	contentTypeOptionsValue  = "nosniff"
	cspHeader                = "Content-Security-Policy"
	cspValue                 = "default-src 'none'; frame-ancestors 'none'"
	defaultAvatarSize        = 80
	defaultCacheHash         = "default"
	defaultGravatarRPS       = 30
	defaultIdleTimeout       = 60
	defaultJpegQuality       = 90
	defaultMaxHeaderSize     = 16 * kibibyte
	defaultNegCacheMaxMem    = mebibyte
	defaultReadTimeout       = 5
	defaultTimeout           = 3
	defaultWriteTimeout      = 10
	frameOptionsHeader       = "X-Frame-Options"
	frameOptionsValue        = "DENY"
	idleConnTimeoutSec       = 90
	ldapRetryBackoffSec      = 30
	logDefault               = " → default"
	logMissGravatar          = " × Gravatar"
	logMissLDAP              = " × LDAP"
	maxAvatarSize            = 2048
	maxConcurrentGravatar    = 16
	maxConcurrentRenders     = 16
	maxIdleConns             = 128
	maxIdleConnsPerHost      = 32
	maxRawAvatarBytes        = 4 * mebibyte
	maxSourceDim             = 4096
	maxSourcePixels          = maxSourceDim * maxSourceDim
	md5HexLen                = 32
	minAvatarSize            = 1
	minRefreshMs             = 50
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
	}
	//go:embed media/default.jpg
	defaultAvatar    []byte
	ldapCache        atomic.Pointer[ldapSnapshot]
	lastLDAPFailNano atomic.Int64
	extCache         = newShardedCache(defaultCacheMaxEntries, defaultCacheMaxBytes, defaultMaxItemBytes)
	extNegCache      = newShardedCache(defaultCacheMaxEntries, defaultNegCacheMaxMem, defaultMaxItemBytes)
	renderCache      = newShardedCache(defaultCacheMaxEntries, defaultCacheMaxBytes, defaultMaxItemBytes)
	gravatarLimiter  = newTokenBucket(defaultGravatarRPS)
	gravatarSem      = make(chan struct{}, maxConcurrentGravatar)
	renderSem        = make(chan struct{}, maxConcurrentRenders)
	sfLDAP           singleflight.Group
	sfFetch          singleflight.Group
	sfRender         singleflight.Group
	maxTime          time.Duration
	pkgVersion       string
	epoch            = time.Unix(0, 0).Format(time.RFC1123)
	errRenderBusy    = errors.New("avatar render queue busy")
)

var gravatarClient = &http.Client{
	Timeout: defaultTimeout * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
	Transport: &http.Transport{
		MaxIdleConns:        maxIdleConns,
		MaxIdleConnsPerHost: maxIdleConnsPerHost,
		IdleConnTimeout:     idleConnTimeoutSec * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	},
}

var noCacheHeaders = map[string]string{
	"Expires":         epoch,
	"Cache-Control":   "no-cache, no-store, no-transform, must-revalidate, private, max-age=0",
	"Pragma":          "no-cache",
	"X-Accel-Expires": "0",
}

var hexCharMap = map[byte]byte{
	'0': '0', '1': '1', '2': '2', '3': '3',
	'4': '4', '5': '5', '6': '6', '7': '7',
	'8': '8', '9': '9',
	'a': 'a', 'b': 'b', 'c': 'c', 'd': 'd', 'e': 'e', 'f': 'f',
	'A': 'a', 'B': 'b', 'C': 'c', 'D': 'd', 'E': 'e', 'F': 'f',
}

func debugLog(msg string) {
	if cfg.Debug {
		fmt.Fprintln(os.Stderr, msg)
	}
}

func resetCaches() {
	ldapCache.Store(nil)
	lastLDAPFailNano.Store(0)
	extCache.clear()
	extNegCache.clear()
	renderCache.clear()
	gravatarLimiter.reset()
}

func panicIf(err error, what ...string) {
	if err != nil {
		if len(what) == 0 {
			panic(err)
		}

		panic(errors.New(err.Error() + (" " + what[0])))
	}
}

func writeNoCacheHeaders(w http.ResponseWriter) {
	for k, v := range noCacheHeaders {
		w.Header().Set(k, v)
	}
}

func writeSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set(contentTypeOptionsHeader, contentTypeOptionsValue)
	w.Header().Set(frameOptionsHeader, frameOptionsValue)
	w.Header().Set(cspHeader, cspValue)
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

func shouldRetryLDAP(now time.Time) bool {
	lastFail := lastLDAPFailNano.Load()
	if lastFail == 0 {
		return true
	}

	return now.Sub(time.Unix(0, lastFail)) >= ldapRetryBackoffSec*time.Second
}

func refreshLDAP(force bool) error {
	_, err, _ := sfLDAP.Do(sfLDAPKey, func() (any, error) {
		snap := ldapCache.Load()
		if !force && snap != nil && time.Since(snap.updatedAt) <= maxTime {
			return struct{}{}, nil
		}

		if fillErr := fillHash(); fillErr != nil {
			lastLDAPFailNano.Store(time.Now().UnixNano())

			return struct{}{}, fillErr
		}

		lastLDAPFailNano.Store(0)

		return struct{}{}, nil
	})

	return err
}

func safeRefreshLDAP() {
	if err := refreshLDAP(true); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

func newService() *service {
	mux := http.NewServeMux()

	mux.HandleFunc("/version", versionHandler)
	mux.HandleFunc("/healthz", healthzHandler)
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

func (s *service) startBackgroundRefresh() {
	s.wg.Go(func() {
		ticker := time.NewTicker(refreshInterval())
		defer ticker.Stop()

		for {
			select {
			case <-s.stopCh:
				return
			case <-ticker.C:
				safeRefreshLDAP()
			}
		}
	})
}

func (s *service) run() error {
	s.startBackgroundRefresh()
	close(s.Running)
	if err := s.httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		s.stopOnce.Do(func() { close(s.stopCh) })
		s.wg.Wait()

		return err
	}

	return nil
}

func (s *service) shutdown(ctx context.Context) error {
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultTimeout*time.Second)
	defer cancel()

	return s.httpServer.Shutdown(shutdownCtx)
}

func runWithContext(ctx context.Context, svc *service) error {
	errCh := make(chan error, 1)
	go func() {
		errCh <- svc.run()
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

func main() {
	maxTime, _ = time.ParseDuration("30m")

	err := env.Parse(&cfg)
	panicIf(err, "while reading configuration")

	if cfg.GravatarEnabled {
		baseURL, urlErr := validateGravatarURL(cfg.GravatarURL)
		panicIf(urlErr, "while validating Gravatar URL")

		if strings.HasPrefix(baseURL, "http://") {
			fmt.Fprintln(os.Stderr, "WARNING: GRAVATAR_URL uses unencrypted HTTP; prefer HTTPS")
		}
	}

	resetCaches()
	err = fillHash()
	panicIf(err, "while loading LDAP avatars")

	svc := newService()
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := runWithContext(sigCtx, svc); err != nil {
		fmt.Fprintln(os.Stderr, err)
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
	if err := enc.Encode(map[string]string{"version": pkgVersion}); err != nil {
		fmt.Fprintln(os.Stderr, err)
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

	w.Header().Set(contentType, "text/plain")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)

		return
	}

	if _, err := io.WriteString(w, "OK"); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

func sanitizeHexHash(h string) (string, bool) {
	if len(h) != md5HexLen && len(h) != sha256HexLen {
		return "", false
	}

	buf := make([]byte, len(h))
	for i := range len(h) {
		b, ok := hexCharMap[h[i]]
		if !ok {
			return "", false
		}

		buf[i] = b
	}

	return string(buf), true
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
	if err != nil || (format != "jpeg" && format != "png") {
		return false
	}

	return validateAvatarDimensions(imgCfg.Width, imgCfg.Height) == nil
}

func validateGravatarResponse(statusCode int, respCT string, body []byte) bool {
	if statusCode != http.StatusOK || len(body) > maxRawAvatarBytes || !isAllowedImageContentType(respCT) {
		return false
	}

	return isDecodableAvatar(body)
}

func acquireGravatarSlot(ctx context.Context) bool {
	select {
	case gravatarSem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func classifyGravatarResponse(statusCode int, respCT string, body []byte) gravatarStatus {
	switch statusCode {
	case http.StatusOK:
		if validateGravatarResponse(statusCode, respCT, body) {
			return gravatarFound
		}

		return gravatarNotFound
	case http.StatusNotFound:
		return gravatarNotFound
	default:
		return gravatarTransientErr
	}
}

func fetchGravatar(ctx context.Context, cleanHash string) ([]byte, gravatarStatus) {
	safeHash, valid := sanitizeHexHash(cleanHash)
	if !valid {
		return nil, gravatarNotFound
	}

	baseURL, urlErr := validateGravatarURL(cfg.GravatarURL)
	if urlErr != nil {
		return nil, gravatarTransientErr
	}

	reqCtx, cancel := context.WithTimeout(ctx, defaultTimeout*time.Second)
	defer cancel()

	if !acquireGravatarSlot(reqCtx) {
		return nil, gravatarTransientErr
	}
	defer func() { <-gravatarSem }()

	reqURL := baseURL + "/" + safeHash + "?s=490&d=" + strconv.Itoa(http.StatusNotFound)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, nil) // #nosec G704
	if err != nil {
		return nil, gravatarTransientErr
	}

	res, err := gravatarClient.Do(req) // #nosec G704
	if err != nil {
		return nil, gravatarTransientErr
	}

	body, readErr := io.ReadAll(io.LimitReader(res.Body, maxRawAvatarBytes+1))
	closeErr := res.Body.Close()
	if readErr != nil || closeErr != nil {
		return nil, gravatarTransientErr
	}

	status := classifyGravatarResponse(res.StatusCode, res.Header.Get(contentType), body)
	if status != gravatarFound {
		return nil, status
	}

	return body, gravatarFound
}

func ensureFreshLDAPSnapshot() *ldapSnapshot {
	snap := ldapCache.Load()
	if snap != nil && time.Since(snap.updatedAt) <= maxTime {
		return snap
	}

	if snap == nil || shouldRetryLDAP(time.Now()) {
		if err := refreshLDAP(false); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}

		snap = ldapCache.Load()
	}

	return snap
}

func refreshStaleLDAPEntry(snap *ldapSnapshot, h string, av avatar) (avatar, bool) {
	if time.Since(av.LastUpdate) <= maxTime || !shouldRetryLDAP(time.Now()) {
		return av, true
	}

	if err := refreshLDAP(true); err != nil {
		fmt.Fprintln(os.Stderr, err)

		return av, true
	}

	updated := ldapCache.Load()
	if updated == nil {
		updated = snap
	}

	refreshed, ok := updated.entries[h]

	return refreshed, ok && len(refreshed.Image) > 0
}

func lookupLDAPAvatar(h string) (avatar, bool) {
	snap := ensureFreshLDAPSnapshot()
	if snap == nil {
		return avatar{}, false
	}

	av, ok := snap.entries[h]
	if !ok || len(av.Image) == 0 {
		return avatar{}, false
	}

	return refreshStaleLDAPEntry(snap, h, av)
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

func resolveExternalBytes(ctx context.Context, h string) ([]byte, bool, bool) {
	cleanHash, valid := sanitizeHexHash(h)
	if !valid {
		debugLog("invalid × LDAP")
		debugLog("invalid → default")

		return defaultAvatar, true, false
	}

	debugLog(cleanHash + logMissLDAP)

	if !cfg.GravatarEnabled {
		debugLog(cleanHash + logDefault)

		return defaultAvatar, true, false
	}

	body, status := fetchGravatar(ctx, cleanHash)
	switch status {
	case gravatarFound:
		debugLog(cleanHash + " → Gravatar")

		return body, false, true
	case gravatarNotFound:
		debugLog(cleanHash + logMissGravatar)
		debugLog(cleanHash + logDefault)

		return defaultAvatar, true, true
	case gravatarTransientErr:
		debugLog(cleanHash + logMissGravatar)
		debugLog(cleanHash + logDefault)

		return defaultAvatar, true, false
	}

	return defaultAvatar, true, false
}

func lookupExtCache(extKey cacheKey, now time.Time) (extFetchResult, bool) {
	if cached, ok := extCache.get(extKey, now); ok {
		return cachedExtResult(cached), true
	}

	if cached, ok := extNegCache.get(extKey, now); ok {
		return cachedExtResult(cached), true
	}

	return extFetchResult{}, false
}

func allowGravatarRequest(now time.Time) bool {
	gravatarLimiter.configure(cfg.GravatarRPS, now)

	return gravatarLimiter.allow(now)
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
		debugLog(cleanHash + logMissGravatar)
		debugLog(cleanHash + logDefault)

		return extFetchResult{
			av:        avatar{Image: defaultAvatar, LastUpdate: checkNow},
			isDefault: true,
		}, nil
	}

	imgBytes, isDefault, cacheable := resolveExternalBytes(sharedCtx, cleanHash)

	writeNow := time.Now()
	if cacheable {
		storeExternalCache(extKey, imgBytes, isDefault, writeNow)
	}

	return extFetchResult{
		av:        avatar{Image: imgBytes, LastUpdate: writeNow},
		isDefault: isDefault,
	}, nil
}

func fetchExternalAvatar(ctx context.Context, cleanHash string) (avatar, bool) {
	if !cfg.GravatarEnabled {
		debugLog(cleanHash + logMissLDAP)
		debugLog(cleanHash + logDefault)

		return avatar{Image: defaultAvatar}, true
	}

	now := time.Now()
	extKey := cacheKey{hash: cleanHash, size: rawAvatarKeySize}

	if out, ok := lookupExtCache(extKey, now); ok {
		debugLog(cleanHash + " → cached")

		return out.av, out.isDefault
	}

	if ctx.Err() != nil {
		return avatar{Image: defaultAvatar}, true
	}

	ch := sfFetch.DoChan(cleanHash, func() (any, error) {
		return doExternalFetch(ctx, cleanHash, extKey)
	})

	select {
	case res := <-ch:
		out, _ := res.Val.(extFetchResult)

		return out.av, out.isDefault
	case <-ctx.Done():
		return avatar{Image: defaultAvatar}, true
	}
}

func getAvatar(ctx context.Context, cleanHash string) (avatar, bool) {
	if av, found := lookupLDAPAvatar(cleanHash); found {
		debugLog(cleanHash + " → cached")

		return av, false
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

	buf := new(bytes.Buffer)
	switch format {
	case "jpeg":
		err = jpeg.Encode(buf, img, &jpeg.Options{Quality: defaultJpegQuality})
	case "png":
		err = png.Encode(buf, img)
	default:
		return nil, fmt.Errorf("unsupported avatar format %q", format)
	}

	return buf.Bytes(), err
}

func parseAvatarSize(q url.Values) int {
	const (
		decimalBase   = 10
		decimalDigits = "0123456789"
	)

	qSize := ""
	if s, ok := q["s"]; ok {
		qSize = s[0]
	} else if s, ok := q["size"]; ok {
		qSize = s[0]
	}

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

func renderAvatarBytes(ctx context.Context, av avatar, size int, now time.Time) (cacheItem, error) {
	select {
	case renderSem <- struct{}{}:
		defer func() { <-renderSem }()
	case <-ctx.Done():
		return cacheItem{}, errRenderBusy
	}

	img, imgFormat, decErr := decodeAvatar(av.Image)
	if decErr != nil {
		return cacheItem{}, decErr
	}

	resizedImg := resizeAvatar(img, size)
	resizedAvatar, encErr := encodeAvatar(resizedImg, imgFormat)
	if encErr != nil {
		return cacheItem{}, errors.New(encErr.Error() + " while encoding image")
	}

	expiresAt := now.Add(maxTime)
	if !av.LastUpdate.IsZero() {
		srcExp := av.LastUpdate.Add(maxTime)
		if srcExp.Before(expiresAt) {
			expiresAt = srcExp
		}
	}

	return cacheItem{
		data:        resizedAvatar,
		contentType: "image/" + imgFormat,
		contentLen:  strconv.Itoa(len(resizedAvatar)),
		etag:        computeETag(resizedAvatar),
		updatedAt:   now,
		expiresAt:   expiresAt,
	}, nil
}

func doRenderAvatar(ctx context.Context, key cacheKey, av avatar, size int) (any, error) {
	sharedCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultWriteTimeout*time.Second)
	defer cancel()

	now := time.Now()
	if cached, ok := renderCache.get(key, now); ok {
		return cached, nil
	}

	item, renderErr := renderAvatarBytes(sharedCtx, av, size, now)
	if renderErr != nil {
		return cacheItem{}, renderErr
	}

	renderCache.set(key, item)

	return item, nil
}

func renderAndCache(ctx context.Context, cacheHash string, av avatar, size int) (cacheItem, error) {
	key := cacheKey{hash: cacheHash, size: size}
	if cached, ok := renderCache.get(key, time.Now()); ok {
		return cached, nil
	}

	if ctx.Err() != nil {
		return cacheItem{}, errRenderBusy
	}

	sfKey := cacheHash + ":" + strconv.Itoa(size)
	ch := sfRender.DoChan(sfKey, func() (any, error) {
		return doRenderAvatar(ctx, key, av, size)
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

func getRenderedAvatar(ctx context.Context, hash string, size int) (cacheItem, error) {
	if hash == defaultCacheHash {
		return renderAndCache(ctx, defaultCacheHash, avatar{Image: defaultAvatar}, size)
	}

	key := cacheKey{hash: hash, size: size}
	if cached, ok := renderCache.get(key, time.Now()); ok {
		return cached, nil
	}

	av, isDefault := getAvatar(ctx, hash)
	if isDefault {
		return renderAndCache(ctx, defaultCacheHash, avatar{Image: defaultAvatar}, size)
	}

	return renderAndCache(ctx, hash, av, size)
}

func resolveAvatarItem(ctx context.Context, hash string, size int) (cacheItem, int) {
	item, err := getRenderedAvatar(ctx, hash, size)
	if err == nil {
		return item, http.StatusOK
	}

	if errors.Is(err, errRenderBusy) {
		return cacheItem{}, http.StatusServiceUnavailable
	}

	fmt.Fprintln(os.Stderr, err)
	fallback, fbErr := renderAndCache(ctx, defaultCacheHash, avatar{Image: defaultAvatar}, size)
	if fbErr != nil {
		fmt.Fprintln(os.Stderr, fbErr)

		return cacheItem{}, http.StatusInternalServerError
	}

	return fallback, http.StatusOK
}

func avatarHandler(w http.ResponseWriter, r *http.Request) {
	if w == nil || r == nil {
		return
	}

	if !ensureReadMethod(w, r) {
		return
	}

	size := parseAvatarSize(r.URL.Query())
	hash := normalizeRequestHash(r.URL.Path)

	item, status := resolveAvatarItem(r.Context(), hash, size)
	if status != http.StatusOK {
		writeSecurityHeaders(w)
		w.WriteHeader(status)

		return
	}

	writeSecurityHeaders(w)
	w.Header().Set("Cache-Control", avatarCacheControl)
	w.Header().Set("ETag", item.etag)

	if etagMatches(r.Header.Get("If-None-Match"), item.etag) {
		w.WriteHeader(http.StatusNotModified)

		return
	}

	w.Header().Set(contentType, item.contentType)
	w.Header().Set("Content-Length", item.contentLen)

	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)

		return
	}

	if _, err := w.Write(item.data); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}
