package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/go-ldap/ldap/v3"
)

type Version struct {
	Source  string `json:"source,omitempty"`
	Version string `json:"version,omitempty"`
	Commit  string `json:"commit,omitempty"`
}

type Conf struct {
	LdapServerFQDN string `env:"LDAP_HOSTNAME,required"`
	LdapBindUser   string `env:"LDAP_BIND_USER,required"`
	LdapBindPasswd string `env:"LDAP_ADMIN_PASSWORD,required"`
	LdapUserBase   string `env:"LDAP_USER_BASE,required"`
}

type failResponseWriter struct {
	header http.Header
	status int
}

const (
	ldapPort = "389"
	mimeJpeg = "image/jpeg"
	mimePng  = "image/png"
	strJpeg  = "jpeg"
	strPng   = "png"
)

var errTestWrite = errors.New("simulated response write error")

var conf Conf

func TestMain(m *testing.M) {
	maxTime, _ = time.ParseDuration("30m")

	pkgVersion = "0.1.1.23"

	if err := env.Parse(&conf); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	exitVal := m.Run()

	os.Exit(exitVal)
}

func TestHandleHealthz(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/healthz", nil)

	healthzHandler(w, r)

	if got, want := w.Code, http.StatusOK; want != got {
		t.Errorf("Want response code %d, got %d", want, got)
	}

	data, err := io.ReadAll(w.Body)
	if err != nil {
		t.Errorf("%v while reading response body", err)
	}

	s := string(data)
	if s != "OK" {
		t.Errorf("Want response 'OK', got '%s'", s)
	}
}

func TestHandleHealthzError(_ *testing.T) {
	healthzHandler(nil, nil)
}

func TestHandleVersion(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/version", nil)
	v := Version{}

	versionHandler(w, r)

	res := w.Result()

	defer func() {
		if err := res.Body.Close(); err != nil {
			t.Errorf("%v while closing stream", err)
		}
	}()

	if got, want := w.Code, http.StatusOK; want != got {
		t.Errorf("Want response code %d, got %d", want, got)
	}

	if err := json.NewDecoder(w.Body).Decode(&v); err != nil {
		t.Errorf("%v while decoding response body", err)
	}

	if v.Version != pkgVersion {
		t.Errorf("response body does not match expected result: "+
			"want '%s', got '%s'", pkgVersion, v.Version)
	}
}

func TestHandleVersionError(_ *testing.T) {
	versionHandler(nil, nil)
}

func TestHandleAvatar(t *testing.T) {
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_VERIFY_CERT", "false")

	_ = env.Parse(&cfg)

	resetCaches()
	if err := fillHash(); err != nil {
		t.Fatalf("fillHash failed: %v", err)
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/avatar/00000000000000000000000000000000", nil)

	avatarHandler(w, r)

	if got, want := w.Code, http.StatusOK; want != got {
		t.Errorf("Want response code %d, got %d", want, got)
	}

	_, imgType, err := image.Decode(w.Body)
	if err != nil {
		t.Errorf("%v while decoding response body", err)
	}

	if got, want := imgType, strPng; got != want {
		t.Errorf("Want image type '%s', got '%s'", want, got)
	}
}

func TestHandleAvatarEve(t *testing.T) {
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_VERIFY_CERT", "false")

	_ = env.Parse(&cfg)

	resetCaches()
	if err := fillHash(); err != nil {
		t.Fatalf("fillHash failed: %v", err)
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/avatar/38ff3520bdcc16a3bbe247f78a8e1610", nil)

	avatarHandler(w, r)

	if got, want := w.Code, http.StatusOK; want != got {
		t.Errorf("Want response code %d, got %d", want, got)
	}

	_, imgType, err := image.Decode(w.Body)
	if err != nil {
		t.Errorf("%v while decoding response body", err)
	}

	if got, want := imgType, strJpeg; got != want {
		t.Errorf("Want image type '%s', got '%s'", want, got)
	}
}

func TestHandleAvatarEveUpdate(t *testing.T) {
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_VERIFY_CERT", "false")

	_ = env.Parse(&cfg)

	resetCaches()

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/avatar/38ff3520bdcc16a3bbe247f78a8e1610", nil)

	avatarHandler(w, r)

	if got, want := w.Code, http.StatusOK; want != got {
		t.Errorf("Want response code %d, got %d", want, got)
	}

	_, imgType, err := image.Decode(w.Body)
	if err != nil {
		t.Errorf("%v while decoding response body", err)
	}

	if got, want := imgType, strJpeg; got != want {
		t.Errorf("Want image type '%s', got '%s'", want, got)
	}
}

func TestHandleAvatarEveInvalidate(t *testing.T) {
	const m string = "38ff3520bdcc16a3bbe247f78a8e1610"

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_VERIFY_CERT", "false")

	_ = env.Parse(&cfg)

	resetCaches()
	if err := fillHash(); err != nil {
		t.Fatalf("fillHash failed: %v", err)
	}

	snap := ldapCache.Load()
	cloned := maps.Clone(snap.entries)
	av := cloned[m]
	av.LastUpdate = av.LastUpdate.Add(-time.Hour)
	cloned[m] = av
	ldapCache.Store(&ldapSnapshot{
		entries:   cloned,
		updatedAt: snap.updatedAt,
	})

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+m, nil)

	avatarHandler(w, r)

	if got, want := w.Code, http.StatusOK; want != got {
		t.Errorf("Want response code %d, got %d", want, got)
	}

	_, imgType, err := image.Decode(w.Body)
	if err != nil {
		t.Errorf("%v while decoding response body", err)
	}

	if got, want := imgType, strJpeg; got != want {
		t.Errorf("Want image type '%s', got '%s'", want, got)
	}
}

func TestHandleAvatarGitea(t *testing.T) {
	const m string = "b3ba9ac9a9461847e97fa0c39b4ba531"

	jpgAvatar := makeSmallTestJPEG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+m {
			w.Header().Set(contentType, mimeJpeg)
			_, _ = w.Write(jpgAvatar)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("GRAVATAR_URL", srv.URL)

	_ = env.Parse(&cfg)

	resetCaches()
	if err := fillHash(); err != nil {
		t.Fatalf("fillHash failed: %v", err)
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+m, nil)

	avatarHandler(w, r)

	if got, want := w.Code, http.StatusOK; want != got {
		t.Errorf("Want response code %d, got %d", want, got)
	}

	_, imgType, err := image.Decode(w.Body)
	if err != nil {
		t.Errorf("%v while decoding response body", err)
	}

	if got, want := imgType, strJpeg; got != want {
		t.Errorf("Want image type '%s', got '%s'", want, got)
	}
}

func TestHandleAvatarGiteaPNG(t *testing.T) {
	const (
		m       = "b3ba9ac9a9461847e97fa0c39b4ba531"
		pngSize = 1
		pngMime = "image/png"
	)

	pngAvatar, err := encodeAvatar(image.NewRGBA(image.Rect(0, 0, pngSize, pngSize)), strPng)
	if err != nil {
		t.Fatalf("%v while encoding test PNG", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+m {
			w.Header().Set(contentType, pngMime)
			_, _ = w.Write(pngAvatar)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("GRAVATAR_URL", srv.URL)

	_ = env.Parse(&cfg)

	resetCaches()
	if err := fillHash(); err != nil {
		t.Fatalf("fillHash failed: %v", err)
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+m, nil)

	avatarHandler(w, r)

	if got, want := w.Code, http.StatusOK; want != got {
		t.Errorf("Want response code %d, got %d", want, got)
	}

	if got, want := w.Header().Get(contentType), pngMime; got != want {
		t.Errorf("Want Content-Type '%s', got '%s'", want, got)
	}

	_, imgType, err := image.Decode(w.Body)
	if err != nil {
		t.Errorf("%v while decoding response body", err)
	}

	if got, want := imgType, strPng; got != want {
		t.Errorf("Want image type '%s', got '%s'", want, got)
	}
}

func TestHandleAvatarGiteaNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("GRAVATAR_URL", srv.URL)

	_ = env.Parse(&cfg)

	resetCaches()
	if err := fillHash(); err != nil {
		t.Fatalf("fillHash failed: %v", err)
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/avatar/b3ba9ac9a9461847e97fa0c39b4ba531", nil)

	avatarHandler(w, r)

	if got, want := w.Code, http.StatusOK; want != got {
		t.Errorf("Want response code %d, got %d", want, got)
	}

	_, imgType, err := image.Decode(w.Body)
	if err != nil {
		t.Errorf("%v while decoding response body", err)
	}

	if got, want := imgType, strPng; got != want {
		t.Errorf("Want image type '%s', got '%s'", want, got)
	}
}

func TestHandleAvatarSz(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/avatar/00000000000000000000000000000000?s=290", nil)

	avatarHandler(w, r)

	if got, want := w.Code, http.StatusOK; want != got {
		t.Errorf("Want response code %d, got %d", want, got)
	}

	_, imgType, err := image.Decode(w.Body)
	if err != nil {
		t.Errorf("%v while decoding response body", err)
	}

	if got, want := imgType, strPng; got != want {
		t.Errorf("Want image type '%s', got '%s'", want, got)
	}
}

func TestHandleAvatarSize(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/avatar/00000000000000000000000000000000?size=290", nil)

	avatarHandler(w, r)

	if got, want := w.Code, http.StatusOK; want != got {
		t.Errorf("Want response code %d, got %d", want, got)
	}

	_, imgType, err := image.Decode(w.Body)
	if err != nil {
		t.Errorf("%v while decoding response body", err)
	}

	if got, want := imgType, strPng; got != want {
		t.Errorf("Want image type '%s', got '%s'", want, got)
	}
}

func TestHandleAvatarSizePriorityAndDuplicates(t *testing.T) {
	tests := []struct {
		target string
		wantW  int
	}{
		{"/avatar/00000000000000000000000000000000?s=64&size=128", 128},
		{"/avatar/00000000000000000000000000000000?size=128&s=64", 64},
		{"/avatar/00000000000000000000000000000000?s=64&s=96", 96},
	}

	for _, tc := range tests {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, tc.target, nil)

		avatarHandler(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("%s: want status %d, got %d", tc.target, http.StatusOK, w.Code)
		}

		img, _, err := image.Decode(w.Body)
		if err != nil {
			t.Fatalf("%s: decode failed: %v", tc.target, err)
		}

		if got := img.Bounds().Dx(); got != tc.wantW {
			t.Errorf("%s: width = %d, want %d", tc.target, got, tc.wantW)
		}
	}
}

func TestHandleAvatarError(_ *testing.T) {
	avatarHandler(nil, nil)
}

func TestSanitizeHexHash(t *testing.T) {
	const validMD5 = "38Ff3520bdcc16a3bbe247f78a8e1610"

	got, ok := sanitizeHexHash(validMD5)
	if !ok || got != "38ff3520bdcc16a3bbe247f78a8e1610" {
		t.Errorf("Expected sanitized hash, got %q (ok=%v)", got, ok)
	}

	if _, ok = sanitizeHexHash("invalid-length"); ok {
		t.Errorf("Expected invalid length hash to be rejected")
	}

	if _, ok = sanitizeHexHash("zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"); ok {
		t.Errorf("Expected non-hex hash to be rejected")
	}
}

func TestFetchGravatarInvalidURL(t *testing.T) {
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("GRAVATAR_URL", "://invalid")

	_ = env.Parse(&cfg)

	if _, status := fetchGravatar(context.Background(), "b3ba9ac9a9461847e97fa0c39b4ba531"); status == gravatarFound {
		t.Errorf("Expected invalid Gravatar URL to fail")
	}
}

func TestParseAvatarQuerySize(t *testing.T) {
	tests := []struct {
		query string
		want  int
	}{
		{"", defaultAvatarSize},
		{"s=", defaultAvatarSize},
		{"s", defaultAvatarSize},
		{"&s=120", 120},
		{"s=120", 120},
		{"size=150", 150},
		{"s=120&size=150", 150},
		{"size=150&s=120", 120},
		{"s=120&s=200", 200},
		{"size=150&size=200", 200},
		{"s=&size=150", 150},
		{"size=150&s=", defaultAvatarSize},
		{"s=120&s=invalid", defaultAvatarSize},
		{"%73=%31%32%30", 120},
		{"a+b=1&size=96", 96},
		{"s=0", 0},
		{"s=2048", maxAvatarSize},
		{"s=5000", maxAvatarSize},
		{"s=99999999999999999999999999", maxAvatarSize},
		{"s=5000abc", defaultAvatarSize},
		{"s=-10", defaultAvatarSize},
		{"s=-99999999999999999999999999", defaultAvatarSize},
		{"s=invalid", defaultAvatarSize},
	}

	for _, tc := range tests {
		if got := parseAvatarQuery(tc.query).size; got != tc.want {
			t.Errorf("parseAvatarQuery(%q).size = %d, want %d", tc.query, got, tc.want)
		}
	}
}

func TestParseAvatarQueryAliasesAndDuplicates(t *testing.T) {
	tests := []struct {
		query string
		want  avatarQueryParams
	}{
		{
			query: "d=404&f=y&r=pg&initials=AB&name=Alice+Smith",
			want: avatarQueryParams{
				size: defaultAvatarSize, defaultParam: "404", forceDefault: true,
				rating: "pg", initials: "AB", name: "Alice Smith",
			},
		},
		{
			query: "default=identicon&forcedefault=Y&rating=x&s=64",
			want: avatarQueryParams{
				size: 64, defaultParam: "identicon", forceDefault: true, rating: "x",
			},
		},
		{
			query: "d=404&default=blank&f=y&forcedefault=n&r=g&rating=r",
			want: avatarQueryParams{
				size: defaultAvatarSize, defaultParam: "blank", forceDefault: false, rating: "r",
			},
		},
		{
			query: "default=mp&d=retro&forcedefault=n&f=y&rating=x&r=pg&initials=AA&initials=ZZ&name=A&name=B",
			want: avatarQueryParams{
				size: defaultAvatarSize, defaultParam: "retro", forceDefault: true,
				rating: "pg", initials: "ZZ", name: "B",
			},
		},
		{
			query: "d=https%3A%2F%2Fexample.com%2Fa.png&unknown=1",
			want: avatarQueryParams{
				size: defaultAvatarSize, defaultParam: "https://example.com/a.png",
			},
		},
		{
			query: "d=404&d=&f=y&f=",
			want:  avatarQueryParams{size: defaultAvatarSize},
		},
	}

	for _, tc := range tests {
		if got := parseAvatarQuery(tc.query); got != tc.want {
			t.Errorf("parseAvatarQuery(%q) = %+v, want %+v", tc.query, got, tc.want)
		}
	}
}

func TestResizeAvatarDimensions(t *testing.T) {
	const (
		origW   = 120
		origH   = 60
		scaledW = 40
		scaledH = 20
		wideW   = 400
		wideH   = 1
		smallW  = 20
	)

	src := image.NewNRGBA(image.Rect(0, 0, origW, origH))

	if got := resizeAvatar(src, 0); got != src {
		t.Errorf("Expected original image when targetWidth is 0")
	}

	if got := resizeAvatar(src, origW); got != src {
		t.Errorf("Expected original image when targetWidth equals source width")
	}

	empty := image.NewRGBA(image.Rect(0, 0, 0, 0))
	if got := resizeAvatar(empty, scaledW); got != empty {
		t.Errorf("Expected empty image to be returned unchanged")
	}

	scaled := resizeAvatar(src, scaledW)
	if scaled.Bounds().Dx() != scaledW || scaled.Bounds().Dy() != scaledH {
		t.Errorf("Got dimensions %dx%d, want %dx%d",
			scaled.Bounds().Dx(), scaled.Bounds().Dy(), scaledW, scaledH)
	}

	wide := image.NewRGBA(image.Rect(0, 0, wideW, wideH))
	clamped := resizeAvatar(wide, smallW)
	if clamped.Bounds().Dx() != smallW || clamped.Bounds().Dy() != minAvatarSize {
		t.Errorf("Got clamped dimensions %dx%d, want %dx%d",
			clamped.Bounds().Dx(), clamped.Bounds().Dy(), smallW, minAvatarSize)
	}
}

func buildTransparentTestImage() *image.NRGBA {
	const (
		dim        = 100
		innerStart = 40
		innerEnd   = 60
		edgeLow    = 39
		edgeHigh   = 60
		edgeAlpha  = 40
		fullByte   = 255
	)

	img := image.NewNRGBA(image.Rect(0, 0, dim, dim))
	for y := range dim {
		for x := range dim {
			switch {
			case x >= innerStart && x < innerEnd && y >= innerStart && y < innerEnd:
				img.SetNRGBA(x, y, color.NRGBA{R: fullByte, G: fullByte, B: fullByte, A: fullByte})
			case x == edgeLow || x == edgeHigh:
				img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: edgeAlpha})
			default:
				img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 0})
			}
		}
	}

	return img
}

func assertValidPremultipliedAlpha(t *testing.T, img image.Image) {
	t.Helper()

	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, a := img.At(x, y).RGBA()
			if r > a || g > a || b > a {
				t.Fatalf("Invalid premultiplied alpha at (%d,%d): R=%d G=%d B=%d A=%d",
					x, y, r, g, b, a)
			}
		}
	}
}

func verifyTransparentPNGSize(t *testing.T, src image.Image, targetSize int) {
	t.Helper()

	const (
		fullAlpha = 0xffff
		halfDiv   = 2
	)

	scaled := resizeAvatar(src, targetSize)
	assertValidPremultipliedAlpha(t, scaled)

	encoded, err := encodeAvatar(scaled, strPng)
	if err != nil {
		t.Fatalf("encodeAvatar failed for size %d: %v", targetSize, err)
	}

	decoded, format, err := image.Decode(bytes.NewReader(encoded))
	if err != nil || format != strPng {
		t.Fatalf("Decode PNG failed for size %d (format=%s): %v", targetSize, format, err)
	}

	assertValidPremultipliedAlpha(t, decoded)

	if r, g, b, a := decoded.At(0, 0).RGBA(); a != 0 || r != 0 || g != 0 || b != 0 {
		t.Errorf("Expected transparent corner (0,0) for size %d, got RGBA=(%d,%d,%d,%d)",
			targetSize, r, g, b, a)
	}

	mid := targetSize / halfDiv
	if r, _, _, a := decoded.At(mid, mid).RGBA(); a != fullAlpha || r != fullAlpha {
		t.Errorf("Expected opaque white center for size %d, got R=%d A=%d", targetSize, r, a)
	}
}

func TestResizeAvatarPNGTransparency(t *testing.T) {
	const (
		downSize = 53
		upSize   = 130
	)

	src := buildTransparentTestImage()

	for _, targetSize := range []int{downSize, upSize} {
		verifyTransparentPNGSize(t, src, targetSize)
	}
}

func TestResizeAvatarPalettedPNG(t *testing.T) {
	const (
		srcSize  = 16
		destSize = 32
		halfSize = 8
		fullByte = 255
	)

	palette := color.Palette{
		color.NRGBA{R: 0, G: 0, B: 0, A: 0},
		color.NRGBA{R: fullByte, G: 0, B: 0, A: fullByte},
	}
	palImg := image.NewPaletted(image.Rect(0, 0, srcSize, srcSize), palette)
	for y := halfSize; y < srcSize; y++ {
		for x := halfSize; x < srcSize; x++ {
			palImg.SetColorIndex(x, y, 1)
		}
	}

	scaled := resizeAvatar(palImg, destSize)
	if _, _, _, a := scaled.At(0, 0).RGBA(); a != 0 {
		t.Errorf("Expected transparent top-left corner on paletted PNG, got A=%d", a)
	}
}

func TestShardedCacheLRUEvictionAndExpiry(t *testing.T) {
	const (
		maxEntries = 16
		maxBytes   = 256
		maxItem    = 16
		ttlSec     = 10
	)

	cache := newShardedCache(maxEntries, maxBytes, maxItem)
	now := time.Now()
	exp := now.Add(ttlSec * time.Second)

	// Item exceeding maxItemSize should not be stored
	bigKey := cacheKey{hash: "oversized", size: defaultAvatarSize}
	cache.set(bigKey, cacheItem{data: make([]byte, maxItem+1), expiresAt: exp})
	if _, ok := cache.get(bigKey, now); ok {
		t.Errorf("Expected oversized item to be skipped")
	}

	// Key exceeding maxItemSize should also be skipped
	longHashKey := cacheKey{hash: strings.Repeat("a", maxItem+1), size: defaultAvatarSize}
	cache.set(longHashKey, cacheItem{data: []byte("x"), expiresAt: exp})
	if _, ok := cache.get(longHashKey, now); ok {
		t.Errorf("Expected item with oversized key hash to be skipped")
	}

	// Update existing item and deleteByHash
	k1 := cacheKey{hash: "hash1", size: defaultAvatarSize}
	cache.set(k1, cacheItem{data: []byte("12"), expiresAt: exp})
	cache.set(k1, cacheItem{data: []byte("1234"), expiresAt: exp})

	got, ok := cache.get(k1, now)
	if !ok || string(got.data) != "1234" {
		t.Fatalf("Expected updated item '1234', got %q (ok=%v)", string(got.data), ok)
	}

	// Expired item should be evicted on get
	expKey := cacheKey{hash: "expired", size: defaultAvatarSize}
	cache.set(expKey, cacheItem{data: []byte("ab"), expiresAt: now.Add(-time.Second)})
	if _, ok = cache.get(expKey, now); ok {
		t.Errorf("Expected expired item to miss")
	}

	// Force per-shard eviction by inserting many items into the same shard
	for i := range maxEntries * maxItem {
		cache.set(cacheKey{hash: "evict", size: i}, cacheItem{data: []byte("1234"), expiresAt: exp})
	}

	cache.deleteByHash("hash1")
	if _, ok = cache.get(k1, now); ok {
		t.Errorf("Expected deleteByHash to remove key")
	}
}

func makeSmallTestPNG(t *testing.T) []byte {
	t.Helper()

	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 120, G: 180, B: 240, A: 255})

	data, err := encodeAvatar(img, strPng)
	if err != nil {
		t.Fatalf("encodeAvatar failed: %v", err)
	}

	return data
}

func makeSmallTestJPEG(t *testing.T) []byte {
	t.Helper()

	const (
		dim  = 2
		colR = 120
		colG = 180
		colB = 240
		colA = 255
	)

	img := image.NewNRGBA(image.Rect(0, 0, dim, dim))
	img.SetNRGBA(0, 0, color.NRGBA{R: colR, G: colG, B: colB, A: colA})

	data, err := encodeAvatar(img, strJpeg)
	if err != nil {
		t.Fatalf("encodeAvatar jpeg failed: %v", err)
	}

	return data
}

func seedCachedTestHash(t *testing.T, hash string, imgData []byte) {
	t.Helper()

	resetCaches()
	now := time.Now()
	ldapCache.Store(&ldapSnapshot{
		entries: map[string]avatar{
			hash: {Image: imgData, LastUpdate: now},
		},
		updatedAt: now,
	})
}

func TestETagAndNotModified(t *testing.T) {
	const testHash = "11111111111111111111111111111111"

	seedCachedTestHash(t, testHash, makeSmallTestPNG(t))

	wGet := httptest.NewRecorder()
	rGet := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+testHash+".png", nil)
	avatarHandler(wGet, rGet)
	etag := wGet.Header().Get("ETag")
	if wGet.Code != http.StatusOK || etag == "" {
		t.Fatalf("Want 200 with ETag, got code=%d etag=%q", wGet.Code, etag)
	}

	for _, hdr := range []string{etag, "W/" + etag, `"other", ` + etag, "*"} {
		w304 := httptest.NewRecorder()
		r304 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+testHash, nil)
		r304.Header.Set("If-None-Match", hdr)
		avatarHandler(w304, r304)
		if w304.Code != http.StatusNotModified || w304.Body.Len() != 0 {
			t.Errorf("Want 304 empty body for If-None-Match=%q, got code=%d len=%d",
				hdr, w304.Code, w304.Body.Len())
		}
	}

	if etagMatches("", etag) || etagMatches(`"mismatch"`, etag) {
		t.Errorf("Expected non-matching ETag check to return false")
	}
}

func TestHeadAndMethodNotAllowed(t *testing.T) {
	const testHash = "11111111111111111111111111111111"

	seedCachedTestHash(t, testHash, makeSmallTestPNG(t))

	wPost := httptest.NewRecorder()
	rPost := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/avatar/"+testHash, nil)
	avatarHandler(wPost, rPost)
	if wPost.Code != http.StatusMethodNotAllowed {
		t.Errorf("Want 405 for POST, got %d", wPost.Code)
	}

	wHead := httptest.NewRecorder()
	rHead := httptest.NewRequestWithContext(context.Background(), http.MethodHead, "/avatar/"+testHash, nil)
	avatarHandler(wHead, rHead)
	if wHead.Code != http.StatusOK || wHead.Body.Len() != 0 || wHead.Header().Get(contentLengthHeader) == "" {
		t.Errorf("Unexpected HEAD response: code=%d len=%d", wHead.Code, wHead.Body.Len())
	}
}

func TestSingleflightConcurrency(t *testing.T) {
	const (
		hash    = "22222222222222222222222222222222"
		workers = 100
	)

	pngBytes := makeSmallTestPNG(t)
	var hits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+hash {
			hits.Add(1)
			time.Sleep(10 * time.Millisecond)
			w.Header().Set(contentType, "image/png")
			_, _ = w.Write(pngBytes)

			return
		}

		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("GRAVATAR_URL", srv.URL)
	t.Setenv("DEBUG", "true")
	_ = env.Parse(&cfg)

	resetCaches()
	now := time.Now()
	ldapCache.Store(&ldapSnapshot{
		entries:   map[string]avatar{},
		updatedAt: now,
	})

	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
				"/avatar/"+hash+"?s=64", nil)
			avatarHandler(w, r)
			if w.Code != http.StatusOK {
				t.Errorf("Unexpected status code: %d", w.Code)
			}
		})
	}
	wg.Wait()

	if got := hits.Load(); got != 1 {
		t.Errorf("Expected singleflight to coalesce %d requests into 1 Gravatar hit, got %d", workers, got)
	}
}

func TestLDAPSnapshotInvalidationAndHelpers(t *testing.T) {
	const hash = "33333333333333333333333333333333"

	now := time.Now()
	prev := &ldapSnapshot{
		entries: map[string]avatar{
			hash: {Image: []byte("old"), LastUpdate: now},
		},
		updatedAt: now,
	}
	renderCache.set(cacheKey{hash: hash, size: defaultAvatarSize}, cacheItem{
		data:      []byte("rendered"),
		expiresAt: now.Add(time.Minute),
	})

	next := make(map[string]avatar)
	storeLDAPEntry(next, hash, []byte("new"), now)
	invalidateLDAPRenderCache(prev, next)
	if _, ok := renderCache.get(cacheKey{hash: hash, size: defaultAvatarSize}, now); ok {
		t.Errorf("Expected renderCache entry to be invalidated when LDAP image changes")
	}

	origMax := maxTime
	maxTime = 0
	if got := refreshInterval(); got != defaultTimeout*time.Second {
		t.Errorf("Expected fallback refreshInterval, got %v", got)
	}
	maxTime = origMax

	// safeRefreshLDAP should recover cleanly when LDAP connection fails
	resetCaches()
	t.Setenv("LDAP_SERVER_FQDN", "127.0.0.1")
	t.Setenv("LDAP_PORT", "1")
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_SSL", "false")
	_ = env.Parse(&cfg)

	origMax = maxTime
	maxTime = 100 * time.Millisecond
	bgSvc := newService()
	bgSvc.startBackgroundRefresh()
	time.Sleep(75 * time.Millisecond)
	close(bgSvc.stopCh)
	bgSvc.wg.Wait()
	maxTime = origMax
}

func BenchmarkAvatarHandlerParallel(b *testing.B) {
	const benchHash = "44444444444444444444444444444444"

	img := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	pngBytes, err := encodeAvatar(img, strPng)
	if err != nil {
		b.Fatal(err)
	}

	cfg.Debug = false
	resetCaches()
	now := time.Now()
	ldapCache.Store(&ldapSnapshot{
		entries: map[string]avatar{
			benchHash: {Image: pngBytes, LastUpdate: now},
		},
		updatedAt: now,
	})

	// Warm rendered cache
	warmW := httptest.NewRecorder()
	warmR := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/avatar/"+benchHash+"?s=80", nil)
	avatarHandler(warmW, warmR)

	b.ResetTimer()
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
				"/avatar/"+benchHash+"?s=80", nil)
			avatarHandler(w, r)
		}
	})
}

func TestPrepareCertsNoSSL(t *testing.T) {
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_SSL", "false")
	t.Setenv("LDAP_TLS", "false")

	_ = env.Parse(&cfg)

	if err := prepareCerts(); err != nil {
		t.Errorf("Unexpected prepareCerts error when SSL/TLS disabled: %v", err)
	}
}

func stubExitFunc(t *testing.T) *int {
	t.Helper()

	prevExit := exitFunc
	code := 0
	exitFunc = func(c int) {
		code = c
	}
	t.Cleanup(func() {
		exitFunc = prevExit
	})

	return &code
}

func TestParseLogLevel(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		debug   bool
		want    slog.Level
		wantErr bool
	}{
		{name: "default info", raw: "", debug: false, want: slog.LevelInfo},
		{name: "debug fallback", raw: "", debug: true, want: slog.LevelDebug},
		{name: "explicit debug", raw: "debug", debug: false, want: slog.LevelDebug},
		{name: "explicit info overrides debug", raw: "INFO", debug: true, want: slog.LevelInfo},
		{name: "warn", raw: "warn", debug: false, want: slog.LevelWarn},
		{name: "warning alias", raw: "warning", debug: false, want: slog.LevelWarn},
		{name: logKeyError, raw: logKeyError, debug: false, want: slog.LevelError},
		{name: "invalid", raw: "trace", debug: false, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseLogLevel(tc.raw, tc.debug)
			if tc.wantErr {
				if err == nil {
					t.Errorf("Expected error for raw=%q, got nil", tc.raw)
				}

				return
			}

			if err != nil {
				t.Fatalf("Unexpected error for raw=%q: %v", tc.raw, err)
			}

			if got != tc.want {
				t.Errorf("Expected level %v, got %v", tc.want, got)
			}
		})
	}
}

func TestConfigureLoggerAndDebugLog(t *testing.T) {
	prevLogger := appLogger.Load()
	prevDebugEnabled := debugEnabled.Load()
	prevLevel := cfg.LogLevel
	prevFormat := cfg.LogFormat
	prevDebug := cfg.Debug
	t.Cleanup(func() {
		appLogger.Store(prevLogger)
		debugEnabled.Store(prevDebugEnabled)
		cfg.LogLevel = prevLevel
		cfg.LogFormat = prevFormat
		cfg.Debug = prevDebug
	})

	var buf bytes.Buffer
	cfg.LogLevel = ""
	cfg.LogFormat = "json"
	cfg.Debug = true
	if err := configureLogger(&buf); err != nil {
		t.Fatalf("Expected json logger config to succeed, got %v", err)
	}

	debugLog("hello-debug")
	debugLogPair("abc", logCached)
	if !strings.Contains(buf.String(), "hello-debug") || !strings.Contains(buf.String(), "abc"+logCached) {
		t.Errorf("Expected debug messages in log buffer, got %q", buf.String())
	}

	buf.Reset()
	cfg.LogLevel = logKeyError
	cfg.LogFormat = logFormatText
	if err := configureLogger(&buf); err != nil {
		t.Fatalf("Expected text logger config to succeed, got %v", err)
	}

	debugLog("suppressed")
	debugLogPair("suppressed", logCached)
	if buf.Len() != 0 {
		t.Errorf("Expected debug logs to be suppressed at error level, got %q", buf.String())
	}

	cfg.LogLevel = "invalid"
	if err := configureLogger(&buf); err == nil {
		t.Errorf("Expected error for invalid LOG_LEVEL")
	}

	cfg.LogLevel = "info"
	cfg.LogFormat = "xml"
	if err := configureLogger(&buf); err == nil {
		t.Errorf("Expected error for invalid LOG_FORMAT")
	}

	appLogger.Store(nil)
	if currentLogger() == nil {
		t.Errorf("Expected non-nil fallback logger")
	}
}

func TestRunMainErrors(t *testing.T) {
	t.Run("missing config", func(t *testing.T) {
		t.Setenv("LDAP_SERVER_FQDN", "")
		t.Setenv("LDAP_BIND_USER", "")
		t.Setenv("LDAP_BIND_PASSWORD", "")
		t.Setenv("LDAP_USER_BASE", "")

		if err := runMain(); err == nil {
			t.Errorf("Expected runMain to fail on missing config")
		}
	})

	t.Run("invalid log level", func(t *testing.T) {
		setBaseLDAPTestEnv(t)
		t.Setenv("LOG_LEVEL", "invalid")

		if err := runMain(); err == nil {
			t.Errorf("Expected runMain to fail on invalid LOG_LEVEL")
		}
	})

	t.Run("invalid gravatar url", func(t *testing.T) {
		setBaseLDAPTestEnv(t)
		t.Setenv("LOG_LEVEL", "info")
		t.Setenv("GRAVATAR_ENABLED", "true")
		t.Setenv("GRAVATAR_URL", "ftp://invalid.example")

		if err := runMain(); err == nil {
			t.Errorf("Expected runMain to fail on invalid GRAVATAR_URL")
		}
	})
}

func TestRunService(t *testing.T) {
	svc := newService()
	svcDone := make(chan struct{})

	go func() {
		if err := svc.run(); err != nil {
			t.Errorf("Cannot run service")
		}
		defer close(svcDone)
	}()

	<-svc.Running

	// do checks here

	if err := svc.shutdown(context.Background()); err != nil {
		t.Errorf("Cannot shutdown service gracefully")
	}

	<-svcDone
}

func TestRunWithContextGracefulShutdown(t *testing.T) {
	prevAddr := cfg.ListenAddr
	cfg.ListenAddr = "127.0.0.1:0"
	defer func() { cfg.ListenAddr = prevAddr }()

	svc := newService()
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- runWithContext(ctx, svc)
	}()

	<-svc.Running
	cancel()

	if err := <-done; err != nil {
		t.Errorf("Expected graceful shutdown without error, got %v", err)
	}
}

func TestGravatarClientTLSMinVersion(t *testing.T) {
	tr, ok := gravatarClient.Transport.(*http.Transport)
	if !ok || tr.TLSClientConfig == nil {
		t.Fatalf("Expected gravatarClient.Transport with non-nil TLSClientConfig")
	}

	if tr.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Errorf("Expected TLS MinVersion %d, got %d", tls.VersionTLS12, tr.TLSClientConfig.MinVersion)
	}
}

func TestMainBindError(t *testing.T) {
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp", serverPort)
	if err != nil {
		t.Errorf("%v", err)

		return
	}
	defer func() {
		if err = l.Close(); err != nil {
			t.Errorf("%v while closing connection", err)
		}
	}()

	exitCode := stubExitFunc(t)
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)

	main()
	if *exitCode != exitCodeError {
		t.Errorf("Expected exit code %d on bind error, got %d", exitCodeError, *exitCode)
	}
}

func TestCACertNoFile(t *testing.T) {
	t.Setenv("LDAP_SSL_CACERT_FILE", "/path/does/not/exist")
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)

	_ = env.Parse(&cfg)

	if err := prepareCerts(); err == nil {
		t.Errorf("Expected error when LDAP_SSL_CACERT_FILE does not exist")
	}
}

func TestCACertDevNull(t *testing.T) {
	t.Setenv("LDAP_SSL_CACERT_FILE", "/dev/null")
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)

	_ = env.Parse(&cfg)

	if err := prepareCerts(); err == nil {
		t.Errorf("Expected error when LDAP_SSL_CACERT_FILE has no valid PEM")
	}
}

func TestMainNoSSL(t *testing.T) {
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp", serverPort)
	if err != nil {
		t.Errorf("%v", err)

		return
	}
	defer func() {
		if err = l.Close(); err != nil {
			t.Errorf("%v while closing connection", err)
		}
	}()

	exitCode := stubExitFunc(t)
	t.Setenv("LDAP_SSL_CACERT_FILE", "/dev/null")
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_PORT", ldapPort)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_SSL", "false")

	main()
	if *exitCode != exitCodeError {
		t.Errorf("Expected exit code %d on bind error, got %d", exitCodeError, *exitCode)
	}
}

func TestMainUseTLS(t *testing.T) {
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp", serverPort)
	if err != nil {
		t.Errorf("%v", err)

		return
	}
	defer func() {
		if err = l.Close(); err != nil {
			t.Errorf("%v while closing connection", err)
		}
	}()

	exitCode := stubExitFunc(t)
	t.Setenv("LDAP_SSL_CACERT_FILE", "../certs/Certificate_Authority_cert.pem")
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_PORT", ldapPort)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_SSL", "false")
	t.Setenv("LDAP_TLS", "true")

	main()
	if *exitCode != exitCodeError {
		t.Errorf("Expected exit code %d on bind error, got %d", exitCodeError, *exitCode)
	}
}

func makePNGHeaderBomb(width, height uint32) []byte {
	const (
		ihdrDataLen  = 13
		ihdrTotalLen = 33
		ihdrBitDepth = 8
		ihdrRGBColor = 2
		pngSigLen    = 8
		chunkLenOff  = 8
		chunkTypeOff = 12
		widthOff     = 16
		heightOff    = 20
		depthOff     = 24
		colorOff     = 25
		crcOff       = 29
	)

	buf := make([]byte, ihdrTotalLen)
	copy(buf[:pngSigLen], "\x89PNG\r\n\x1a\n")
	binary.BigEndian.PutUint32(buf[chunkLenOff:chunkTypeOff], ihdrDataLen)
	copy(buf[chunkTypeOff:widthOff], "IHDR")
	binary.BigEndian.PutUint32(buf[widthOff:heightOff], width)
	binary.BigEndian.PutUint32(buf[heightOff:depthOff], height)
	buf[depthOff] = ihdrBitDepth
	buf[colorOff] = ihdrRGBColor
	crc := crc32.ChecksumIEEE(buf[chunkTypeOff:crcOff])
	binary.BigEndian.PutUint32(buf[crcOff:], crc)

	return buf
}

func TestDecodeAvatarLimits(t *testing.T) {
	const (
		bombDim  = 5000
		validDim = 100
	)

	if err := validateAvatarDimensions(0, validDim); err == nil {
		t.Errorf("Expected non-positive width to fail validation")
	}

	if err := validateAvatarDimensions(validDim, 0); err == nil {
		t.Errorf("Expected non-positive height to fail validation")
	}

	if err := validateAvatarDimensions(bombDim, validDim); err == nil {
		t.Errorf("Expected oversized width to fail validation")
	}

	if _, _, err := decodeAvatar(makePNGHeaderBomb(bombDim, bombDim)); err == nil {
		t.Errorf("Expected decompression bomb PNG header to be rejected")
	}

	if _, err := encodeAvatar(image.NewRGBA(image.Rect(0, 0, 1, 1)), "gif"); err == nil {
		t.Errorf("Expected unsupported image format to return an error")
	}
}

func TestResizeAvatarExtremeAspectRatio(t *testing.T) {
	const tallHeight = 4000

	tall := image.NewRGBA(image.Rect(0, 0, 1, tallHeight))
	scaled := resizeAvatar(tall, maxAvatarSize)

	if scaled.Bounds().Dx() > maxAvatarSize || scaled.Bounds().Dy() > maxAvatarSize {
		t.Errorf("Expected resized bounds <= %d, got %dx%d",
			maxAvatarSize, scaled.Bounds().Dx(), scaled.Bounds().Dy())
	}

	if scaled.Bounds().Dy() != maxAvatarSize {
		t.Errorf("Expected clamped height %d, got %d", maxAvatarSize, scaled.Bounds().Dy())
	}
}

func TestFetchGravatarOversizedBody(t *testing.T) {
	const testHash = "b3ba9ac9a9461847e97fa0c39b4ba531"

	oversized := make([]byte, maxRawAvatarBytes+1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(contentType, "image/jpeg")
		_, _ = w.Write(oversized)
	}))
	defer srv.Close()

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("GRAVATAR_URL", srv.URL)
	_ = env.Parse(&cfg)

	if _, status := fetchGravatar(context.Background(), testHash); status == gravatarFound {
		t.Errorf("Expected oversized Gravatar response to be rejected")
	}
}

func TestInvalidHashNoCachePollution(t *testing.T) {
	const longHashLen = 256

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("GRAVATAR_ENABLED", "false")
	t.Setenv("DEBUG", "true")
	_ = env.Parse(&cfg)

	resetCaches()
	ldapCache.Store(&ldapSnapshot{entries: map[string]avatar{}, updatedAt: time.Now()})

	longInvalid := strings.Repeat("z", longHashLen)
	for _, rawPath := range []string{"/avatar/bad%0a%0dinjected", "/avatar/" + longInvalid} {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, rawPath, nil)
		avatarHandler(w, r)

		if w.Code != http.StatusOK {
			t.Errorf("Want 200 for %q, got %d", rawPath, w.Code)
		}
	}

	now := time.Now()
	if _, ok := renderCache.get(cacheKey{hash: longInvalid, size: defaultAvatarSize}, now); ok {
		t.Errorf("Expected invalid hash not to be stored in renderCache")
	}

	if _, ok := renderCache.get(cacheKey{hash: defaultCacheHash, size: defaultAvatarSize}, now); !ok {
		t.Errorf("Expected default avatar to be cached under canonical key")
	}

	if svc := newService(); svc.httpServer.MaxHeaderBytes != defaultMaxHeaderSize {
		t.Errorf("Expected MaxHeaderBytes=%d, got %d", defaultMaxHeaderSize, svc.httpServer.MaxHeaderBytes)
	}
}

func TestUppercaseHashMatchesLDAP(t *testing.T) {
	const (
		lowerHash = "38ff3520bdcc16a3bbe247f78a8e1610"
		upperHash = "38FF3520BDCC16A3BBE247F78A8E1610"
	)

	var gravatarHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		gravatarHits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("GRAVATAR_URL", srv.URL)
	_ = env.Parse(&cfg)

	seedCachedTestHash(t, lowerHash, makeSmallTestPNG(t))

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+upperHash, nil)
	avatarHandler(w, r)

	if w.Code != http.StatusOK || w.Header().Get(contentType) != "image/png" {
		t.Errorf("Expected LDAP PNG avatar for uppercase hash, got code=%d ct=%q",
			w.Code, w.Header().Get(contentType))
	}

	if hits := gravatarHits.Load(); hits != 0 {
		t.Errorf("Expected 0 Gravatar hits for uppercase LDAP hash, got %d", hits)
	}
}

func TestRenderConcurrencyLimit(t *testing.T) {
	const hash = "55555555555555555555555555555555"

	seedCachedTestHash(t, hash, makeSmallTestPNG(t))

	for range maxConcurrentRenders {
		renderSem <- struct{}{}
	}
	defer func() {
		for range maxConcurrentRenders {
			<-renderSem
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/avatar/"+hash+"?s=64", nil)
	avatarHandler(w, r)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("Expected 503 when render queue is busy and context canceled, got %d", w.Code)
	}
}

func TestGravatarRedirectAndValidation(t *testing.T) {
	const testHash = "b3ba9ac9a9461847e97fa0c39b4ba531"

	var targetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.Header().Set(contentType, mimePng)
		_, _ = w.Write(defaultAvatar)
	}))
	defer targetSrv.Close()

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/"+testHash, http.StatusFound)
	}))
	defer redirectSrv.Close()

	htmlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(contentType, "text/html")
		_, _ = io.WriteString(w, "<html>not an image</html>")
	}))
	defer htmlSrv.Close()

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("GRAVATAR_URL", redirectSrv.URL)
	_ = env.Parse(&cfg)

	if _, status := fetchGravatar(context.Background(), testHash); status != gravatarTransientErr {
		t.Errorf("Expected Gravatar redirect to be treated as transient error, got %d", status)
	}

	if targetHits.Load() != 0 {
		t.Errorf("Expected redirect target not to be contacted")
	}

	cfg.GravatarURL = htmlSrv.URL
	if _, status := fetchGravatar(context.Background(), testHash); status != gravatarNotFound {
		t.Errorf("Expected non-image Gravatar response to be rejected as not found, got %d", status)
	}

	if _, err := validateGravatarURL("file:///etc/passwd"); err == nil {
		t.Errorf("Expected file:// GRAVATAR_URL to be rejected")
	}
}

func TestLDAPNormalizationAndGravatarFallback(t *testing.T) {
	const (
		eveMD5   = "38ff3520bdcc16a3bbe247f78a8e1610"
		walleMD5 = "a36eb7417b597b02acd447bb4b127a88"
	)

	both := indexMailHashes("  Eve@PixarStudios.COM  ", true)
	if len(both) != hashesPerEntry || both[0] != eveMD5 {
		t.Fatalf("Expected normalized MD5+SHA256 hashes, got %v", both)
	}

	shaOnly := indexMailHashes("Eve@PixarStudios.COM", false)
	if len(shaOnly) != 1 || len(shaOnly[0]) != sha256HexLen {
		t.Fatalf("Expected SHA256-only hash when allowMD5=false, got %v", shaOnly)
	}

	var gravatarHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		gravatarHits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("GRAVATAR_URL", srv.URL)
	_ = env.Parse(&cfg)

	resetCaches()
	if err := fillHash(); err != nil {
		t.Fatalf("fillHash failed: %v", err)
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+walleMD5, nil)
	avatarHandler(w, r)

	if w.Code != http.StatusOK || gravatarHits.Load() != 1 {
		t.Errorf("Expected LDAP user without photo to fall back to Gravatar: code=%d hits=%d",
			w.Code, gravatarHits.Load())
	}
}

func TestCorruptAvatarFallbackAndSecurityHeaders(t *testing.T) {
	const badHash = "66666666666666666666666666666666"

	seedCachedTestHash(t, badHash, []byte("not-a-valid-image"))

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+badHash, nil)
	avatarHandler(w, r)

	if w.Code != http.StatusOK || w.Body.Len() == 0 {
		t.Fatalf("Expected fallback JPEG instead of empty 200 OK, got code=%d len=%d", w.Code, w.Body.Len())
	}

	if w.Header().Get(contentTypeOptionsHeader) != contentTypeOptionsValue {
		t.Errorf("Missing X-Content-Type-Options: nosniff header")
	}

	if w.Header().Get(cspHeader) != cspValue {
		t.Errorf("Missing Content-Security-Policy header")
	}

	if w.Header().Get("X-XSS-Protection") != "" {
		t.Errorf("Expected deprecated X-XSS-Protection header to be omitted")
	}
}

func TestEndpointMethodsAndFeatureFlags(t *testing.T) {
	const eveMD5 = "38ff3520bdcc16a3bbe247f78a8e1610"

	wPostH := httptest.NewRecorder()
	rPostH := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/healthz", nil)
	healthzHandler(wPostH, rPostH)
	if wPostH.Code != http.StatusMethodNotAllowed {
		t.Errorf("Expected 405 for POST /healthz, got %d", wPostH.Code)
	}

	wPostV := httptest.NewRecorder()
	rPostV := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/version", nil)
	versionHandler(wPostV, rPostV)
	if wPostV.Code != http.StatusMethodNotAllowed {
		t.Errorf("Expected 405 for POST /version, got %d", wPostV.Code)
	}

	prevVer := cfg.VersionEndpointEnabled
	cfg.VersionEndpointEnabled = false
	defer func() { cfg.VersionEndpointEnabled = prevVer }()

	wDisV := httptest.NewRecorder()
	rDisV := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/version", nil)
	versionHandler(wDisV, rDisV)
	if wDisV.Code != http.StatusNotFound {
		t.Errorf("Expected 404 when VERSION_ENDPOINT_ENABLED=false, got %d", wDisV.Code)
	}

	prevMD5 := cfg.AllowMD5
	cfg.AllowMD5 = false
	defer func() { cfg.AllowMD5 = prevMD5 }()

	if got := normalizeRequestHash("/avatar/" + eveMD5); got != defaultCacheHash {
		t.Errorf("Expected MD5 hash to map to default when ALLOW_MD5=false, got %q", got)
	}
}

func TestStaleWhileRevalidateOnLDAPFailure(t *testing.T) {
	const (
		testHash   = "77777777777777777777777777777777"
		staleHours = 2
	)

	t.Setenv("LDAP_SERVER_FQDN", "127.0.0.1")
	t.Setenv("LDAP_PORT", "1")
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_SSL", "false")
	_ = env.Parse(&cfg)

	resetCaches()
	staleTime := time.Now().Add(-staleHours * time.Hour)
	ldapCache.Store(&ldapSnapshot{
		entries: map[string]avatar{
			testHash: {Image: makeSmallTestPNG(t), LastUpdate: staleTime},
		},
		updatedAt: staleTime,
	})

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+testHash, nil)
	avatarHandler(w, r)

	if w.Code != http.StatusOK || w.Header().Get(contentType) != mimePng {
		t.Errorf("Expected stale LDAP PNG to be served on refresh failure, got code=%d ct=%q",
			w.Code, w.Header().Get(contentType))
	}

	if lastLDAPFailNano.Load() == 0 {
		t.Errorf("Expected lastLDAPFailNano to be recorded after failed LDAP refresh")
	}
}

func TestGravatarNegativeCacheIsolatedFromPositive(t *testing.T) {
	const (
		positiveHash = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		negFlood     = defaultCacheMaxEntries * 2
	)

	resetCaches()
	now := time.Now()
	exp := now.Add(time.Minute)
	posKey := cacheKey{hash: positiveHash, size: rawAvatarKeySize}
	extCache.set(posKey, cacheItem{
		data:      makeSmallTestPNG(t),
		updatedAt: now,
		expiresAt: exp,
	})

	for i := range negFlood {
		negKey := cacheKey{hash: fmt.Sprintf("%032x", i), size: rawAvatarKeySize}
		extNegCache.set(negKey, cacheItem{
			updatedAt: now,
			expiresAt: exp,
			isDefault: true,
		})
	}

	if _, ok := extCache.get(posKey, now); !ok {
		t.Errorf("Expected positive extCache entry to remain unaffected by negative cache flood")
	}
}

func TestGravatarRateLimiter(t *testing.T) {
	const (
		hashA        = "cccccccccccccccccccccccccccccccc"
		hashB        = "dddddddddddddddddddddddddddddddd"
		expectedHits = 2
		refillDelay  = 1100 * time.Millisecond
	)

	unlimited := newTokenBucket(0)
	if !unlimited.allow(time.Now()) {
		t.Errorf("Expected zero-RPS token bucket to allow unlimited requests")
	}

	jpgBytes := makeSmallTestJPEG(t)
	var hits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set(contentType, mimeJpeg)
		_, _ = w.Write(jpgBytes)
	}))
	defer srv.Close()

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("GRAVATAR_URL", srv.URL)
	t.Setenv("GRAVATAR_RPS", "1")
	_ = env.Parse(&cfg)

	resetCaches()
	ldapCache.Store(&ldapSnapshot{entries: map[string]avatar{}, updatedAt: time.Now()})

	w1 := httptest.NewRecorder()
	r1 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+hashA, nil)
	avatarHandler(w1, r1)
	if w1.Code != http.StatusOK || w1.Header().Get(contentType) != mimeJpeg {
		t.Fatalf("Expected first request to fetch JPEG, got code=%d ct=%q",
			w1.Code, w1.Header().Get(contentType))
	}

	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+hashB, nil)
	avatarHandler(w2, r2)
	if w2.Code != http.StatusOK || w2.Header().Get(contentType) != mimePng || hits.Load() != 1 {
		t.Errorf("Expected second immediate request to be rate-limited: code=%d ct=%q hits=%d",
			w2.Code, w2.Header().Get(contentType), hits.Load())
	}

	time.Sleep(refillDelay)

	w3 := httptest.NewRecorder()
	r3 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+hashB, nil)
	avatarHandler(w3, r3)
	if w3.Code != http.StatusOK || w3.Header().Get(contentType) != mimeJpeg || hits.Load() != expectedHits {
		t.Errorf("Expected request after refill to fetch JPEG: code=%d ct=%q hits=%d",
			w3.Code, w3.Header().Get(contentType), hits.Load())
	}
}

func TestGravatarTransientErrorNotCached(t *testing.T) {
	const testHash = "88888888888888888888888888888888"

	jpgBytes := makeSmallTestJPEG(t)
	var attempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}

		w.Header().Set(contentType, mimeJpeg)
		_, _ = w.Write(jpgBytes)
	}))
	defer srv.Close()

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("GRAVATAR_URL", srv.URL)
	_ = env.Parse(&cfg)

	resetCaches()
	ldapCache.Store(&ldapSnapshot{entries: map[string]avatar{}, updatedAt: time.Now()})

	w1 := httptest.NewRecorder()
	r1 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+testHash, nil)
	avatarHandler(w1, r1)
	if w1.Code != http.StatusOK || w1.Header().Get(contentType) != mimePng {
		t.Fatalf("Expected default PNG fallback on transient 503, got code=%d ct=%q",
			w1.Code, w1.Header().Get(contentType))
	}

	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+testHash, nil)
	avatarHandler(w2, r2)
	if w2.Code != http.StatusOK || w2.Header().Get(contentType) != mimeJpeg {
		t.Errorf("Expected retry to fetch JPEG after transient error, got code=%d ct=%q (attempts=%d)",
			w2.Code, w2.Header().Get(contentType), attempts.Load())
	}
}

func TestClientCancelDoesNotPoisonGravatarCache(t *testing.T) {
	const (
		testHash   = "99999999999999999999999999999999"
		slowWaitMs = 50
	)

	pngBytes := makeSmallTestPNG(t)
	started := make(chan struct{})
	release := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.Header().Set(contentType, mimePng)
		_, _ = w.Write(pngBytes)
	}))
	defer srv.Close()

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("GRAVATAR_URL", srv.URL)
	_ = env.Parse(&cfg)

	resetCaches()
	ldapCache.Store(&ldapSnapshot{entries: map[string]avatar{}, updatedAt: time.Now()})

	ctx1, cancel1 := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(ctx1, http.MethodGet, "/avatar/"+testHash, nil)
		avatarHandler(w, r)
	})

	<-started
	cancel1()
	time.Sleep(slowWaitMs * time.Millisecond)
	close(release)
	wg.Wait()

	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+testHash, nil)
	avatarHandler(w2, r2)
	if w2.Code != http.StatusOK || w2.Header().Get(contentType) != mimePng {
		t.Errorf("Expected real PNG avatar after peer cancel, got code=%d ct=%q",
			w2.Code, w2.Header().Get(contentType))
	}
}

func TestClientCancelDoesNotFailPeerRenderSingleflight(t *testing.T) {
	const (
		testHash   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		waitStepMs = 20
	)

	seedCachedTestHash(t, testHash, makeSmallTestPNG(t))

	for range maxConcurrentRenders {
		renderSem <- struct{}{}
	}
	released := false
	defer func() {
		if !released {
			for range maxConcurrentRenders {
				<-renderSem
			}
		}
	}()

	ctx1, cancel1 := context.WithCancel(context.Background())
	w1 := httptest.NewRecorder()
	w2 := httptest.NewRecorder()

	var wg sync.WaitGroup
	wg.Go(func() {
		r := httptest.NewRequestWithContext(ctx1, http.MethodGet, "/avatar/"+testHash+"?s=64", nil)
		avatarHandler(w1, r)
	})
	time.Sleep(waitStepMs * time.Millisecond)
	wg.Go(func() {
		r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+testHash+"?s=64", nil)
		avatarHandler(w2, r)
	})

	time.Sleep(waitStepMs * time.Millisecond)
	cancel1()
	time.Sleep(waitStepMs * time.Millisecond)

	for range maxConcurrentRenders {
		<-renderSem
	}
	released = true
	wg.Wait()

	if w1.Code != http.StatusServiceUnavailable {
		t.Errorf("Expected canceled client to get 503, got %d", w1.Code)
	}

	if w2.Code != http.StatusOK || w2.Header().Get(contentType) != mimePng {
		t.Errorf("Expected peer client to succeed with PNG, got code=%d ct=%q",
			w2.Code, w2.Header().Get(contentType))
	}
}

func (w *failResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}

	return w.header
}

func (w *failResponseWriter) Write(_ []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}

	return 0, errTestWrite
}

func (w *failResponseWriter) WriteHeader(statusCode int) {
	w.status = statusCode
}

func setBaseLDAPTestEnv(t *testing.T) {
	t.Helper()

	prevCfg := cfg
	t.Cleanup(func() {
		cfg = prevCfg
	})

	cfg = config{
		GravatarRPS:            defaultGravatarRPS,
		ListenAddr:             serverPort,
		AllowMD5:               true,
		VersionEndpointEnabled: true,
	}

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
}

func TestTokenBucketReconfigureAndLazyInit(t *testing.T) {
	const initialRPS = 5

	now := time.Now()
	tb := newTokenBucket(initialRPS)
	tb.reset()

	if !tb.allow(now) {
		t.Fatalf("Expected positive-rate bucket after reset to allow request")
	}

	tb.configure(0, now)
	if !tb.allow(now) {
		t.Errorf("Expected disabled bucket after configure(0) to allow requests")
	}
}

func TestLDAPIndexingEdgeCases(t *testing.T) {
	setBaseLDAPTestEnv(t)
	_ = env.Parse(&cfg)

	if got := indexMailHashes("   ", true); got != nil {
		t.Errorf("Expected nil hashes for blank email, got %v", got)
	}

	bigEntry := &ldap.Entry{
		DN: "uid=oversized,ou=users,dc=example,dc=org",
		Attributes: []*ldap.EntryAttribute{
			{
				Name:   cfg.LdapEmailAttr,
				Values: []string{"oversized@example.org"},
			},
			{
				Name:       cfg.LdapAvatarAttr,
				ByteValues: [][]byte{make([]byte, maxLDAPAvatarBytes+1)},
			},
		},
	}

	next := make(map[string]avatar)
	indexLDAPEntry(bigEntry, next, time.Now())
	if len(next) != 0 {
		t.Errorf("Expected oversized LDAP avatar to be skipped, got %d entries", len(next))
	}
}

func TestLDAPTLSAndDialErrors(t *testing.T) {
	const missingCA = "/path/does/not/exist/ca.pem"

	setBaseLDAPTestEnv(t)
	t.Setenv("LDAP_SSL", "true")
	t.Setenv("LDAP_TLS", "false")
	t.Setenv("LDAP_SSL_CACERT_FILE", missingCA)
	_ = env.Parse(&cfg)

	if err := fillHash(); err == nil {
		t.Errorf("Expected error for missing CA file with LDAP_SSL=true")
	}

	cfg.CAcrtFile = ""
	t.Setenv("LDAP_SSL_CACERT_FILE", "")
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("LDAP_SERVER_FQDN", "127.0.0.1")
	t.Setenv("LDAP_PORT", "1")
	_ = env.Parse(&cfg)

	if err := fillHash(); err == nil {
		t.Errorf("Expected ldaps dial failure on unreachable port")
	}

	setBaseLDAPTestEnv(t)
	t.Setenv("LDAP_PORT", ldapPort)
	t.Setenv("LDAP_SSL", "false")
	t.Setenv("LDAP_TLS", "true")
	t.Setenv("LDAP_SSL_CACERT_FILE", missingCA)
	_ = env.Parse(&cfg)

	if err := fillHash(); err == nil {
		t.Errorf("Expected StartTLS preparation error for missing CA file")
	}
}

func TestLDAPStartTLSHandshakeError(t *testing.T) {
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen failed: %v", err)
	}

	var wg sync.WaitGroup
	wg.Go(func() {
		if conn, acceptErr := ln.Accept(); acceptErr == nil {
			var buf [1]byte
			_, _ = conn.Read(buf[:])
			_ = conn.Close()
		}
	})
	defer func() {
		_ = ln.Close()
		wg.Wait()
	}()

	_, port, splitErr := net.SplitHostPort(ln.Addr().String())
	if splitErr != nil {
		t.Fatalf("SplitHostPort failed: %v", splitErr)
	}

	setBaseLDAPTestEnv(t)
	t.Setenv("LDAP_SERVER_FQDN", "127.0.0.1")
	t.Setenv("LDAP_PORT", port)
	t.Setenv("LDAP_SSL", "false")
	t.Setenv("LDAP_TLS", "true")
	t.Setenv("LDAP_VERIFY_CERT", "false")
	_ = env.Parse(&cfg)

	if err = fillHash(); err == nil {
		t.Errorf("Expected StartTLS error when peer closes connection")
	}
}

func TestLDAPBindAndSearchErrors(t *testing.T) {
	const ldapsPort = "636"

	setBaseLDAPTestEnv(t)
	t.Setenv("LDAP_PORT", ldapsPort)
	t.Setenv("LDAP_SSL", "true")
	t.Setenv("LDAP_TLS", "false")
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd+"-invalid")
	_ = env.Parse(&cfg)

	if err := fillHash(); err == nil {
		t.Errorf("Expected LDAP bind error with wrong credentials")
	}

	setBaseLDAPTestEnv(t)
	t.Setenv("LDAP_PORT", ldapsPort)
	t.Setenv("LDAP_SSL", "true")
	t.Setenv("LDAP_TLS", "false")
	t.Setenv("LDAP_USER_BASE", "ou=missing,"+conf.LdapUserBase)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	_ = env.Parse(&cfg)

	if err := fillHash(); err == nil {
		t.Errorf("Expected LDAP search error for non-existent user base")
	}
}

func TestHandlerHeadAndWriteErrors(t *testing.T) {
	const testHash = "12121212121212121212121212121212"

	prevVer := cfg.VersionEndpointEnabled
	cfg.VersionEndpointEnabled = true
	defer func() { cfg.VersionEndpointEnabled = prevVer }()

	wHeadV := httptest.NewRecorder()
	rHeadV := httptest.NewRequestWithContext(context.Background(), http.MethodHead, "/version", nil)
	versionHandler(wHeadV, rHeadV)
	if wHeadV.Code != http.StatusOK || wHeadV.Body.Len() != 0 {
		t.Errorf("Expected 200 empty body for HEAD /version, got code=%d len=%d",
			wHeadV.Code, wHeadV.Body.Len())
	}

	wHeadH := httptest.NewRecorder()
	rHeadH := httptest.NewRequestWithContext(context.Background(), http.MethodHead, "/healthz", nil)
	healthzHandler(wHeadH, rHeadH)
	if wHeadH.Code != http.StatusOK || wHeadH.Body.Len() != 0 {
		t.Errorf("Expected 200 empty body for HEAD /healthz, got code=%d len=%d",
			wHeadH.Code, wHeadH.Body.Len())
	}

	rGetV := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/version", nil)
	versionHandler(&failResponseWriter{}, rGetV)

	rGetH := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/healthz", nil)
	healthzHandler(&failResponseWriter{}, rGetH)

	seedCachedTestHash(t, testHash, makeSmallTestPNG(t))
	fw := &failResponseWriter{}
	rGetA := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+testHash, nil)
	avatarHandler(fw, rGetA)
	if fw.status != http.StatusOK {
		t.Errorf("Expected status 200 before write failure, got %d", fw.status)
	}

	prevAddr := cfg.ListenAddr
	cfg.ListenAddr = ""
	svc := newService()
	cfg.ListenAddr = prevAddr
	if svc.httpServer.Addr != serverPort {
		t.Errorf("Expected fallback addr %q, got %q", serverPort, svc.httpServer.Addr)
	}
}

func TestMainGravatarHTTPWarning(t *testing.T) {
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp", serverPort)
	if err != nil {
		t.Errorf("%v", err)

		return
	}
	defer func() {
		if closeErr := l.Close(); closeErr != nil {
			t.Errorf("%v while closing listener", closeErr)
		}
	}()

	exitCode := stubExitFunc(t)
	setBaseLDAPTestEnv(t)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("GRAVATAR_URL", "http://127.0.0.1:8080")

	main()
	if *exitCode != exitCodeError {
		t.Errorf("Expected exit code %d on bind error, got %d", exitCodeError, *exitCode)
	}
}

func TestExternalCacheHitsAcrossSizes(t *testing.T) {
	const (
		posHash          = "d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1"
		negHash          = "d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2"
		wantGravatarHits = 2
	)

	pngBytes := makeSmallTestPNG(t)
	var hits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/"+posHash {
			w.Header().Set(contentType, mimePng)
			_, _ = w.Write(pngBytes)

			return
		}

		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	setBaseLDAPTestEnv(t)
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("GRAVATAR_URL", srv.URL)
	t.Setenv("DEBUG", "true")
	_ = env.Parse(&cfg)

	resetCaches()
	ldapCache.Store(&ldapSnapshot{entries: map[string]avatar{}, updatedAt: time.Now()})

	for _, path := range []string{
		"/avatar/" + posHash + "?s=64",
		"/avatar/" + posHash + "?s=96",
		"/avatar/" + negHash + "?s=64",
		"/avatar/" + negHash + "?s=96",
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
		avatarHandler(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("Expected 200 for %q, got %d", path, w.Code)
		}
	}

	if got := hits.Load(); got != wantGravatarHits {
		t.Errorf("Expected %d upstream Gravatar hits after cache reuse, got %d", wantGravatarHits, got)
	}

	posKey := cacheKey{hash: posHash, size: rawAvatarKeySize}
	if _, err := doExternalFetch(context.Background(), posHash, posKey); err != nil {
		t.Errorf("Unexpected doExternalFetch error on warm cache: %v", err)
	}
}

func TestExternalDirectAndCanceledPaths(t *testing.T) {
	const validHash = "d3d3d3d3d3d3d3d3d3d3d3d3d3d3d3d3"

	setBaseLDAPTestEnv(t)
	t.Setenv("GRAVATAR_ENABLED", "true")
	t.Setenv("DEBUG", "true")
	_ = env.Parse(&cfg)

	resetCaches()

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	canceledRes := fetchExternalAvatar(canceledCtx, validHash)
	if !canceledRes.isDefault || !canceledRes.transient {
		t.Errorf("Expected transient default avatar when context is canceled, got %+v", canceledRes)
	}

	badRes := resolveExternalBytes(context.Background(), "bad-hash")
	if !badRes.isDefault || badRes.cacheable || badRes.transient {
		t.Errorf("Expected non-cacheable non-transient default for invalid hash, got %+v", badRes)
	}

	cfg.GravatarEnabled = false
	disabledRes := resolveExternalBytes(context.Background(), validHash)
	if !disabledRes.isDefault || disabledRes.cacheable || disabledRes.transient {
		t.Errorf("Expected non-cacheable non-transient default when Gravatar disabled, got %+v", disabledRes)
	}
}

func TestFetchGravatarFailureModes(t *testing.T) {
	const (
		emptyHash   = "e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1"
		corruptHash = "e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2"
		truncHash   = "e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3"
	)

	if _, st := fetchGravatar(context.Background(), "not-hex"); st != gravatarNotFound {
		t.Errorf("Expected gravatarNotFound for invalid hash, got %d", st)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + emptyHash:
			w.Header().Set(contentType, mimePng)
			w.WriteHeader(http.StatusOK)
		case "/" + corruptHash:
			w.Header().Set(contentType, mimePng)
			_, _ = io.WriteString(w, "corrupt-image-bytes")
		case "/" + truncHash:
			w.Header().Set(contentType, mimePng)
			w.Header().Set(contentLengthHeader, "64")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "part")
			rc := http.NewResponseController(w)
			_ = rc.Flush()
			if conn, _, err := rc.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}))

	setBaseLDAPTestEnv(t)
	t.Setenv("GRAVATAR_URL", srv.URL)
	_ = env.Parse(&cfg)

	if _, st := fetchGravatar(context.Background(), emptyHash); st != gravatarNotFound {
		t.Errorf("Expected empty 200 response to return gravatarNotFound, got %d", st)
	}

	if _, st := fetchGravatar(context.Background(), corruptHash); st != gravatarNotFound {
		t.Errorf("Expected corrupt 200 image to return gravatarNotFound, got %d", st)
	}

	if _, st := fetchGravatar(context.Background(), truncHash); st != gravatarTransientErr {
		t.Errorf("Expected truncated body to return gravatarTransientErr, got %d", st)
	}

	srv.Close()
	if _, st := fetchGravatar(context.Background(), emptyHash); st != gravatarTransientErr {
		t.Errorf("Expected closed server to return gravatarTransientErr, got %d", st)
	}
}

func TestGravatarConcurrencySlotExhausted(t *testing.T) {
	const validHash = "e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4"

	setBaseLDAPTestEnv(t)
	t.Setenv("GRAVATAR_URL", "https://example.org/avatar")
	_ = env.Parse(&cfg)

	for range maxConcurrentGravatar {
		gravatarSem <- struct{}{}
	}
	defer func() {
		for range maxConcurrentGravatar {
			<-gravatarSem
		}
	}()

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, st := fetchGravatar(canceledCtx, validHash); st != gravatarTransientErr {
		t.Errorf("Expected gravatarTransientErr when gravatarSem is full, got %d", st)
	}
}

func TestLDAPStaleEntryAndNilSnapshot(t *testing.T) {
	const (
		staleHash  = "f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1"
		staleHours = 2
	)

	setBaseLDAPTestEnv(t)
	t.Setenv("LDAP_SERVER_FQDN", "127.0.0.1")
	t.Setenv("LDAP_PORT", "1")
	t.Setenv("LDAP_SSL", "false")
	_ = env.Parse(&cfg)

	resetCaches()
	now := time.Now()
	ldapCache.Store(&ldapSnapshot{
		entries: map[string]avatar{
			staleHash: {
				Image:      makeSmallTestPNG(t),
				LastUpdate: now.Add(-staleHours * time.Hour),
			},
		},
		updatedAt: now,
	})

	if err := refreshLDAP(false); err != nil {
		t.Errorf("Expected fresh snapshot to skip non-forced LDAP refresh, got %v", err)
	}

	if av, ok := lookupLDAPAvatar(staleHash); !ok || len(av.Image) == 0 {
		t.Errorf("Expected stale LDAP entry to be served when forced refresh fails")
	}

	resetCaches()
	if _, ok := lookupLDAPAvatar(staleHash); ok {
		t.Errorf("Expected lookupLDAPAvatar to miss when snapshot is nil and LDAP unreachable")
	}
}

func TestRenderEdgeCasesAndFallbackFailure(t *testing.T) {
	const (
		tinyDim  = 16
		warmHash = "f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2"
		badHash  = "f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3"
	)

	if _, _, err := decodeAvatar(makePNGHeaderBomb(tinyDim, tinyDim)); err == nil {
		t.Errorf("Expected truncated PNG with valid dimensions to fail image.Decode")
	}

	pngBytes := makeSmallTestPNG(t)
	for range maxConcurrentRenders {
		renderSem <- struct{}{}
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, busyErr := renderAvatarBytes(canceledCtx, avatar{Image: pngBytes}, defaultAvatarSize, time.Now())
	for range maxConcurrentRenders {
		<-renderSem
	}
	if !errors.Is(busyErr, errRenderBusy) {
		t.Errorf("Expected errRenderBusy from renderAvatarBytes, got %v", busyErr)
	}

	resetCaches()
	warmKey := cacheKey{hash: warmHash, size: defaultAvatarSize}
	renderCache.set(warmKey, cacheItem{data: pngBytes, expiresAt: time.Now().Add(time.Minute)})
	if _, err := doRenderAvatar(context.Background(), warmKey, avatar{}); err != nil {
		t.Errorf("Unexpected error on warm renderCache in doRenderAvatar: %v", err)
	}

	origDefault := defaultAvatar
	defaultAvatar = []byte("corrupt-default-avatar")
	defer func() {
		defaultAvatar = origDefault
		resetCaches()
	}()

	seedCachedTestHash(t, badHash, []byte("corrupt-user-avatar"))
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+badHash, nil)
	avatarHandler(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("Expected 500 when both user and fallback avatars fail to decode, got %d", w.Code)
	}
}

func TestGravatarTransportAndEarlyHeaderAbort(t *testing.T) {
	const (
		validHash = "f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4"
		hugeSize  = "10485760"
	)

	tr, ok := gravatarClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Expected *http.Transport on gravatarClient")
	}

	if !tr.ForceAttemptHTTP2 || !tr.DisableCompression {
		t.Errorf("Expected ForceAttemptHTTP2=true and DisableCompression=true, got h2=%v nocomp=%v",
			tr.ForceAttemptHTTP2, tr.DisableCompression)
	}

	var gotAccept atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAccept.Store(r.Header.Get("Accept"))
		w.Header().Set(contentType, mimeJpeg)
		w.Header().Set(contentLengthHeader, hugeSize)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	setBaseLDAPTestEnv(t)
	t.Setenv("GRAVATAR_URL", srv.URL)
	_ = env.Parse(&cfg)
	resetCaches()

	if _, st := fetchGravatar(context.Background(), validHash); st != gravatarNotFound {
		t.Errorf("Expected oversized Content-Length header to abort early as gravatarNotFound, got %d", st)
	}

	if accept, _ := gotAccept.Load().(string); accept != acceptHeaderValue {
		t.Errorf("Expected Accept header %q, got %q", acceptHeaderValue, accept)
	}
}

func TestParseAvatarQueryErrorsAndZeroAllocs(t *testing.T) {
	const (
		allocRuns    = 100
		expectedSize = 140
		lowerMD5     = "38ff3520bdcc16a3bbe247f78a8e1610"
	)

	if got := parseAvatarQuery("bad%zz=1&s=140").size; got != expectedSize {
		t.Errorf("Expected valid s after bad escape token, got %d", got)
	}

	if got := parseAvatarQuery("s=%zz").size; got != defaultAvatarSize {
		t.Errorf("Expected default size on bad value escape, got %d", got)
	}

	if got := parseAvatarQuery("s=140&s=%zz").size; got != expectedSize {
		t.Errorf("Expected previous valid s to remain on bad value escape, got %d", got)
	}

	rawAllocs := testing.AllocsPerRun(allocRuns, func() {
		_ = parseAvatarQuery("d=identicon&r=g&s=128&f=y&initials=AB&name=Alice")
	})
	if rawAllocs != 0 {
		t.Errorf("Expected 0 allocs in parseAvatarQuery, got %v", rawAllocs)
	}

	hashAllocs := testing.AllocsPerRun(allocRuns, func() {
		_, _ = sanitizeHexHash(lowerMD5)
	})
	if hashAllocs != 0 {
		t.Errorf("Expected 0 allocs in sanitizeHexHash for lowercase hash, got %v", hashAllocs)
	}
}

func TestCachePurgeExpiredPriorityEvictionAndDelete(t *testing.T) {
	const (
		totalEntries = numCacheShards
		maxBytes     = 4096
		maxItem      = 512
		ttlSec       = 30
	)

	cache := newShardedCache(totalEntries, maxBytes, maxItem)
	now := time.Now()

	expiredKey := cacheKey{hash: "exp-item", size: 1}
	targetShard := cache.shardFor(expiredKey)

	var liveKey, nextKey cacheKey
	for i := 2; i < 10000; i++ {
		cand := cacheKey{hash: "cand", size: i}
		if cache.shardFor(cand) == targetShard {
			if liveKey.hash == "" {
				liveKey = cand
			} else {
				nextKey = cand

				break
			}
		}
	}

	// Single-entry shard: insert expired item, then replace via priority expiry on set.
	targetShard.maxEntries = 2
	cache.set(liveKey, cacheItem{
		data:      []byte("live"),
		updatedAt: now,
		expiresAt: now.Add(ttlSec * time.Second),
	})
	cache.set(expiredKey, cacheItem{
		data:      []byte("expired"),
		updatedAt: now,
		expiresAt: now.Add(-time.Second),
	})

	// Make expiredKey MRU in raw structure so naive tail eviction would drop liveKey.
	cache.set(nextKey, cacheItem{
		data:      []byte("next"),
		updatedAt: now,
		expiresAt: now.Add(ttlSec * time.Second),
	})

	if _, ok := cache.get(liveKey, now); !ok {
		t.Errorf("Expected live entry to survive when expired entry can be evicted first")
	}

	cache.delete(liveKey)
	if _, ok := cache.get(liveKey, now); ok {
		t.Errorf("Expected cache.delete to remove liveKey")
	}

	purgeExpiredCaches(now.Add(ttlSec * 2 * time.Second))
	cache.purgeExpired(now.Add(ttlSec * 2 * time.Second))
	if _, ok := cache.get(nextKey, now.Add(ttlSec*2*time.Second)); ok {
		t.Errorf("Expected purgeExpired to remove expired entries")
	}
}

func TestLDAPFilterAndPagingHelpers(t *testing.T) {
	const personFilter = "(objectclass=person)"

	if got := buildLDAPSearchFilter("(objectclass=inetOrgPerson)", "mail", "jpegPhoto"); got !=
		"(&(objectclass=inetOrgPerson)(mail=*)(jpegPhoto=*))" {
		t.Errorf("Unexpected composite LDAP filter: %q", got)
	}

	if got := buildLDAPSearchFilter("objectclass=inetOrgPerson", "mail", "jpegPhoto"); got != "objectclass=inetOrgPerson" {
		t.Errorf("Expected non-parenthesized filter fallback, got %q", got)
	}

	if got := buildLDAPSearchFilter(personFilter, "", "jpegPhoto"); got != personFilter {
		t.Errorf("Expected empty attr fallback, got %q", got)
	}

	if got := buildLDAPSearchFilter(personFilter, "1invalid", "jpegPhoto"); got != personFilter {
		t.Errorf("Expected leading-digit attr fallback, got %q", got)
	}

	if got := buildLDAPSearchFilter(personFilter, "mail;lang-en", "jpegPhoto"); got != personFilter {
		t.Errorf("Expected special attr fallback, got %q", got)
	}

	paging := ldap.NewControlPaging(ldapPageSize)
	paging.SetCookie([]byte("cookie-1"))
	if got := extractPagingCookie([]ldap.Control{paging}); !bytes.Equal(got, []byte("cookie-1")) {
		t.Errorf("Expected paging cookie 'cookie-1', got %q", got)
	}

	if got := extractPagingCookie(nil); got != nil {
		t.Errorf("Expected nil cookie when no paging control present, got %v", got)
	}
}

func TestLDAPIndexingSkipsIncompleteOrCorruptEntries(t *testing.T) {
	const userMail = "dedup@example.org"

	setBaseLDAPTestEnv(t)
	_ = env.Parse(&cfg)

	now := time.Now()
	validImg := makeSmallTestPNG(t)
	next := make(map[string]avatar)

	indexLDAPEntry(&ldap.Entry{DN: "uid=nomail"}, next, now)
	indexLDAPEntry(&ldap.Entry{
		DN:         "uid=noavatar",
		Attributes: []*ldap.EntryAttribute{{Name: cfg.LdapEmailAttr, Values: []string{userMail}}},
	}, next, now)
	indexLDAPEntry(&ldap.Entry{
		DN: "uid=blankmail",
		Attributes: []*ldap.EntryAttribute{
			{Name: cfg.LdapEmailAttr, Values: []string{"   "}},
			{Name: cfg.LdapAvatarAttr, ByteValues: [][]byte{validImg}},
		},
	}, next, now)
	indexLDAPEntry(&ldap.Entry{
		DN: "uid=corrupt",
		Attributes: []*ldap.EntryAttribute{
			{Name: cfg.LdapEmailAttr, Values: []string{userMail}},
			{Name: cfg.LdapAvatarAttr, ByteValues: [][]byte{[]byte("not-an-image")}},
		},
	}, next, now)
	if len(next) != 0 {
		t.Fatalf("Expected invalid/incomplete entries to be skipped, got %d", len(next))
	}
}

func TestLDAPDeduplicationAndNewEntryInvalidation(t *testing.T) {
	const (
		userMail  = "dedup@example.org"
		addedHash = "f5f5f5f5f5f5f5f5f5f5f5f5f5f5f5f5"
	)

	setBaseLDAPTestEnv(t)
	_ = env.Parse(&cfg)

	now := time.Now()
	validImg := makeSmallTestPNG(t)
	hashes := indexMailHashes(userMail, true)
	prev := &ldapSnapshot{
		entries: map[string]avatar{
			hashes[0]: {Image: validImg, LastUpdate: now.Add(-time.Minute)},
		},
		updatedAt: now.Add(-time.Minute),
	}

	dupBuf := append([]byte(nil), validImg...)
	entry := &ldap.Entry{
		DN: "uid=dedup",
		Attributes: []*ldap.EntryAttribute{
			{Name: cfg.LdapEmailAttr, Values: []string{userMail}},
			{Name: cfg.LdapAvatarAttr, ByteValues: [][]byte{dupBuf}},
		},
	}

	next := make(map[string]avatar)
	indexLDAPEntryWithPrev(entry, prev, next, now)
	if &next[hashes[0]].Image[0] != &validImg[0] {
		t.Errorf("Expected unchanged LDAP avatar to reuse previous byte slice")
	}

	freshNext := make(map[string]avatar)
	indexLDAPEntry(entry, freshNext, now)
	if &freshNext[hashes[0]].Image[0] == &dupBuf[0] {
		t.Errorf("Expected newly indexed LDAP avatar to be cloned from entry buffer")
	}

	extKey := cacheKey{hash: addedHash, size: rawAvatarKeySize}
	renderKey := cacheKey{hash: addedHash, size: defaultAvatarSize}
	exp := now.Add(time.Minute)
	renderCache.set(renderKey, cacheItem{data: validImg, updatedAt: now, expiresAt: exp})
	extCache.set(extKey, cacheItem{data: validImg, updatedAt: now, expiresAt: exp})
	extNegCache.set(extKey, cacheItem{isDefault: true, updatedAt: now, expiresAt: exp})

	freshNext[addedHash] = avatar{Image: validImg, LastUpdate: now}
	invalidateLDAPRenderCache(prev, freshNext)

	_, hasRender := renderCache.get(renderKey, now)
	_, hasExt := extCache.get(extKey, now)
	_, hasNeg := extNegCache.get(extKey, now)
	if hasRender || hasExt || hasNeg {
		t.Errorf("Expected all caches for newly added LDAP hash to be invalidated")
	}
}

func TestRefreshSkipAndCorruptExtCacheEviction(t *testing.T) {
	const (
		corruptExtHash = "f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6"
		tinyDim        = 16
		longBase       = 15 * time.Minute
	)

	now := time.Now()
	snapA := &ldapSnapshot{entries: map[string]avatar{}, updatedAt: now}
	snapB := &ldapSnapshot{entries: map[string]avatar{}, updatedAt: now}

	if !shouldSkipLDAPRefresh(snapB, snapA, true, 0) {
		t.Errorf("Expected refresh to be skipped when snapshot was already replaced")
	}

	if !shouldSkipLDAPRefresh(snapA, nil, true, time.Minute) {
		t.Errorf("Expected periodic refresh to be skipped when snapshot is younger than minAge")
	}

	if got := nextRefreshDelay(longBase, true); got != ldapRetryBackoffSec*time.Second {
		t.Errorf("Expected retry delay %v on failure, got %v", ldapRetryBackoffSec*time.Second, got)
	}

	if got := nextRefreshDelay(longBase, false); got != longBase {
		t.Errorf("Expected normal delay %v on success, got %v", longBase, got)
	}

	ldapCache.Store(snapA)
	if !safeRefreshLDAPContext(context.Background()) {
		t.Errorf("Expected safeRefreshLDAPContext to succeed on fresh snapshot")
	}

	setBaseLDAPTestEnv(t)
	t.Setenv("GRAVATAR_ENABLED", "true")
	_ = env.Parse(&cfg)

	resetCaches()
	ldapCache.Store(&ldapSnapshot{entries: map[string]avatar{}, updatedAt: now})
	extKey := cacheKey{hash: corruptExtHash, size: rawAvatarKeySize}
	extCache.set(extKey, cacheItem{
		data:      makePNGHeaderBomb(tinyDim, tinyDim),
		updatedAt: now,
		expiresAt: now.Add(time.Minute),
	})

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/avatar/"+corruptExtHash, nil)
	avatarHandler(w, r)
	if w.Code != http.StatusOK {
		t.Errorf("Expected fallback 200 OK when extCache entry fails full decode, got %d", w.Code)
	}

	if _, ok := extCache.get(extKey, now); ok {
		t.Errorf("Expected corrupt extCache entry to be evicted after decode failure")
	}
}

func TestLDAPRefreshContextCancellation(t *testing.T) {
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen failed: %v", err)
	}

	accepted := make(chan struct{})
	doneConn := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		if conn, acceptErr := ln.Accept(); acceptErr == nil {
			close(accepted)
			<-doneConn
			_ = conn.Close()
		}
	})
	defer func() {
		close(doneConn)
		_ = ln.Close()
		wg.Wait()
	}()

	_, port, splitErr := net.SplitHostPort(ln.Addr().String())
	if splitErr != nil {
		t.Fatalf("SplitHostPort failed: %v", splitErr)
	}

	setBaseLDAPTestEnv(t)
	t.Setenv("LDAP_SERVER_FQDN", "127.0.0.1")
	t.Setenv("LDAP_PORT", port)
	t.Setenv("LDAP_SSL", "false")
	t.Setenv("LDAP_TLS", "false")
	_ = env.Parse(&cfg)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- fillHashContext(ctx)
	}()

	<-accepted
	cancel()

	if fillErr := <-errCh; fillErr == nil {
		t.Errorf("Expected canceled fillHashContext to return an error")
	}
}

func TestApplyRuntimeConfigValidation(t *testing.T) {
	prevCfg := cfg
	prevMaxTime := maxTime
	prevGravatarSem := gravatarSem
	prevRenderSem := renderSem
	t.Cleanup(func() {
		cfg = prevCfg
		maxTime = prevMaxTime
		gravatarSem = prevGravatarSem
		renderSem = prevRenderSem
		extCache.reconfigure(defaultCacheMaxEntries, defaultCacheMaxBytes, defaultMaxItemBytes)
		extNegCache.reconfigure(defaultCacheMaxEntries, defaultNegCacheMaxMem, defaultMaxItemBytes)
		renderCache.reconfigure(defaultCacheMaxEntries, defaultCacheMaxBytes, defaultMaxItemBytes)
	})

	baseCfg := config{
		CacheTTL:              10 * time.Minute,
		CacheMaxEntries:       256,
		CacheMaxBytes:         2 * mebibyte,
		MaxConcurrentRenders:  4,
		MaxConcurrentGravatar: 4,
	}

	cfg = baseCfg
	if err := applyRuntimeConfig(); err != nil {
		t.Fatalf("Expected valid runtime config to succeed, got %v", err)
	}

	if maxTime != baseCfg.CacheTTL || cap(renderSem) != baseCfg.MaxConcurrentRenders ||
		cap(gravatarSem) != baseCfg.MaxConcurrentGravatar {
		t.Errorf("Expected runtime config to update maxTime and semaphores")
	}

	invalidCases := []struct {
		name   string
		mutate func(*config)
	}{
		{name: "zero ttl", mutate: func(c *config) { c.CacheTTL = 0 }},
		{name: "zero max entries", mutate: func(c *config) { c.CacheMaxEntries = 0 }},
		{name: "zero max bytes", mutate: func(c *config) { c.CacheMaxBytes = 0 }},
		{name: "zero renders", mutate: func(c *config) { c.MaxConcurrentRenders = 0 }},
		{name: "zero gravatar", mutate: func(c *config) { c.MaxConcurrentGravatar = 0 }},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg = baseCfg
			tc.mutate(&cfg)
			if err := applyRuntimeConfig(); err == nil {
				t.Errorf("Expected validation error for %s", tc.name)
			}
		})
	}

	setBaseLDAPTestEnv(t)
	t.Setenv("CACHE_TTL", "0s")
	if err := runMain(); err == nil {
		t.Errorf("Expected runMain to fail on non-positive CACHE_TTL")
	}
}

func TestReadyzHandlerUnready(t *testing.T) {
	prevSnap := ldapCache.Load()
	prevMaxTime := maxTime
	t.Cleanup(func() {
		ldapCache.Store(prevSnap)
		maxTime = prevMaxTime
	})

	readyzHandler(nil, nil)

	maxTime = defaultCacheTTL
	ldapCache.Store(nil)

	wPost := httptest.NewRecorder()
	rPost := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/readyz", nil)
	readyzHandler(wPost, rPost)
	if wPost.Code != http.StatusMethodNotAllowed {
		t.Errorf("Expected 405 for POST /readyz, got %d", wPost.Code)
	}

	wUnready := httptest.NewRecorder()
	rGet := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/readyz", nil)
	readyzHandler(wUnready, rGet)
	if wUnready.Code != http.StatusServiceUnavailable || wUnready.Body.String() != notReadyBody {
		t.Errorf("Expected 503 %q when snapshot is nil, got %d %q",
			notReadyBody, wUnready.Code, wUnready.Body.String())
	}

	wUnreadyHead := httptest.NewRecorder()
	rHead := httptest.NewRequestWithContext(context.Background(), http.MethodHead, "/readyz", nil)
	readyzHandler(wUnreadyHead, rHead)
	if wUnreadyHead.Code != http.StatusServiceUnavailable || wUnreadyHead.Body.Len() != 0 {
		t.Errorf("Expected 503 with empty body for HEAD /readyz, got %d", wUnreadyHead.Code)
	}

	fwUnready := &failResponseWriter{header: make(http.Header)}
	readyzHandler(fwUnready, rGet)

	ldapCache.Store(&ldapSnapshot{
		entries:   map[string]avatar{},
		updatedAt: time.Now().Add(-2 * defaultCacheTTL),
	})
	wStale := httptest.NewRecorder()
	readyzHandler(wStale, rGet)
	if wStale.Code != http.StatusServiceUnavailable {
		t.Errorf("Expected 503 when snapshot is stale, got %d", wStale.Code)
	}
}

func TestReadyzHandlerReady(t *testing.T) {
	prevSnap := ldapCache.Load()
	prevMaxTime := maxTime
	t.Cleanup(func() {
		ldapCache.Store(prevSnap)
		maxTime = prevMaxTime
	})

	maxTime = defaultCacheTTL
	ldapCache.Store(&ldapSnapshot{
		entries:   map[string]avatar{},
		updatedAt: time.Now(),
	})

	rGet := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/readyz", nil)
	wReady := httptest.NewRecorder()
	readyzHandler(wReady, rGet)
	if wReady.Code != http.StatusOK || wReady.Body.String() != healthzBody {
		t.Errorf("Expected 200 %q when snapshot is fresh, got %d %q",
			healthzBody, wReady.Code, wReady.Body.String())
	}

	rHead := httptest.NewRequestWithContext(context.Background(), http.MethodHead, "/readyz", nil)
	wReadyHead := httptest.NewRecorder()
	readyzHandler(wReadyHead, rHead)
	if wReadyHead.Code != http.StatusOK || wReadyHead.Body.Len() != 0 {
		t.Errorf("Expected 200 with empty body for HEAD /readyz, got %d", wReadyHead.Code)
	}

	fwReady := &failResponseWriter{header: make(http.Header)}
	readyzHandler(fwReady, rGet)
}

func TestMetricsHandler(t *testing.T) {
	prevEnabled := cfg.MetricsEndpointEnabled
	prevSnap := ldapCache.Load()
	t.Cleanup(func() {
		cfg.MetricsEndpointEnabled = prevEnabled
		ldapCache.Store(prevSnap)
	})

	metricsHandler(nil, nil)

	cfg.MetricsEndpointEnabled = false
	wDisabled := httptest.NewRecorder()
	rGet := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/metrics", nil)
	metricsHandler(wDisabled, rGet)
	if wDisabled.Code != http.StatusNotFound {
		t.Errorf("Expected 404 when metrics endpoint disabled, got %d", wDisabled.Code)
	}

	cfg.MetricsEndpointEnabled = true
	wPost := httptest.NewRecorder()
	rPost := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/metrics", nil)
	metricsHandler(wPost, rPost)
	if wPost.Code != http.StatusMethodNotAllowed {
		t.Errorf("Expected 405 for POST /metrics, got %d", wPost.Code)
	}

	ldapCache.Store(&ldapSnapshot{
		entries:   map[string]avatar{"a": {Image: []byte("img")}},
		updatedAt: time.Now(),
	})

	wOK := httptest.NewRecorder()
	metricsHandler(wOK, rGet)
	if wOK.Code != http.StatusOK {
		t.Fatalf("Expected 200 for GET /metrics, got %d", wOK.Code)
	}

	body := wOK.Body.String()
	for _, want := range []string{
		"avatarad_render_cache_hits_total",
		"avatarad_ldap_entries 1",
		"avatarad_ldap_last_update_timestamp_seconds",
		"avatarad_render_cache_entries",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Expected metrics output to contain %q", want)
		}
	}

	wHead := httptest.NewRecorder()
	rHead := httptest.NewRequestWithContext(context.Background(), http.MethodHead, "/metrics", nil)
	metricsHandler(wHead, rHead)
	if wHead.Code != http.StatusOK || wHead.Body.Len() != 0 {
		t.Errorf("Expected 200 with empty body for HEAD /metrics, got %d", wHead.Code)
	}

	fw := &failResponseWriter{header: make(http.Header)}
	metricsHandler(fw, rGet)
}

func TestShardedCacheStatsAndReconfigure(t *testing.T) {
	c := newShardedCache(32, numCacheShards*kibibyte, 512)
	c.set(cacheKey{hash: "h1", size: 80}, cacheItem{data: make([]byte, 200), expiresAt: time.Now().Add(time.Minute)})
	c.set(cacheKey{hash: "h2", size: 80}, cacheItem{data: make([]byte, 200), expiresAt: time.Now().Add(time.Minute)})
	entries, totalBytes := c.stats()
	if entries != 2 || totalBytes < 400 {
		t.Errorf("Expected 2 entries and >=400 bytes, got %d entries and %d bytes", entries, totalBytes)
	}

	c.reconfigure(16, 16, 512)
	entriesAfter, _ := c.stats()
	if entriesAfter != 0 {
		t.Errorf("Expected reconfigure with tiny byte limit to evict entries, got %d", entriesAfter)
	}
}

func setupDefaultParamTest(t *testing.T, existingHash, corruptHash string) {
	t.Helper()

	const pngDim = 1

	prevSnap := ldapCache.Load()
	prevMaxTime := maxTime
	prevGravatar := cfg.GravatarEnabled
	t.Cleanup(func() {
		resetCaches()
		ldapCache.Store(prevSnap)
		maxTime = prevMaxTime
		cfg.GravatarEnabled = prevGravatar
	})

	pngAvatar, err := encodeAvatar(image.NewRGBA(image.Rect(0, 0, pngDim, pngDim)), strPng)
	if err != nil {
		t.Fatalf("encodeAvatar failed: %v", err)
	}

	resetCaches()
	maxTime = defaultCacheTTL
	cfg.GravatarEnabled = false
	now := time.Now()
	entries := map[string]avatar{
		existingHash: {Image: pngAvatar, LastUpdate: now},
	}
	if corruptHash != "" {
		entries[corruptHash] = avatar{Image: []byte("corrupt-image-bytes"), LastUpdate: now}
	}

	ldapCache.Store(&ldapSnapshot{entries: entries, updatedAt: now})
}

func TestAvatarHandlerDefault404(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "11111111111111111111111111111111"
		missingHash  = "22222222222222222222222222222222"
		corruptHash  = "33333333333333333333333333333333"
	)

	setupDefaultParamTest(t, existingHash, corruptHash)

	tests := []struct {
		method   string
		target   string
		wantCode int
		wantCT   string
	}{
		{http.MethodGet, avatarPrefix + missingHash + "?d=404", http.StatusNotFound, ""},
		{http.MethodGet, avatarPrefix + missingHash + "?default=404", http.StatusNotFound, ""},
		{http.MethodHead, avatarPrefix + missingHash + "?d=404", http.StatusNotFound, ""},
		{http.MethodGet, avatarPrefix + "invalid?d=404", http.StatusNotFound, ""},
		{http.MethodGet, avatarPrefix + "?d=404", http.StatusNotFound, ""},
		{http.MethodGet, avatarPrefix + existingHash + "?d=404", http.StatusOK, mimePng},
		{http.MethodGet, avatarPrefix + corruptHash + "?d=404", http.StatusNotFound, ""},
	}

	for _, tc := range tests {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(context.Background(), tc.method, tc.target, nil)
		avatarHandler(w, r)

		if w.Code != tc.wantCode {
			t.Errorf("%s %s: status = %d, want %d", tc.method, tc.target, w.Code, tc.wantCode)
		}

		gotCT := w.Header().Get(contentType)
		if tc.wantCT != "" && gotCT != tc.wantCT {
			t.Errorf("%s %s: Content-Type = %q, want %q", tc.method, tc.target, gotCT, tc.wantCT)
		}

		if tc.wantCode == http.StatusNotFound && w.Header().Get(cacheControlHeader) != "" {
			t.Errorf("%s %s: unexpected Cache-Control = %q",
				tc.method, tc.target, w.Header().Get(cacheControlHeader))
		}
	}
}

func TestAvatarHandlerForceDefault(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "11111111111111111111111111111111"
	)

	setupDefaultParamTest(t, existingHash, "")
	now := time.Now()
	ldapCache.Store(&ldapSnapshot{
		entries:   map[string]avatar{existingHash: {Image: makeSmallTestJPEG(t), LastUpdate: now}},
		updatedAt: now,
	})

	tests := []struct {
		method   string
		target   string
		wantCode int
		wantCT   string
	}{
		{http.MethodGet, avatarPrefix + existingHash + "?f=y", http.StatusOK, mimePng},
		{http.MethodGet, avatarPrefix + existingHash + "?forcedefault=y", http.StatusOK, mimePng},
		{http.MethodGet, avatarPrefix + existingHash + "?d=404&f=y", http.StatusNotFound, ""},
		{http.MethodHead, avatarPrefix + existingHash + "?default=404&forcedefault=Y", http.StatusNotFound, ""},
		{http.MethodGet, avatarPrefix + existingHash + "?f=y&forcedefault=n", http.StatusOK, mimeJpeg},
	}

	for _, tc := range tests {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(context.Background(), tc.method, tc.target, nil)
		avatarHandler(w, r)

		if w.Code != tc.wantCode {
			t.Errorf("%s %s: status = %d, want %d", tc.method, tc.target, w.Code, tc.wantCode)
		}

		gotCT := w.Header().Get(contentType)
		if tc.wantCT != "" && gotCT != tc.wantCT {
			t.Errorf("%s %s: Content-Type = %q, want %q", tc.method, tc.target, gotCT, tc.wantCT)
		}

		if tc.wantCode == http.StatusNotFound && w.Header().Get(cacheControlHeader) != "" {
			t.Errorf("%s %s: unexpected Cache-Control = %q",
				tc.method, tc.target, w.Header().Get(cacheControlHeader))
		}
	}
}

func TestShardedCacheExtendedKeysAndInvalidation(t *testing.T) {
	const (
		maxEntries   = 64
		maxBytes     = 4096
		maxItem      = 128
		hashA        = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
		hashB        = "b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1"
		defIdenticon = "identicon"
		defInit      = "initials"
		ratingR      = "r"
		initAB       = "AB"
		initCD       = "CD"
		userName     = "Alice"
	)

	cache := newShardedCache(maxEntries, maxBytes, maxItem)
	now := time.Now()
	exp := now.Add(time.Minute)

	cases := []struct {
		key  cacheKey
		body string
	}{
		{cacheKey{hash: hashA, size: defaultAvatarSize}, "v-base"},
		{cacheKey{hash: hashA, size: defaultAvatarSize, defaultParam: defIdenticon}, "v-identicon"},
		{cacheKey{hash: hashA, size: defaultAvatarSize, defaultParam: defInit, initials: initAB, name: userName}, "v-ab"},
		{cacheKey{hash: hashA, size: defaultAvatarSize, defaultParam: defInit, initials: initCD, name: userName}, "v-cd"},
		{cacheKey{hash: hashA, size: defaultAvatarSize, rating: ratingR}, "v-rating"},
		{cacheKey{hash: hashA, size: defaultAvatarSize, format: strPng}, "v-png"},
		{cacheKey{hash: hashA, size: defaultAvatarSize, format: strJpeg}, "v-jpg"},
	}
	otherKey := cacheKey{hash: hashB, size: defaultAvatarSize, defaultParam: defIdenticon}

	for _, tc := range cases {
		cache.set(tc.key, cacheItem{data: []byte(tc.body), updatedAt: now, expiresAt: exp})
	}

	cache.set(otherKey, cacheItem{data: []byte("v-other"), updatedAt: now, expiresAt: exp})

	for _, tc := range cases {
		got, ok := cache.get(tc.key, now)
		if !ok || string(got.data) != tc.body {
			t.Errorf("cache.get(%+v) = (%q, %v), want (%q, true)", tc.key, string(got.data), ok, tc.body)
		}
	}

	cache.deleteByHash(hashA)

	for _, tc := range cases {
		if _, ok := cache.get(tc.key, now); ok {
			t.Errorf("Expected deleteByHash to remove extended key %+v", tc.key)
		}
	}

	entries, _ := cache.stats()
	if _, ok := cache.get(otherKey, now); !ok || entries != 1 {
		t.Errorf("Expected only unrelated hash entry to remain, got ok=%v entries=%d", ok, entries)
	}
}

func TestShardedCacheOversizedExtendedKey(t *testing.T) {
	const (
		maxEntries = 16
		maxBytes   = 256
		maxItem    = 32
		hashA      = "a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2"
	)

	cache := newShardedCache(maxEntries, maxBytes, maxItem)
	now := time.Now()
	exp := now.Add(time.Minute)

	oversizedKey := cacheKey{hash: hashA, size: defaultAvatarSize, name: strings.Repeat("n", maxItem)}
	cache.set(oversizedKey, cacheItem{data: []byte("x"), updatedAt: now, expiresAt: exp})
	if _, ok := cache.get(oversizedKey, now); ok {
		t.Errorf("Expected item with oversized extended key field to be skipped")
	}
}

func TestCacheKeySingleflightUniqueness(t *testing.T) {
	const (
		hashA = "a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3a3"
		hashB = "b3b3b3b3b3b3b3b3b3b3b3b3b3b3b3b3"
	)

	keys := []cacheKey{
		{hash: hashA, size: defaultAvatarSize},
		{hash: hashB, size: defaultAvatarSize},
		{hash: hashA, size: rawAvatarKeySize},
		{hash: hashA, size: defaultAvatarSize, defaultParam: "blank"},
		{hash: hashA, size: defaultAvatarSize, defaultParam: "mp"},
		{hash: hashA, size: defaultAvatarSize, rating: "g"},
		{hash: hashA, size: defaultAvatarSize, initials: "AA"},
		{hash: hashA, size: defaultAvatarSize, name: "Bob"},
		{hash: hashA, size: defaultAvatarSize, format: strPng},
		{hash: hashA, size: defaultAvatarSize, format: strJpeg},
		{hash: hashA, size: defaultAvatarSize, initials: "x|y", name: "z"},
		{hash: hashA, size: defaultAvatarSize, initials: "x", name: "y|z"},
		{hash: hashA, size: defaultAvatarSize, initials: "p:q", name: "r"},
		{hash: hashA, size: defaultAvatarSize, initials: "p", name: "q:r"},
		{hash: hashA, size: defaultAvatarSize, initials: "u\x00v", name: "w"},
		{hash: hashA, size: defaultAvatarSize, initials: "u", name: "v\x00w"},
	}

	seen := make(map[string]cacheKey, len(keys))
	for _, k := range keys {
		sf := k.singleflightKey()
		if sf != k.singleflightKey() {
			t.Fatalf("singleflightKey is not deterministic for %+v", k)
		}

		if prev, dup := seen[sf]; dup {
			t.Errorf("singleflightKey collision %q between %+v and %+v", sf, prev, k)
		}

		seen[sf] = k
	}
}

func TestRenderAndCacheExtendedKeys(t *testing.T) {
	const (
		targetHash = "c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1"
		defGen     = "monsterid"
	)

	prevMaxTime := maxTime
	t.Cleanup(func() {
		resetCaches()
		maxTime = prevMaxTime
	})

	resetCaches()
	maxTime = defaultCacheTTL

	pngBytes := makeSmallTestPNG(t)
	baseKey := cacheKey{hash: targetHash, size: defaultAvatarSize}
	genKey := cacheKey{hash: targetHash, size: defaultAvatarSize, defaultParam: defGen}

	gotBase, err := renderAndCache(context.Background(), baseKey, avatar{Image: pngBytes})
	if err != nil || gotBase.contentType != mimePng {
		t.Fatalf("renderAndCache baseKey = (%q, %v), want (%q, nil)", gotBase.contentType, err, mimePng)
	}

	gotGen, err := renderAndCache(context.Background(), genKey, avatar{Image: makeSmallTestJPEG(t)})
	if err != nil || gotGen.contentType != mimeJpeg {
		t.Fatalf("renderAndCache genKey = (%q, %v), want (%q, nil)", gotGen.contentType, err, mimeJpeg)
	}

	now := time.Now()
	if cachedBase, ok := renderCache.get(baseKey, now); !ok || cachedBase.contentType != mimePng {
		t.Errorf("Expected baseKey to stay cached as PNG, got ok=%v ct=%q", ok, cachedBase.contentType)
	}

	if cachedGen, ok := renderCache.get(genKey, now); !ok || cachedGen.contentType != mimeJpeg {
		t.Errorf("Expected genKey to stay cached as JPEG, got ok=%v ct=%q", ok, cachedGen.contentType)
	}
}

func TestInvalidateLDAPCacheExtendedKeys(t *testing.T) {
	const (
		targetHash = "c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2"
		keepHash   = "d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2d2"
		defGen     = "wavatar"
		defInit    = "initials"
		initXY     = "XY"
	)

	prevSnap := ldapCache.Load()
	prevMaxTime := maxTime
	t.Cleanup(func() {
		resetCaches()
		ldapCache.Store(prevSnap)
		maxTime = prevMaxTime
	})

	resetCaches()
	maxTime = defaultCacheTTL

	pngBytes := makeSmallTestPNG(t)
	now := time.Now()
	exp := now.Add(time.Minute)
	item := cacheItem{data: pngBytes, updatedAt: now, expiresAt: exp}

	baseKey := cacheKey{hash: targetHash, size: defaultAvatarSize}
	genKey := cacheKey{hash: targetHash, size: defaultAvatarSize, defaultParam: defGen}
	extGenKey := cacheKey{hash: targetHash, size: rawAvatarKeySize, defaultParam: defInit, initials: initXY}
	keepKey := cacheKey{hash: keepHash, size: defaultAvatarSize, defaultParam: defGen}

	renderCache.set(baseKey, item)
	renderCache.set(genKey, item)
	extCache.set(extGenKey, item)
	extNegCache.set(extGenKey, cacheItem{isDefault: true, updatedAt: now, expiresAt: exp})
	renderCache.set(keepKey, item)

	prev := &ldapSnapshot{entries: map[string]avatar{}, updatedAt: now}
	next := map[string]avatar{targetHash: {Image: pngBytes, LastUpdate: now}}
	invalidateLDAPRenderCache(prev, next)

	for _, k := range []cacheKey{baseKey, genKey} {
		if _, ok := renderCache.get(k, now); ok {
			t.Errorf("Expected renderCache entry %+v to be invalidated", k)
		}
	}

	_, hasExt := extCache.get(extGenKey, now)
	_, hasNeg := extNegCache.get(extGenKey, now)
	if hasExt || hasNeg {
		t.Errorf("Expected extended extCache/extNegCache entries to be invalidated, got ext=%v neg=%v", hasExt, hasNeg)
	}

	if _, ok := renderCache.get(keepKey, now); !ok {
		t.Errorf("Expected unrelated hash entry to remain in renderCache")
	}
}

func setupGravatarMockTest(t *testing.T, gravatarURL string, rps int) {
	t.Helper()

	prevCfg := cfg
	prevMaxTime := maxTime
	prevSnap := ldapCache.Load()
	t.Cleanup(func() {
		cfg = prevCfg
		maxTime = prevMaxTime
		resetCaches()
		ldapCache.Store(prevSnap)
	})

	cfg.GravatarEnabled = true
	cfg.GravatarURL = gravatarURL
	cfg.GravatarRPS = rps
	maxTime = defaultCacheTTL

	resetCaches()
	ldapCache.Store(&ldapSnapshot{entries: map[string]avatar{}, updatedAt: time.Now()})
}

func doAvatarRequest(method, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(context.Background(), method, target, nil)
	avatarHandler(w, r)

	return w
}

func assertAvatarStatusAndCC(t *testing.T, method, target string, wantCode int, wantCC string) {
	t.Helper()

	w := doAvatarRequest(method, target)
	if w.Code != wantCode || w.Header().Get(cacheControlHeader) != wantCC {
		t.Errorf("%s %s: got code=%d Cache-Control=%q, want %d %q",
			method, target, w.Code, w.Header().Get(cacheControlHeader), wantCode, wantCC)
	}
}

func TestAvatarHandlerDefault404TransientGravatarError(t *testing.T) {
	const (
		avatarPath    = "/avatar/"
		query404      = "?d=404"
		transientHash = "e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4"
	)

	pngBytes := makeSmallTestPNG(t)
	var failUpstream atomic.Bool
	failUpstream.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if failUpstream.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}

		w.Header().Set(contentType, mimePng)
		_, _ = w.Write(pngBytes)
	}))
	defer srv.Close()

	setupGravatarMockTest(t, srv.URL, defaultGravatarRPS)

	assertAvatarStatusAndCC(t, http.MethodGet, avatarPath+transientHash+query404,
		http.StatusNotFound, noStoreCacheControl)
	assertAvatarStatusAndCC(t, http.MethodHead, avatarPath+transientHash+"?default=404",
		http.StatusNotFound, noStoreCacheControl)
	assertAvatarStatusAndCC(t, http.MethodGet, avatarPath+transientHash,
		http.StatusOK, avatarCacheControl)

	failUpstream.Store(false)
	wOK := doAvatarRequest(http.MethodGet, avatarPath+transientHash+query404)
	if wOK.Code != http.StatusOK || wOK.Header().Get(contentType) != mimePng {
		t.Errorf("after recovery: got code=%d ct=%q, want 200 %q",
			wOK.Code, wOK.Header().Get(contentType), mimePng)
	}
}

func TestAvatarHandlerDefault404DefinitiveGravatarMiss(t *testing.T) {
	const (
		avatarPath       = "/avatar/"
		query404         = "?d=404"
		missingHash      = "e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5"
		definitiveChecks = 2
	)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	setupGravatarMockTest(t, srv.URL, defaultGravatarRPS)

	for range definitiveChecks {
		assertAvatarStatusAndCC(t, http.MethodGet, avatarPath+missingHash+query404, http.StatusNotFound, "")
	}

	if got := hits.Load(); got != 1 {
		t.Errorf("Expected definitive 404 to be served from extNegCache after 1 hit, got %d hits", got)
	}
}

func TestAvatarHandlerDefault404GravatarRateLimited(t *testing.T) {
	const (
		avatarPath = "/avatar/"
		query404   = "?d=404"
		hashA      = "e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6"
		hashB      = "e7e7e7e7e7e7e7e7e7e7e7e7e7e7e7e7"
	)

	pngBytes := makeSmallTestPNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(contentType, mimePng)
		_, _ = w.Write(pngBytes)
	}))
	defer srv.Close()

	setupGravatarMockTest(t, srv.URL, 1)

	w1 := doAvatarRequest(http.MethodGet, avatarPath+hashA+query404)
	if w1.Code != http.StatusOK || w1.Header().Get(contentType) != mimePng {
		t.Fatalf("first request: got code=%d ct=%q, want 200 %q",
			w1.Code, w1.Header().Get(contentType), mimePng)
	}

	assertAvatarStatusAndCC(t, http.MethodGet, avatarPath+hashB+query404,
		http.StatusNotFound, noStoreCacheControl)

	negKey := cacheKey{hash: hashB, size: rawAvatarKeySize}
	if _, ok := extNegCache.get(negKey, time.Now()); ok {
		t.Errorf("Expected rate-limited hash not to be stored in extNegCache")
	}
}

func assertTransparentPNG(t *testing.T, body []byte, wantDim int) {
	t.Helper()

	img, format, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("image.Decode failed: %v", err)
	}

	bounds := img.Bounds()
	if format != strPng || bounds.Dx() != wantDim || bounds.Dy() != wantDim {
		t.Fatalf("got %q %dx%d, want %q %dx%d", format, bounds.Dx(), bounds.Dy(), strPng, wantDim, wantDim)
	}

	for y := range wantDim {
		for x := range wantDim {
			r, g, b, a := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			if r|g|b|a != 0 {
				t.Fatalf("pixel (%d,%d) = (%d,%d,%d,%d), want fully transparent", x, y, r, g, b, a)
			}
		}
	}
}

func TestAvatarHandlerDefaultBlank(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "61616161616161616161616161616161"
		missingHash  = "62626262626262626262626262626262"
		corruptHash  = "63636363636363636363636363636363"
		qBlank48     = "?d=blank&s=48"
		size32       = 32
		size48       = 48
		size64       = 64
	)

	setupDefaultParamTest(t, existingHash, corruptHash)
	now := time.Now()
	ldapCache.Store(&ldapSnapshot{
		entries: map[string]avatar{
			existingHash: {Image: makeSmallTestPNG(t), LastUpdate: now},
			corruptHash:  {Image: []byte("corrupt-image-bytes"), LastUpdate: now},
		},
		updatedAt: now,
	})

	tests := []struct {
		target  string
		wantDim int
	}{
		{avatarPrefix + missingHash + "?d=blank", defaultAvatarSize},
		{avatarPrefix + missingHash + "?default=blank&s=64", size64},
		{avatarPrefix + missingHash + "?d=BLANK&size=32", size32},
		{avatarPrefix + missingHash + "?d=blank&s=0", defaultAvatarSize},
		{avatarPrefix + "invalid" + qBlank48, size48},
		{avatarPrefix + qBlank48, size48},
		{avatarPrefix + corruptHash + qBlank48, size48},
		{avatarPrefix + existingHash + "?d=blank&f=y&s=64", size64},
		{avatarPrefix + existingHash + "?default=blank&forcedefault=Y&s=64", size64},
		{avatarPrefix + missingHash + "?d=404&default=blank&s=32", size32},
	}

	for _, tc := range tests {
		w := doAvatarRequest(http.MethodGet, tc.target)
		if w.Code != http.StatusOK || w.Header().Get(contentType) != mimePng {
			t.Fatalf("GET %s: got code=%d ct=%q, want 200 %q",
				tc.target, w.Code, w.Header().Get(contentType), mimePng)
		}

		if cc := w.Header().Get(cacheControlHeader); cc != avatarCacheControl {
			t.Errorf("GET %s: Cache-Control = %q, want %q", tc.target, cc, avatarCacheControl)
		}

		assertTransparentPNG(t, w.Body.Bytes(), tc.wantDim)
	}
}

func TestAvatarHandlerDefaultBlankPrecedenceAndHTTP(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "71717171717171717171717171717171"
		missingHash  = "72727272727272727272727272727272"
		qBlank64     = "?d=blank&s=64"
	)

	setupDefaultParamTest(t, existingHash, "")
	now := time.Now()
	ldapCache.Store(&ldapSnapshot{
		entries:   map[string]avatar{existingHash: {Image: makeSmallTestPNG(t), LastUpdate: now}},
		updatedAt: now,
	})

	wBlank := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+qBlank64)
	wUser := doAvatarRequest(http.MethodGet, avatarPrefix+existingHash+qBlank64)
	if wUser.Code != http.StatusOK || bytes.Equal(wUser.Body.Bytes(), wBlank.Body.Bytes()) {
		t.Errorf("Expected existing user to keep real avatar with d=blank, got code=%d ct=%q",
			wUser.Code, wUser.Header().Get(contentType))
	}

	assertAvatarStatusAndCC(t, http.MethodGet, avatarPrefix+missingHash+"?d=blank&default=404", http.StatusNotFound, "")

	wHead := doAvatarRequest(http.MethodHead, avatarPrefix+missingHash+qBlank64)
	etag := wBlank.Header().Get("ETag")
	if wHead.Code != http.StatusOK || wHead.Header().Get(contentType) != mimePng ||
		wHead.Body.Len() != 0 || wHead.Header().Get("ETag") != etag {
		t.Errorf("HEAD blank: code=%d ct=%q bodyLen=%d etag=%q, want 200 %q 0 %q",
			wHead.Code, wHead.Header().Get(contentType), wHead.Body.Len(), wHead.Header().Get("ETag"), mimePng, etag)
	}

	w304 := httptest.NewRecorder()
	r304 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, avatarPrefix+missingHash+qBlank64, nil)
	r304.Header.Set("If-None-Match", etag)
	avatarHandler(w304, r304)
	if w304.Code != http.StatusNotModified || w304.Body.Len() != 0 {
		t.Errorf("If-None-Match blank: code=%d bodyLen=%d, want 304 0", w304.Code, w304.Body.Len())
	}
}

func TestAvatarHandlerDefaultBlankCaching(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "81818181818181818181818181818181"
		missingA     = "84848484848484848484848484848484"
		missingB     = "85858585858585858585858585858585"
		qBlank64     = "?d=blank&s=64"
		size64       = 64
	)

	setupDefaultParamTest(t, existingHash, "")

	beforeRenders := metrics.rendersTotal.Load()
	w1 := doAvatarRequest(http.MethodGet, avatarPrefix+missingA+qBlank64)
	afterFirst := metrics.rendersTotal.Load()
	if w1.Code != http.StatusOK || afterFirst != beforeRenders+1 {
		t.Fatalf("first blank render: code=%d renders=%d, want 200 and %d",
			w1.Code, afterFirst, beforeRenders+1)
	}

	blankKey := cacheKey{hash: defaultCacheHash, size: size64, defaultParam: defaultParamBlank}
	if _, ok := renderCache.get(blankKey, time.Now()); !ok {
		t.Errorf("Expected blank avatar to be stored in renderCache under %+v", blankKey)
	}

	w2 := doAvatarRequest(http.MethodGet, avatarPrefix+missingB+qBlank64)
	if w2.Code != http.StatusOK || metrics.rendersTotal.Load() != afterFirst ||
		!bytes.Equal(w1.Body.Bytes(), w2.Body.Bytes()) {
		t.Errorf("Expected second blank request to reuse cached entry without re-rendering")
	}

	wDef := doAvatarRequest(http.MethodGet, avatarPrefix+missingA+"?s=64")
	if wDef.Code != http.StatusOK || wDef.Header().Get(contentType) != mimePng ||
		bytes.Equal(wDef.Body.Bytes(), w1.Body.Bytes()) {
		t.Errorf("Expected default.png to stay isolated from blank cache, got code=%d ct=%q",
			wDef.Code, wDef.Header().Get(contentType))
	}
}

func TestAvatarHandlerDefaultBlankGravatar(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		foundHash    = "e8e8e8e8e8e8e8e8e8e8e8e8e8e8e8e8"
		missingHash  = "e9e9e9e9e9e9e9e9e9e9e9e9e9e9e9e9"
		qBlank64     = "?d=blank&s=64"
		size64       = 64
		wantTwoHits  = 2
	)

	pngBytes := makeSmallTestPNG(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/"+foundHash {
			w.Header().Set(contentType, mimePng)
			_, _ = w.Write(pngBytes)

			return
		}

		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	setupGravatarMockTest(t, srv.URL, defaultGravatarRPS)

	wForced := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+"?d=blank&f=y&s=64")
	if wForced.Code != http.StatusOK || hits.Load() != 0 {
		t.Fatalf("forced blank: code=%d hits=%d, want 200 and 0 hits", wForced.Code, hits.Load())
	}

	assertTransparentPNG(t, wForced.Body.Bytes(), size64)

	for range wantTwoHits {
		wMiss := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+qBlank64)
		if wMiss.Code != http.StatusOK {
			t.Fatalf("gravatar miss blank: code=%d, want 200", wMiss.Code)
		}

		assertTransparentPNG(t, wMiss.Body.Bytes(), size64)
	}

	if got := hits.Load(); got != 1 {
		t.Errorf("Expected 1 Gravatar hit for missing hash, got %d", got)
	}

	wFound := doAvatarRequest(http.MethodGet, avatarPrefix+foundHash+qBlank64)
	if wFound.Code != http.StatusOK || hits.Load() != wantTwoHits {
		t.Fatalf("found gravatar with d=blank: code=%d hits=%d, want 200 and %d",
			wFound.Code, hits.Load(), wantTwoHits)
	}

	if bytes.Equal(wFound.Body.Bytes(), wForced.Body.Bytes()) {
		t.Errorf("Expected real Gravatar avatar for found hash, got blank PNG")
	}
}

func TestRenderBlankBytesBusyAndSizeBounds(t *testing.T) {
	const (
		negativeSize = -5
		size64       = 64
		oversize     = maxAvatarSize + size64
	)

	if got := normalizeBlankSize(0); got != defaultAvatarSize {
		t.Errorf("normalizeBlankSize(0) = %d, want %d", got, defaultAvatarSize)
	}

	if got := normalizeBlankSize(negativeSize); got != defaultAvatarSize {
		t.Errorf("normalizeBlankSize(%d) = %d, want %d", negativeSize, got, defaultAvatarSize)
	}

	if got := normalizeBlankSize(size64); got != size64 {
		t.Errorf("normalizeBlankSize(%d) = %d, want %d", size64, got, size64)
	}

	if got := normalizeBlankSize(oversize); got != maxAvatarSize {
		t.Errorf("normalizeBlankSize(%d) = %d, want %d", oversize, got, maxAvatarSize)
	}

	for range maxConcurrentRenders {
		renderSem <- struct{}{}
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, busyErr := renderBlankBytes(canceledCtx, defaultAvatarSize, time.Now())
	for range maxConcurrentRenders {
		<-renderSem
	}

	if !errors.Is(busyErr, errRenderBusy) {
		t.Errorf("Expected errRenderBusy from renderBlankBytes, got %v", busyErr)
	}
}

func assertIdenticonSymmetryAndOpacity(t *testing.T, img image.Image, dim int) int {
	t.Helper()

	const (
		opaqueAlpha  = 0xffff
		rgbaChannels = 4
	)

	bounds := img.Bounds()
	last := dim - 1
	colors := make(map[[rgbaChannels]uint32]struct{})

	for y := range dim {
		for x := range dim {
			r0, g0, b0, a0 := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			r1, g1, b1, a1 := img.At(bounds.Min.X+last-y, bounds.Min.Y+x).RGBA()
			c0 := [rgbaChannels]uint32{r0, g0, b0, a0}
			c1 := [rgbaChannels]uint32{r1, g1, b1, a1}
			if a0 != opaqueAlpha || c0 != c1 {
				t.Fatalf("pixel (%d,%d) = %v, rot90 = %v; want opaque 4-fold symmetry", x, y, c0, c1)
			}

			colors[c0] = struct{}{}
		}
	}

	return len(colors)
}

func assertIdenticonPNG(t *testing.T, body []byte, wantDim int) {
	t.Helper()

	const minIdenticonColors = 2

	img, format, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("image.Decode failed: %v", err)
	}

	bounds := img.Bounds()
	if format != strPng || bounds.Dx() != wantDim || bounds.Dy() != wantDim {
		t.Fatalf("got %q %dx%d, want %q %dx%d", format, bounds.Dx(), bounds.Dy(), strPng, wantDim, wantDim)
	}

	numColors := assertIdenticonSymmetryAndOpacity(t, img, wantDim)
	if wantDim >= identiconGridCells && numColors < minIdenticonColors {
		t.Fatalf("identicon %dx%d has %d unique colors, want >= %d",
			wantDim, wantDim, numColors, minIdenticonColors)
	}
}

func TestIdenticonGeneratorShapes(t *testing.T) {
	const (
		cellSpan = 32
		halfCell = 16
		negVal   = -7
		posVal   = 7
	)

	if absInt(negVal) != posVal || absInt(posVal) != posVal {
		t.Fatalf("absInt unexpected result: got %d and %d", absInt(negVal), absInt(posVal))
	}

	for idx, shapeFn := range identiconShapes {
		filled := 0
		total := 0
		for v := 1; v < cellSpan; v += identiconSubStep {
			for u := 1; u < cellSpan; u += identiconSubStep {
				total++
				if shapeFn(u, v, cellSpan, halfCell) {
					filled++
				}
			}
		}

		if filled == 0 || filled == total {
			t.Errorf("shape %d is degenerate: filled %d/%d", idx, filled, total)
		}
	}
}

func TestIdenticonGeneratorColorsAndSizes(t *testing.T) {
	const (
		sizeSmall = 1
		sizeOdd   = 63
		sizeEven  = 80
	)

	hues := []float64{0.0, 0.15, 0.35, 0.55, 0.75, 0.92}
	lights := []float64{0.35, 0.65}
	for _, h := range hues {
		for _, l := range lights {
			c := hslToRGBA(h, identiconSatMin, l)
			if c.A != identiconAlphaOpaque {
				t.Errorf("hslToRGBA(%v, %v) alpha = %d, want %d", h, l, c.A, identiconAlphaOpaque)
			}
		}
	}

	for _, sz := range []int{sizeSmall, sizeOdd, sizeEven} {
		raw, err := generateIdenticonPNG("00000000000000000000000000000000", sz)
		if err != nil {
			t.Fatalf("generateIdenticonPNG(size=%d) failed: %v", sz, err)
		}

		assertIdenticonPNG(t, raw, sz)
	}
}

func TestAvatarHandlerDefaultIdenticon(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "91919191919191919191919191919191"
		missingHash  = "92929292929292929292929292929292"
		corruptHash  = "93939393939393939393939393939393"
		qIdent48     = "?d=identicon&s=48"
		size32       = 32
		size48       = 48
		size63       = 63
		size64       = 64
	)

	setupDefaultParamTest(t, existingHash, corruptHash)

	tests := []struct {
		target  string
		wantDim int
	}{
		{avatarPrefix + missingHash + "?d=identicon", defaultAvatarSize},
		{avatarPrefix + missingHash + "?default=identicon&s=64", size64},
		{avatarPrefix + missingHash + "?d=IDENTICON&size=63", size63},
		{avatarPrefix + missingHash + "?d=identicon&s=0", defaultAvatarSize},
		{avatarPrefix + "invalid" + qIdent48, size48},
		{avatarPrefix + qIdent48, size48},
		{avatarPrefix + corruptHash + qIdent48, size48},
		{avatarPrefix + existingHash + "?d=identicon&f=y&s=64", size64},
		{avatarPrefix + existingHash + "?default=identicon&forcedefault=Y&s=64", size64},
		{avatarPrefix + missingHash + "?d=404&default=identicon&s=32", size32},
	}

	for _, tc := range tests {
		w := doAvatarRequest(http.MethodGet, tc.target)
		if w.Code != http.StatusOK || w.Header().Get(contentType) != mimePng {
			t.Fatalf("GET %s: got code=%d ct=%q, want 200 %q",
				tc.target, w.Code, w.Header().Get(contentType), mimePng)
		}

		if cc := w.Header().Get(cacheControlHeader); cc != avatarCacheControl {
			t.Errorf("GET %s: Cache-Control = %q, want %q", tc.target, cc, avatarCacheControl)
		}

		assertIdenticonPNG(t, w.Body.Bytes(), tc.wantDim)
	}
}

func TestAvatarHandlerDefaultIdenticonDeterminism(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4"
		hashLowerMD5 = "d41d8cd98f00b204e9800998ecf8427e"
		hashUpperMD5 = "D41D8CD98F00B204E9800998ECF8427E"
		shaA         = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
		shaB         = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b856"
		qIdent64     = "?d=identicon&s=64"
	)

	setupDefaultParamTest(t, existingHash, "")

	wLower := doAvatarRequest(http.MethodGet, avatarPrefix+hashLowerMD5+qIdent64)
	wUpper := doAvatarRequest(http.MethodGet, avatarPrefix+hashUpperMD5+qIdent64)
	if !bytes.Equal(wLower.Body.Bytes(), wUpper.Body.Bytes()) {
		t.Errorf("Expected uppercase and lowercase MD5 hash to produce identical identicon")
	}

	wShaA := doAvatarRequest(http.MethodGet, avatarPrefix+shaA+qIdent64)
	wShaB := doAvatarRequest(http.MethodGet, avatarPrefix+shaB+qIdent64)
	if bytes.Equal(wShaA.Body.Bytes(), wShaB.Body.Bytes()) {
		t.Errorf("Expected distinct SHA-256 hashes differing in last hex char to produce distinct identicons")
	}

	wForcedUser := doAvatarRequest(http.MethodGet, avatarPrefix+existingHash+"?d=identicon&f=y&s=64")
	if bytes.Equal(wForcedUser.Body.Bytes(), wLower.Body.Bytes()) {
		t.Errorf("Expected forced identicon for existingHash to differ from hashLowerMD5 identicon")
	}

	wRealUser := doAvatarRequest(http.MethodGet, avatarPrefix+existingHash+qIdent64)
	if wRealUser.Code != http.StatusOK || bytes.Equal(wRealUser.Body.Bytes(), wForcedUser.Body.Bytes()) {
		t.Errorf("Expected existing user without f=y to return real LDAP avatar rather than identicon")
	}
}

func TestAvatarHandlerDefaultIdenticonPrecedenceAndHTTP(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5"
		missingHash  = "a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6a6"
		qIdent40     = "?d=identicon&s=40"
	)

	setupDefaultParamTest(t, existingHash, "")

	assertAvatarStatusAndCC(t, http.MethodGet, avatarPrefix+missingHash+"?d=identicon&default=404",
		http.StatusNotFound, "")

	target := avatarPrefix + missingHash + qIdent40
	wGet := doAvatarRequest(http.MethodGet, target)
	etag := wGet.Header().Get("ETag")
	wHead := doAvatarRequest(http.MethodHead, target)
	if wHead.Code != http.StatusOK || wHead.Body.Len() != 0 || wHead.Header().Get("ETag") != etag {
		t.Errorf("HEAD identicon: code=%d bodyLen=%d etag=%q, want 200 0 %q",
			wHead.Code, wHead.Body.Len(), wHead.Header().Get("ETag"), etag)
	}

	w304 := httptest.NewRecorder()
	r304 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
	r304.Header.Set("If-None-Match", etag)
	avatarHandler(w304, r304)
	if w304.Code != http.StatusNotModified || w304.Body.Len() != 0 {
		t.Errorf("If-None-Match identicon: code=%d bodyLen=%d, want 304 0", w304.Code, w304.Body.Len())
	}
}

func TestAvatarHandlerDefaultIdenticonCachingAndInvalidHashes(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "b4b4b4b4b4b4b4b4b4b4b4b4b4b4b4b4"
		missingA     = "b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5"
		missingB     = "b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6b6"
		qIdent48     = "?default=identicon&s=48"
		size48       = 48
	)

	setupDefaultParamTest(t, existingHash, "")

	before := metrics.rendersTotal.Load()
	wA1 := doAvatarRequest(http.MethodGet, avatarPrefix+missingA+qIdent48)
	afterA1 := metrics.rendersTotal.Load()
	if wA1.Code != http.StatusOK || afterA1 != before+1 {
		t.Fatalf("first identicon render: code=%d renders=%d, want 200 and %d", wA1.Code, afterA1, before+1)
	}

	keyA := cacheKey{hash: missingA, size: size48, defaultParam: defaultParamIdenticon}
	if _, ok := renderCache.get(keyA, time.Now()); !ok {
		t.Errorf("Expected identicon to be cached under %+v", keyA)
	}

	wA2 := doAvatarRequest(http.MethodGet, avatarPrefix+missingA+qIdent48)
	if metrics.rendersTotal.Load() != afterA1 || !bytes.Equal(wA1.Body.Bytes(), wA2.Body.Bytes()) {
		t.Errorf("Expected repeat request for same hash to hit renderCache without re-rendering")
	}

	wB := doAvatarRequest(http.MethodGet, avatarPrefix+missingB+qIdent48)
	if bytes.Equal(wA1.Body.Bytes(), wB.Body.Bytes()) {
		t.Errorf("Expected distinct missing hashes to produce distinct cached identicons")
	}

	beforeInv := metrics.rendersTotal.Load()
	wInv1 := doAvatarRequest(http.MethodGet, avatarPrefix+"bad-hash-one"+qIdent48)
	wInv2 := doAvatarRequest(http.MethodGet, avatarPrefix+"bad-hash-two"+qIdent48)
	if metrics.rendersTotal.Load() != beforeInv+1 || !bytes.Equal(wInv1.Body.Bytes(), wInv2.Body.Bytes()) {
		t.Errorf("Expected invalid hashes to share single defaultCacheHash identicon entry")
	}

	wDef := doAvatarRequest(http.MethodGet, avatarPrefix+missingA+"?s=48")
	if bytes.Equal(wDef.Body.Bytes(), wA1.Body.Bytes()) {
		t.Errorf("Expected default.png cache key to stay isolated from identicon")
	}
}

func TestAvatarHandlerDefaultIdenticonGravatar(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		foundHash    = "f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1"
		missingHash  = "f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2f2"
		qIdent48     = "?d=identicon&size=48"
		size48       = 48
		wantTwoHits  = 2
	)

	pngBytes := makeSmallTestPNG(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/"+foundHash {
			w.Header().Set(contentType, mimePng)
			_, _ = w.Write(pngBytes)

			return
		}

		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	setupGravatarMockTest(t, srv.URL, defaultGravatarRPS)

	wForced := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+"?d=identicon&f=y&size=48")
	assertIdenticonPNG(t, wForced.Body.Bytes(), size48)
	if hits.Load() != 0 {
		t.Fatalf("forced identicon hits = %d, want 0", hits.Load())
	}

	for range wantTwoHits {
		wMiss := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+qIdent48)
		if !bytes.Equal(wMiss.Body.Bytes(), wForced.Body.Bytes()) {
			t.Fatalf("gravatar miss identicon mismatch (code=%d)", wMiss.Code)
		}
	}

	if got := hits.Load(); got != 1 {
		t.Errorf("Expected 1 Gravatar hit for missing hash, got %d", got)
	}

	wFound := doAvatarRequest(http.MethodGet, avatarPrefix+foundHash+qIdent48)
	if wFound.Code != http.StatusOK || bytes.Equal(wFound.Body.Bytes(), wForced.Body.Bytes()) {
		t.Errorf("Expected real Gravatar avatar for found hash, code=%d hits=%d", wFound.Code, hits.Load())
	}
}

func TestRenderIdenticonBytesBusy(t *testing.T) {
	const targetHash = "f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3f3"

	for range maxConcurrentRenders {
		renderSem <- struct{}{}
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, busyErr := renderIdenticonBytes(canceledCtx, targetHash, defaultAvatarSize, time.Now())
	for range maxConcurrentRenders {
		<-renderSem
	}

	if !errors.Is(busyErr, errRenderBusy) {
		t.Errorf("Expected errRenderBusy from renderIdenticonBytes, got %v", busyErr)
	}
}

func assertMysteryPersonMirrorAndOpacity(t *testing.T, img image.Image, dim int) {
	t.Helper()

	const (
		opaqueAlpha  = 0xffff
		rgbaChannels = 4
	)

	bounds := img.Bounds()
	last := dim - 1

	for y := range dim {
		for x := range (dim + 1) / identiconHalfDiv {
			r0, g0, b0, a0 := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			r1, g1, b1, a1 := img.At(bounds.Min.X+last-x, bounds.Min.Y+y).RGBA()
			c0 := [rgbaChannels]uint32{r0, g0, b0, a0}
			c1 := [rgbaChannels]uint32{r1, g1, b1, a1}
			if a0 != opaqueAlpha || c0 != c1 {
				t.Fatalf("mp pixel (%d,%d) = %v, mirror = %v; want opaque symmetry",
					x, y, c0, c1)
			}
		}
	}
}

func assertMysteryPersonPNG(t *testing.T, body []byte, wantDim int) {
	t.Helper()

	const (
		headYNum       = 35
		headYDen       = 100
		minContrastDim = 16
	)

	img, format, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("image.Decode failed: %v", err)
	}

	bounds := img.Bounds()
	if format != strPng || bounds.Dx() != wantDim || bounds.Dy() != wantDim {
		t.Fatalf("got %q %dx%d, want %q %dx%d", format, bounds.Dx(), bounds.Dy(), strPng, wantDim, wantDim)
	}

	assertMysteryPersonMirrorAndOpacity(t, img, wantDim)

	if wantDim >= minContrastDim {
		bgR, _, _, _ := img.At(bounds.Min.X, bounds.Min.Y).RGBA()
		headX := bounds.Min.X + wantDim/identiconHalfDiv
		headY := bounds.Min.Y + (wantDim*headYNum)/headYDen
		fgR, _, _, _ := img.At(headX, headY).RGBA()
		if fgR <= bgR {
			t.Fatalf("mp head pixel (%d) not brighter than corner bg (%d) at dim=%d", fgR, bgR, wantDim)
		}
	}
}

func TestAvatarHandlerDefaultMysteryPerson(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "c4c4c4c4c4c4c4c4c4c4c4c4c4c4c4c4"
		missingHash  = "c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5"
		corruptHash  = "c6c6c6c6c6c6c6c6c6c6c6c6c6c6c6c6"
		nativeDim    = 512
		size32       = 32
		size36       = 36
		size40       = 40
		size48       = 48
		size64       = 64
	)

	if !isDecodableAvatar(defaultAvatar) {
		t.Fatalf("embedded defaultAvatar must be a valid decodable PNG")
	}

	if canonicalNativeDefault("") != defaultParamMP ||
		canonicalNativeDefault("MM") != defaultParamMP ||
		canonicalNativeDefault("monsterid") != "" {
		t.Fatalf("unexpected canonicalNativeDefault mapping")
	}

	setupDefaultParamTest(t, existingHash, corruptHash)

	tests := []struct {
		target  string
		wantDim int
	}{
		{avatarPrefix + missingHash + "?d=mp", defaultAvatarSize},
		{avatarPrefix + missingHash + "?default=mp&s=64", size64},
		{avatarPrefix + missingHash + "?d=mm&size=48", size48},
		{avatarPrefix + missingHash + "?default=mm&s=32", size32},
		{avatarPrefix + missingHash + "?d=MP&s=40", size40},
		{avatarPrefix + missingHash + "?d=MM&s=36", size36},
		{avatarPrefix + missingHash + "?d=mp&s=0", nativeDim},
		{avatarPrefix + "invalid?d=mp&s=48", size48},
		{avatarPrefix + "?d=mm&s=48", size48},
		{avatarPrefix + corruptHash + "?d=mp&s=48", size48},
		{avatarPrefix + existingHash + "?d=mp&f=y&s=64", size64},
		{avatarPrefix + existingHash + "?default=mm&forcedefault=Y&s=64", size64},
		{avatarPrefix + missingHash + "?d=404&default=mp&s=32", size32},
	}

	for _, tc := range tests {
		w := doAvatarRequest(http.MethodGet, tc.target)
		if w.Code != http.StatusOK || w.Header().Get(contentType) != mimePng {
			t.Fatalf("GET %s: got code=%d ct=%q, want 200 %q",
				tc.target, w.Code, w.Header().Get(contentType), mimePng)
		}

		if cc := w.Header().Get(cacheControlHeader); cc != avatarCacheControl {
			t.Errorf("GET %s: Cache-Control = %q, want %q", tc.target, cc, avatarCacheControl)
		}

		assertMysteryPersonPNG(t, w.Body.Bytes(), tc.wantDim)
	}
}

func TestAvatarHandlerDefaultMysteryPersonPrecedenceAndHTTP(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7c7"
		missingHash  = "c8c8c8c8c8c8c8c8c8c8c8c8c8c8c8c8"
		qMP44        = "?d=mp&s=44"
		qMM44        = "?d=mm&s=44"
	)

	setupDefaultParamTest(t, existingHash, "")

	wMP := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+qMP44)
	wMM := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+qMM44)
	if !bytes.Equal(wMP.Body.Bytes(), wMM.Body.Bytes()) {
		t.Errorf("Expected d=mp and d=mm to return identical PNG bytes")
	}

	wRealUser := doAvatarRequest(http.MethodGet, avatarPrefix+existingHash+qMP44)
	if wRealUser.Code != http.StatusOK || bytes.Equal(wRealUser.Body.Bytes(), wMP.Body.Bytes()) {
		t.Errorf("Expected existing user without f=y to return real LDAP avatar rather than mp")
	}

	assertAvatarStatusAndCC(t, http.MethodGet, avatarPrefix+missingHash+"?d=mp&default=404",
		http.StatusNotFound, "")

	etag := wMP.Header().Get("ETag")
	wHead := doAvatarRequest(http.MethodHead, avatarPrefix+missingHash+qMM44)
	if wHead.Code != http.StatusOK || wHead.Body.Len() != 0 || wHead.Header().Get("ETag") != etag {
		t.Errorf("HEAD mm: code=%d bodyLen=%d etag=%q, want 200 0 %q",
			wHead.Code, wHead.Body.Len(), wHead.Header().Get("ETag"), etag)
	}

	targetMP := avatarPrefix + missingHash + qMP44
	w304 := httptest.NewRecorder()
	r304 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, targetMP, nil)
	r304.Header.Set("If-None-Match", etag)
	avatarHandler(w304, r304)
	if w304.Code != http.StatusNotModified || w304.Body.Len() != 0 {
		t.Errorf("If-None-Match mp: code=%d bodyLen=%d, want 304 0", w304.Code, w304.Body.Len())
	}
}

func TestAvatarHandlerDefaultMysteryPersonCaching(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		existingHash = "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"
		missingA     = "d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5"
		missingB     = "d6d6d6d6d6d6d6d6d6d6d6d6d6d6d6d6"
		size56       = 56
	)

	setupDefaultParamTest(t, existingHash, "")

	before := metrics.rendersTotal.Load()
	w1 := doAvatarRequest(http.MethodGet, avatarPrefix+missingA+"?d=mp&s=56")
	afterFirst := metrics.rendersTotal.Load()
	if w1.Code != http.StatusOK || afterFirst != before+1 {
		t.Fatalf("first mp render: code=%d renders=%d, want 200 and %d", w1.Code, afterFirst, before+1)
	}

	defaultKey := cacheKey{hash: defaultCacheHash, size: size56}
	if _, ok := renderCache.get(defaultKey, time.Now()); !ok {
		t.Errorf("Expected unified default/mp avatar in renderCache under %+v", defaultKey)
	}

	w2 := doAvatarRequest(http.MethodGet, avatarPrefix+missingB+"?default=mm&s=56")
	wDef := doAvatarRequest(http.MethodGet, avatarPrefix+missingA+"?s=56")
	if metrics.rendersTotal.Load() != afterFirst ||
		!bytes.Equal(w1.Body.Bytes(), w2.Body.Bytes()) ||
		!bytes.Equal(w1.Body.Bytes(), wDef.Body.Bytes()) {
		t.Errorf("Expected d=mp, d=mm, and omitted d to share single cached default.png entry")
	}

	wBlank := doAvatarRequest(http.MethodGet, avatarPrefix+missingA+"?d=blank&s=56")
	if bytes.Equal(wBlank.Body.Bytes(), w1.Body.Bytes()) {
		t.Errorf("Expected d=blank cache entry to stay isolated from default/mp")
	}
}

func TestAvatarHandlerDefaultMysteryPersonGravatar(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		foundHash    = "f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4f4"
		missingHash  = "f5f5f5f5f5f5f5f5f5f5f5f5f5f5f5f5"
		size52       = 52
		wantTwoHits  = 2
	)

	pngBytes := makeSmallTestPNG(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/"+foundHash {
			w.Header().Set(contentType, mimePng)
			_, _ = w.Write(pngBytes)

			return
		}

		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	setupGravatarMockTest(t, srv.URL, defaultGravatarRPS)

	wForced := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+"?d=mp&f=y&size=52")
	assertMysteryPersonPNG(t, wForced.Body.Bytes(), size52)
	if hits.Load() != 0 {
		t.Fatalf("forced mp hits = %d, want 0", hits.Load())
	}

	for range wantTwoHits {
		wMiss := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+"?d=mm&size=52")
		if !bytes.Equal(wMiss.Body.Bytes(), wForced.Body.Bytes()) {
			t.Fatalf("gravatar miss mm mismatch (code=%d)", wMiss.Code)
		}
	}

	if got := hits.Load(); got != 1 {
		t.Errorf("Expected 1 Gravatar hit for missing hash, got %d", got)
	}

	wFound := doAvatarRequest(http.MethodGet, avatarPrefix+foundHash+"?d=mp&size=52")
	if wFound.Code != http.StatusOK || bytes.Equal(wFound.Body.Bytes(), wForced.Body.Bytes()) {
		t.Errorf("Expected real Gravatar avatar for found hash, code=%d hits=%d", wFound.Code, hits.Load())
	}
}

func TestCanonicalProxyGravatarGenerator(t *testing.T) {
	genCases := []struct {
		raw  string
		want string
	}{
		{defaultParamMonsterID, defaultParamMonsterID},
		{"WAVATAR", defaultParamWavatar},
		{"Retro", defaultParamRetro},
		{defaultParamRobohash, defaultParamRobohash},
		{"INITIALS", defaultParamInitials},
		{defaultParamColor, defaultParamColor},
		{"", ""},
		{defaultParam404, ""},
		{defaultParamBlank, ""},
		{defaultParamIdenticon, ""},
		{defaultParamMP, ""},
		{defaultParamMM, ""},
		{"https://example.com/a.png", ""},
		{"unknown-gen", ""},
	}

	for _, tc := range genCases {
		if got := canonicalProxyGravatarGenerator(tc.raw); got != tc.want {
			t.Errorf("canonicalProxyGravatarGenerator(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestBuildGravatarRequestURL(t *testing.T) {
	const (
		baseURL  = "https://gravatar.example/avatar"
		safeHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		ruEsc    = "%D0%98%D0%B2%D0%B0%D0%BD+%D0%98%D0%B2%D0%B0%D0%BD%D0%BE%D0%B2"
	)

	urlCases := []struct {
		key  cacheKey
		want string
	}{
		{
			cacheKey{hash: safeHash, size: rawAvatarKeySize},
			baseURL + "/" + safeHash + "?s=490&d=404",
		},
		{
			cacheKey{
				hash:         safeHash,
				size:         rawAvatarKeySize,
				defaultParam: defaultParamRobohash,
				name:         "Ignored",
			},
			baseURL + "/" + safeHash + "?s=490&d=robohash&f=y",
		},
		{
			cacheKey{hash: safeHash, size: rawAvatarKeySize, defaultParam: defaultParamInitials},
			baseURL + "/" + safeHash + "?s=490&d=initials&f=y",
		},
		{
			cacheKey{
				hash:         safeHash,
				size:         rawAvatarKeySize,
				defaultParam: defaultParamInitials,
				initials:     "A&B",
				name:         "Иван Иванов",
			},
			baseURL + "/" + safeHash + "?s=490&d=initials&f=y&initials=A%26B&name=" + ruEsc,
		},
	}

	for _, tc := range urlCases {
		if got := buildGravatarRequestURL(baseURL, safeHash, tc.key); got != tc.want {
			t.Errorf("buildGravatarRequestURL(%+v) = %q, want %q", tc.key, got, tc.want)
		}
	}
}

func TestAvatarHandlerProxyGravatarGenerators(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		missingHash  = "12121212121212121212121212121212"
		size48       = 48
	)

	jpgBytes := makeSmallTestJPEG(t)
	var mu sync.Mutex
	seenQueries := make(map[string]int)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenQueries[r.URL.RawQuery]++
		mu.Unlock()
		if r.URL.Query().Get("d") == defaultParam404 {
			w.WriteHeader(http.StatusNotFound)

			return
		}

		w.Header().Set(contentType, mimeJpeg)
		_, _ = w.Write(jpgBytes)
	}))
	defer srv.Close()

	setupGravatarMockTest(t, srv.URL, defaultGravatarRPS)

	gens := []string{defaultParamMonsterID, defaultParamWavatar, defaultParamRetro, "ROBOHASH", defaultParamColor}
	for _, rawGen := range gens {
		w := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+"?d="+rawGen+"&s=48")
		if w.Code != http.StatusOK || w.Header().Get(contentType) != mimeJpeg {
			t.Fatalf("d=%s: code=%d ct=%q, want 200 %q",
				rawGen, w.Code, w.Header().Get(contentType), mimeJpeg)
		}
	}

	wCached := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+"?d=robohash&s=48")
	wResized := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+"?d=robohash&s=64")
	if wCached.Header().Get(contentType) != mimeJpeg || wResized.Header().Get(contentType) != mimeJpeg {
		t.Fatalf("expected cached/resized robohash JPEG responses")
	}

	mu.Lock()
	roboHits := seenQueries["s=490&d=robohash&f=y"]
	d404Hits := seenQueries["s=490&d=404"]
	mu.Unlock()
	if roboHits != 1 || d404Hits != 1 {
		t.Errorf("expected 1 robohash and 1 d=404 hit, got %d and %d", roboHits, d404Hits)
	}

	roboRenderKey := cacheKey{hash: missingHash, size: size48, defaultParam: defaultParamRobohash}
	if _, ok := renderCache.get(roboRenderKey, time.Now()); !ok {
		t.Errorf("expected robohash renderCache entry %+v", roboRenderKey)
	}
}

func TestAvatarHandlerProxyGravatarInitialsAndName(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		targetHash   = "13131313131313131313131313131313"
		size48       = 48
		wantTotal    = 3
		qAB          = "?d=initials&initials=AB&name=Alice+Bob&f=y&s=48"
		qRU          = "?d=initials&name=%D0%98%D0%B2%D0%B0%D0%BD+%D0%98%D0%B2%D0%B0%D0%BD%D0%BE%D0%B2&f=y&s=48"
		qRetro       = "?d=retro&initials=IGN&name=Ignored&f=y&s=48"
	)

	jpgBytes := makeSmallTestJPEG(t)
	pngBytes := makeSmallTestPNG(t)
	var mu sync.Mutex
	var queries []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		if r.URL.Query().Get("name") == "Иван Иванов" {
			w.Header().Set(contentType, mimePng)
			_, _ = w.Write(pngBytes)

			return
		}

		w.Header().Set(contentType, mimeJpeg)
		_, _ = w.Write(jpgBytes)
	}))
	defer srv.Close()

	setupGravatarMockTest(t, srv.URL, defaultGravatarRPS)

	wAB := doAvatarRequest(http.MethodGet, avatarPrefix+targetHash+qAB)
	wRU := doAvatarRequest(http.MethodGet, avatarPrefix+targetHash+qRU)
	wRetro := doAvatarRequest(http.MethodGet, avatarPrefix+targetHash+qRetro)
	_ = doAvatarRequest(http.MethodGet, avatarPrefix+targetHash+qAB)

	if wAB.Header().Get(contentType) != mimeJpeg || wRU.Header().Get(contentType) != mimePng ||
		wRetro.Header().Get(contentType) != mimeJpeg {
		t.Fatalf("unexpected content types: ab=%q ru=%q retro=%q",
			wAB.Header().Get(contentType), wRU.Header().Get(contentType), wRetro.Header().Get(contentType))
	}

	mu.Lock()
	gotQueries := append([]string(nil), queries...)
	mu.Unlock()
	if len(gotQueries) != wantTotal || gotQueries[0] != "s=490&d=initials&f=y&initials=AB&name=Alice+Bob" ||
		gotQueries[2] != "s=490&d=retro&f=y" {
		t.Fatalf("unexpected forwarded queries: %v", gotQueries)
	}

	initKey := cacheKey{
		hash: targetHash, size: size48, defaultParam: defaultParamInitials, initials: "AB", name: "Alice Bob",
	}
	if _, ok := renderCache.get(initKey, time.Now()); !ok {
		t.Errorf("expected initials renderCache entry %+v", initKey)
	}
}

func TestAvatarHandlerProxyGravatarPrecedence(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		ldapHash     = "14141414141414141414141414141414"
		gravHash     = "15151515151515151515151515151515"
	)

	jpgBytes := makeSmallTestJPEG(t)
	pngBytes := makeSmallTestPNG(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/"+gravHash && r.URL.Query().Get("d") == defaultParam404 {
			w.Header().Set(contentType, mimePng)
			_, _ = w.Write(pngBytes)

			return
		}

		w.Header().Set(contentType, mimeJpeg)
		_, _ = w.Write(jpgBytes)
	}))
	defer srv.Close()

	setupGravatarMockTest(t, srv.URL, defaultGravatarRPS)
	now := time.Now()
	ldapCache.Store(&ldapSnapshot{
		entries:   map[string]avatar{ldapHash: {Image: pngBytes, LastUpdate: now}},
		updatedAt: now,
	})

	wLDAP := doAvatarRequest(http.MethodGet, avatarPrefix+ldapHash+"?d=robohash&s=48")
	if wLDAP.Header().Get(contentType) != mimePng || hits.Load() != 0 {
		t.Fatalf("LDAP user without f=y: ct=%q hits=%d, want %q and 0",
			wLDAP.Header().Get(contentType), hits.Load(), mimePng)
	}

	wForced := doAvatarRequest(http.MethodGet, avatarPrefix+ldapHash+"?d=robohash&f=y&s=48")
	if wForced.Header().Get(contentType) != mimeJpeg || hits.Load() != 1 {
		t.Fatalf("LDAP user with f=y: ct=%q hits=%d, want %q and 1",
			wForced.Header().Get(contentType), hits.Load(), mimeJpeg)
	}

	wRealGrav := doAvatarRequest(http.MethodGet, avatarPrefix+gravHash+"?d=wavatar&s=48")
	if wRealGrav.Header().Get(contentType) != mimePng {
		t.Errorf("Gravatar user without f=y should return real PNG, got %q",
			wRealGrav.Header().Get(contentType))
	}
}

func TestAvatarHandlerProxyGravatarDisabledAndFallback(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		missingHash  = "16161616161616161616161616161616"
	)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	setupGravatarMockTest(t, srv.URL, defaultGravatarRPS)

	wInv := doAvatarRequest(http.MethodGet, avatarPrefix+"bad-hash?d=robohash&s=48")
	wUnk := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+"?d=https://example.com/x.png&f=y&s=48")
	if wInv.Header().Get(contentType) != mimePng || wUnk.Header().Get(contentType) != mimePng || hits.Load() != 0 {
		t.Errorf("invalid hash or non-allowlisted d must fallback locally: hits=%d", hits.Load())
	}

	cfg.GravatarEnabled = false
	wOff := doAvatarRequest(http.MethodGet, avatarPrefix+missingHash+"?d=monsterid&f=y&s=48")
	if wOff.Header().Get(contentType) != mimePng || hits.Load() != 0 {
		t.Errorf("GRAVATAR_ENABLED=false must fallback locally: ct=%q hits=%d",
			wOff.Header().Get(contentType), hits.Load())
	}
}

func TestAvatarHandlerProxyGravatarUpstreamAndCorruptFallback(t *testing.T) {
	const (
		avatarPrefix = "/avatar/"
		targetHash   = "17171717171717171717171717171717"
		corruptHash  = "18181818181818181818181818181818"
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	setupGravatarMockTest(t, srv.URL, defaultGravatarRPS)

	wErr := doAvatarRequest(http.MethodGet, avatarPrefix+targetHash+"?d=retro&f=y&s=48")
	if wErr.Code != http.StatusOK || wErr.Header().Get(contentType) != mimePng {
		t.Errorf("transient upstream error must fallback to default.png, got code=%d ct=%q",
			wErr.Code, wErr.Header().Get(contentType))
	}

	corruptKey := cacheKey{hash: corruptHash, size: rawAvatarKeySize, defaultParam: defaultParamRetro}
	now := time.Now()
	extCache.set(corruptKey, cacheItem{
		data:      []byte("corrupt-cached-generator"),
		updatedAt: now,
		expiresAt: now.Add(time.Minute),
	})

	wCorrupt := doAvatarRequest(http.MethodGet, avatarPrefix+corruptHash+"?d=retro&f=y&s=48")
	if wCorrupt.Code != http.StatusOK || wCorrupt.Header().Get(contentType) != mimePng {
		t.Errorf("corrupt cached generator must fallback to default.png, got code=%d ct=%q",
			wCorrupt.Code, wCorrupt.Header().Get(contentType))
	}

	if _, stillCached := extCache.get(corruptKey, time.Now()); stillCached {
		t.Errorf("expected corrupt extCache generator entry to be evicted")
	}
}

func TestRenderProxyOrDefaultAvatarBusy(t *testing.T) {
	const (
		targetHash = "19191919191919191919191919191919"
		size48     = 48
	)

	setupGravatarMockTest(t, "https://gravatar.example/avatar", defaultGravatarRPS)

	now := time.Now()
	extKey := cacheKey{hash: targetHash, size: rawAvatarKeySize, defaultParam: defaultParamRetro}
	extCache.set(extKey, cacheItem{
		data:      makeSmallTestJPEG(t),
		updatedAt: now,
		expiresAt: now.Add(time.Minute),
	})

	for range maxConcurrentRenders {
		renderSem <- struct{}{}
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, busyErr := renderProxyOrDefaultAvatar(
		canceledCtx,
		targetHash,
		avatarQueryParams{size: size48, defaultParam: defaultParamRetro},
		false,
	)
	for range maxConcurrentRenders {
		<-renderSem
	}

	if !errors.Is(busyErr, errRenderBusy) {
		t.Errorf("expected errRenderBusy from renderProxyOrDefaultAvatar, got %v", busyErr)
	}
}
