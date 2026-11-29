package web

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPAHandler(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":    {Data: []byte("<html>shell</html>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
		"favicon.svg":   {Data: []byte("<svg/>")},
	}
	h := (&Server{}).spaHandler(fsys)
	get := func(path string) (int, string, string) {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest("GET", path, nil))
		for name, want := range map[string]string{
			"Content-Security-Policy": "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'self'; object-src 'none'",
			"X-Frame-Options":         "DENY",
			"X-Content-Type-Options":  "nosniff",
			"Referrer-Policy":         "strict-origin-when-cross-origin",
		} {
			if got := rec.Header().Get(name); got != want {
				t.Errorf("%s: %s = %q, want %q", path, name, got, want)
			}
		}
		return rec.Code, rec.Body.String(), rec.Header().Get("Cache-Control")
	}

	for _, path := range []string{"/", "/services/web", "/login", "/../../etc/passwd"} {
		if code, body, cache := get(path); code != 200 || !strings.Contains(body, "shell") || cache != "no-cache" {
			t.Errorf("%s: want the shell, got %d %q cache=%q", path, code, body, cache)
		}
	}
	code, body, cache := get("/assets/app.js")
	if code != 200 || body != "console.log(1)" || !strings.Contains(cache, "immutable") {
		t.Errorf("asset: %d %q cache=%q", code, body, cache)
	}
	if code, body, _ := get("/favicon.svg"); code != 200 || body != "<svg/>" {
		t.Errorf("a root file: %d %q", code, body)
	}
}

func TestSPAHandlerWithoutABuild(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Server{}).spaHandler(fstest.MapFS{".gitkeep": {}})(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), "not built") {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
}

func TestSPAHSTS(t *testing.T) {
	proxies, err := ParseProxies("192.0.2.10")
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{TrustedProxies: proxies}).Routes()
	for _, tc := range []struct {
		name, url, peer, proto, want string
	}{
		{"plain HTTP", "http://panel/", "192.0.2.20:1234", "", ""},
		{"TLS", "https://panel/", "192.0.2.20:1234", "", "max-age=31536000"},
		{"trusted proxy", "http://panel/", "192.0.2.10:1234", "https", "max-age=31536000"},
		{"untrusted peer", "http://panel/", "192.0.2.20:1234", "https", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", tc.url, nil)
			req.RemoteAddr = tc.peer
			if tc.proto != "" {
				req.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if got := rec.Result().Header.Get("Strict-Transport-Security"); got != tc.want {
				t.Errorf("Strict-Transport-Security = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSPAAssetEncodingNegotiation(t *testing.T) {
	h := (&Server{}).spaHandler(fstest.MapFS{
		"assets/app.js":    {Data: []byte("plain")},
		"assets/app.js.gz": {Data: []byte("compressed")},
	})
	for _, tc := range []struct {
		accept, wantEncoding, wantBody string
	}{
		{"br, gzip", "gzip", "compressed"},
		{"*;q=0.5, gzip;q=0", "", "plain"},
		{"br", "", "plain"},
		{"*;q=0.5", "gzip", "compressed"},
	} {
		req := httptest.NewRequest("GET", "/assets/app.js", nil)
		req.Header.Set("Accept-Encoding", tc.accept)
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != 200 || rec.Header().Get("Content-Encoding") != tc.wantEncoding || rec.Body.String() != tc.wantBody ||
			rec.Header().Get("Vary") != "Accept-Encoding" || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
			t.Errorf("Accept-Encoding %q: %d %v %q", tc.accept, rec.Code, rec.Header(), rec.Body)
		}
	}
}

func TestLegacyAppPathsRedirectToTheRoot(t *testing.T) {
	h := (&Server{}).Routes()
	for in, want := range map[string]string{
		"/app/":                  "/",
		"/app/services/web/logs": "/services/web/logs",
		"/app/stacks?x=1":        "/stacks?x=1",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", in, nil))
		if rec.Code != 301 || rec.Header().Get("Location") != want {
			t.Errorf("%s: %d -> %q, want %q", in, rec.Code, rec.Header().Get("Location"), want)
		}
	}
}
