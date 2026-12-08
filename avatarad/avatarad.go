// Main package for avatarad service
package main

import (
	"bytes"
	"context"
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/caarlos0/env/v11"
	"golang.org/x/image/draw"
	"golang.org/x/sync/singleflight"
)

type config struct {
	CAcrtFile       string `env:"LDAP_SSL_CACERT_FILE"`
	LdapServerFQDN  string `env:"LDAP_SERVER_FQDN,required"`
	LdapPort        int    `env:"LDAP_PORT"                   envDefault:"636"`
	LdapSSL         bool   `env:"LDAP_SSL"                    envDefault:"true"`
	LdapTLS         bool   `env:"LDAP_TLS"                    envDefault:"false"`
	LdapVerifyCert  bool   `env:"LDAP_VERIFY_CERT"            envDefault:"true"`
	LdapBindUser    string `env:"LDAP_BIND_USER,required"`
	LdapBindPasswd  string `env:"LDAP_BIND_PASSWORD,required"`
	LdapUserBase    string `env:"LDAP_USER_BASE,required"`
	LdapUserFilter  string `env:"LDAP_USER_FILTER"            envDefault:"(objectclass=inetOrgPerson)"`
	LdapAvatarAttr  string `env:"LDAP_AVATAR_ATTRIBUTE"       envDefault:"jpegPhoto"`
	LdapEmailAttr   string `env:"LDAP_EMAIL_ATTRIBUTE"        envDefault:"mail"`
	GravatarEnabled bool   `env:"GRAVATAR_ENABLED"            envDefault:"false"`
	GravatarURL     string `env:"GRAVATAR_URL"                envDefault:"https://secure.gravatar.com/avatar"`
	Debug           bool   `env:"DEBUG"                       envDefault:"false"`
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

const (
	avatarCacheControl   = "public, max-age=1800"
	contentType          = "Content-Type"
	defaultAvatarSize    = 80
	defaultCacheHash     = "default"
	defaultIdleTimeout   = 60
	defaultJpegQuality   = 90
	defaultMaxHeaderSize = 16 * kibibyte
	defaultReadTimeout   = 5
	defaultTimeout       = 3
	defaultWriteTimeout  = 10
	frameOptionsHeader   = "X-Frame-Options"
	frameOptionsValue    = "DENY"
	idleConnTimeoutSec   = 90
	logDefault           = " → default"
	logMissLDAP          = " × LDAP"
	maxAvatarSize        = 2048
	maxConcurrentRenders = 16
	maxIdleConns         = 128
	maxIdleConnsPerHost  = 32
	maxRawAvatarBytes    = 4 * mebibyte
	maxSourceDim         = 4096
	maxSourcePixels      = maxSourceDim * maxSourceDim
	md5HexLen            = 32
	minAvatarSize        = 1
	minRefreshMs         = 50
	refreshDivisor       = 2
	serverPort           = ":8080"
	sha256HexLen         = 64
	xssProtectionHeader  = "X-XSS-Protection"
	xssProtectionValue   = "1; mode=block"
)

var (
	cfg config
	//go:embed media/default.jpg
	defaultAvatar []byte
	ldapCache     atomic.Pointer[ldapSnapshot]
	extCache      = newShardedCache(defaultCacheMaxEntries, defaultCacheMaxBytes, defaultMaxItemBytes)
	renderCache   = newShardedCache(defaultCacheMaxEntries, defaultCacheMaxBytes, defaultMaxItemBytes)
	renderSem     = make(chan struct{}, maxConcurrentRenders)
	sfLDAP        singleflight.Group
	sfFetch       singleflight.Group
	sfRender      singleflight.Group
	maxTime       time.Duration
	pkgVersion    string
	epoch         = time.Unix(0, 0).Format(time.RFC1123)
	errRenderBusy = errors.New("avatar render queue busy")
)

var gravatarClient = &http.Client{
	Timeout: defaultTimeout * time.Second,
	Transport: &http.Transport{
		MaxIdleConns:        maxIdleConns,
		MaxIdleConnsPerHost: maxIdleConnsPerHost,
		IdleConnTimeout:     idleConnTimeoutSec * time.Second,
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
	extCache.clear()
	renderCache.clear()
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
	w.Header().Set(frameOptionsHeader, frameOptionsValue)
	w.Header().Set(xssProtectionHeader, xssProtectionValue)
}

func refreshInterval() time.Duration {
	minInterval := minRefreshMs * time.Millisecond
	if maxTime <= 0 {
		return defaultTimeout * time.Second
	}

	return max(minInterval, maxTime/refreshDivisor)
}

func safeRefreshLDAP() {
	_, err, _ := sfLDAP.Do("ldap-bg", func() (any, error) {
		defer func() {
			if r := recover(); r != nil {
				fmt.Fprintln(os.Stderr, r)
			}
		}()

		fillHash()

		return struct{}{}, nil
	})
	panicIf(err)
}

func newService() *service {
	mux := http.NewServeMux()

	mux.HandleFunc("/version", versionHandler)
	mux.HandleFunc("/healthz", healthzHandler)
	mux.HandleFunc("/avatar/", avatarHandler)

	return &service{
		httpServer: &http.Server{
			Addr:              serverPort,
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

func (s *service) shutdown() error {
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()

	ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout*time.Second)
	defer cancel()

	return s.httpServer.Shutdown(ctx)
}

func main() {
	maxTime, _ = time.ParseDuration("30m")

	err := env.Parse(&cfg)
	panicIf(err, "while reading configuration")

	resetCaches()
	fillHash()

	svc := newService()

	if err := svc.run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

func versionHandler(w http.ResponseWriter, _ *http.Request) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintln(os.Stderr, r)
		}
	}()

	writeNoCacheHeaders(w)
	writeSecurityHeaders(w)

	w.Header().Set(contentType, "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	if err := enc.Encode(map[string]string{"version": pkgVersion}); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

func healthzHandler(w http.ResponseWriter, _ *http.Request) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintln(os.Stderr, r)
		}
	}()

	writeNoCacheHeaders(w)

	w.Header().Set(contentType, "text/plain")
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

func fetchGravatar(ctx context.Context, cleanHash string) ([]byte, bool) {
	reqCtx, cancel := context.WithTimeout(ctx, defaultTimeout*time.Second)
	defer cancel()

	reqURL := cfg.GravatarURL + "/" + cleanHash + "?s=490&d=" + strconv.Itoa(http.StatusNotFound)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, false
	}

	res, err := gravatarClient.Do(req)
	if err != nil {
		return nil, false
	}

	body, readErr := io.ReadAll(io.LimitReader(res.Body, maxRawAvatarBytes+1))
	closeErr := res.Body.Close()
	if res.StatusCode != http.StatusOK || readErr != nil || closeErr != nil || len(body) > maxRawAvatarBytes {
		return nil, false
	}

	return body, true
}

func refreshLDAPSingleflight() {
	_, err, _ := sfLDAP.Do("ldap", func() (any, error) {
		snap := ldapCache.Load()
		if snap != nil && time.Since(snap.updatedAt) <= maxTime {
			return struct{}{}, nil
		}

		fillHash()

		return struct{}{}, nil
	})
	panicIf(err)
}

func forceRefreshLDAPSingleflight() {
	_, err, _ := sfLDAP.Do("ldap-force", func() (any, error) {
		fillHash()

		return struct{}{}, nil
	})
	panicIf(err)
}

func lookupLDAPAvatar(h string) (avatar, bool) {
	snap := ldapCache.Load()
	if snap == nil || time.Since(snap.updatedAt) > maxTime {
		refreshLDAPSingleflight()
		snap = ldapCache.Load()
	}

	if snap == nil {
		return avatar{}, false
	}

	av, ok := snap.entries[h]
	if !ok || len(av.Image) == 0 {
		return avatar{}, false
	}

	if time.Since(av.LastUpdate) > maxTime {
		forceRefreshLDAPSingleflight()
		snap = ldapCache.Load()
		av, ok = snap.entries[h]
		if !ok || len(av.Image) == 0 {
			return avatar{}, false
		}
	}

	return av, true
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

func resolveExternalBytes(ctx context.Context, h string) ([]byte, bool) {
	cleanHash, valid := sanitizeHexHash(h)
	if !valid {
		debugLog("invalid × LDAP")
		debugLog("invalid → default")

		return defaultAvatar, true
	}

	debugLog(cleanHash + logMissLDAP)

	if !cfg.GravatarEnabled {
		debugLog(cleanHash + logDefault)

		return defaultAvatar, true
	}

	body, fetched := fetchGravatar(context.WithoutCancel(ctx), cleanHash)
	if !fetched {
		debugLog(cleanHash + " × Gravatar")
		debugLog(cleanHash + logDefault)

		return defaultAvatar, true
	}

	debugLog(cleanHash + " → Gravatar")

	return body, false
}

func fetchExternalAvatar(ctx context.Context, cleanHash string) (avatar, bool) {
	if !cfg.GravatarEnabled {
		debugLog(cleanHash + logMissLDAP)
		debugLog(cleanHash + logDefault)

		return avatar{Image: defaultAvatar}, true
	}

	now := time.Now()
	extKey := cacheKey{hash: cleanHash, size: rawAvatarKeySize}

	if cached, ok := extCache.get(extKey, now); ok {
		debugLog(cleanHash + " → cached")
		out := cachedExtResult(cached)

		return out.av, out.isDefault
	}

	res, err, _ := sfFetch.Do(cleanHash, func() (any, error) {
		checkNow := time.Now()
		if cached, ok := extCache.get(extKey, checkNow); ok {
			return cachedExtResult(cached), nil
		}

		imgBytes, isDefault := resolveExternalBytes(ctx, cleanHash)

		writeNow := time.Now()
		item := cacheItem{
			updatedAt: writeNow,
			expiresAt: writeNow.Add(maxTime),
			isDefault: isDefault,
		}
		if !isDefault {
			item.data = imgBytes
		}
		extCache.set(extKey, item)

		return extFetchResult{
			av:        avatar{Image: imgBytes, LastUpdate: writeNow},
			isDefault: isDefault,
		}, nil
	})
	panicIf(err)

	out, _ := res.(extFetchResult)

	return out.av, out.isDefault
}

func getAvatar(ctx context.Context, cleanHash string) (avatar, bool) {
	if av, ok := lookupLDAPAvatar(cleanHash); ok {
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

func renderAndCache(ctx context.Context, cacheHash string, av avatar, size int) (cacheItem, error) {
	key := cacheKey{hash: cacheHash, size: size}
	if cached, ok := renderCache.get(key, time.Now()); ok {
		return cached, nil
	}

	sfKey := cacheHash + ":" + strconv.Itoa(size)
	res, err, _ := sfRender.Do(sfKey, func() (any, error) {
		now := time.Now()
		if cached, ok := renderCache.get(key, now); ok {
			return cached, nil
		}

		item, renderErr := renderAvatarBytes(ctx, av, size, now)
		if renderErr != nil {
			return cacheItem{}, renderErr
		}

		renderCache.set(key, item)

		return item, nil
	})
	if err != nil {
		return cacheItem{}, err
	}

	item, _ := res.(cacheItem)

	return item, nil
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

func avatarHandler(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			fmt.Fprintln(os.Stderr, rec)
		}
	}()

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)

		return
	}

	size := parseAvatarSize(r.URL.Query())
	hash := normalizeRequestHash(r.URL.Path)

	item, err := getRenderedAvatar(r.Context(), hash, size)
	if err != nil {
		if errors.Is(err, errRenderBusy) {
			writeSecurityHeaders(w)
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}

		panicIf(err)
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
