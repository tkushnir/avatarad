package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/caarlos0/env/v11"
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

const (
	ldapPort = "389"
	strJpeg  = "jpeg"
	strPng   = "png"
)

var (
	errTestErrorMsg = errors.New("test error message")
)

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

	hs = make(map[string]avatar)
	fillHash()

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

	if got, want := imgType, strJpeg; got != want {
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

	hs = make(map[string]avatar)
	fillHash()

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

	hs = make(map[string]avatar)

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

	hs = make(map[string]avatar)
	fillHash()

	av := hsGet(m)
	av.LastUpdate = av.LastUpdate.Add(-time.Hour)
	hsWrite(m, av)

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

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+m {
			w.Header().Set(contentType, "image/jpeg")
			_, _ = w.Write(defaultAvatar)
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

	hs = make(map[string]avatar)
	fillHash()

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

	hs = make(map[string]avatar)
	fillHash()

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

	hs = make(map[string]avatar)
	fillHash()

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

	if got, want := imgType, strJpeg; got != want {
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

	if got, want := imgType, strJpeg; got != want {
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

	if got, want := imgType, strJpeg; got != want {
		t.Errorf("Want image type '%s', got '%s'", want, got)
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

	if _, ok := fetchGravatar(context.Background(), "b3ba9ac9a9461847e97fa0c39b4ba531"); ok {
		t.Errorf("Expected invalid Gravatar URL to fail")
	}
}

func TestParseAvatarSize(t *testing.T) {
	tests := []struct {
		query string
		want  int
	}{
		{"", defaultAvatarSize},
		{"s=", defaultAvatarSize},
		{"s=120", 120},
		{"size=150", 150},
		{"s=120&size=150", 120},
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
		vals, err := url.ParseQuery(tc.query)
		if err != nil {
			t.Fatalf("unexpected ParseQuery error for %q: %v", tc.query, err)
		}

		if got := parseAvatarSize(vals); got != tc.want {
			t.Errorf("parseAvatarSize(%q) = %d, want %d", tc.query, got, tc.want)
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

func TestPrepareCertsNoSSL(t *testing.T) {
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_SSL", "false")
	t.Setenv("LDAP_TLS", "false")

	_ = env.Parse(&cfg)

	prepareCerts()
}

func TestPanicIf(t *testing.T) {
	err := errTestErrorMsg

	defer func() {
		if r := recover(); r == nil {
			t.Errorf("The code did not panic")
		}
	}()

	panicIf(err)
}

func TestPanicIfWhat(t *testing.T) {
	err := errTestErrorMsg

	defer func() {
		if r := recover(); r == nil {
			t.Errorf("The code did not panic")
		}
	}()

	panicIf(err, "while testing")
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

	if err := svc.shutdown(); err != nil {
		t.Errorf("Cannot shutdown service gracefully")
	}

	<-svcDone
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

	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)

	main()
}

func TestCACertNoFile(t *testing.T) {
	t.Setenv("LDAP_SSL_CACERT_FILE", "/path/does/not/exist")
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)

	_ = env.Parse(&cfg)

	prepareCerts()
}

func TestCACertDevNull(t *testing.T) {
	t.Setenv("LDAP_SSL_CACERT_FILE", "/dev/null")
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_VERIFY_CERT", "false")
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)

	_ = env.Parse(&cfg)

	prepareCerts()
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

	t.Setenv("LDAP_SSL_CACERT_FILE", "/dev/null")
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_PORT", ldapPort)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_SSL", "false")

	main()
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

	t.Setenv("LDAP_SSL_CACERT_FILE", "/dev/null")
	t.Setenv("LDAP_SERVER_FQDN", conf.LdapServerFQDN)
	t.Setenv("LDAP_PORT", ldapPort)
	t.Setenv("LDAP_BIND_USER", conf.LdapBindUser)
	t.Setenv("LDAP_BIND_PASSWORD", conf.LdapBindPasswd)
	t.Setenv("LDAP_USER_BASE", conf.LdapUserBase)
	t.Setenv("LDAP_SSL", "false")
	t.Setenv("LDAP_TLS", "true")

	main()
}
