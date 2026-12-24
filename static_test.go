package main

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// The page's files go out compressed, and only when they changed.
func TestPageFiles(t *testing.T) {
	h := webServer(t)
	get := func(path, encoding, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Accept-Encoding", encoding)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	plain := get("/app.css", "", "")
	zipped := get("/app.css", "br, gzip", "")
	if zipped.Header().Get("Content-Encoding") != "gzip" || zipped.Body.Len() > plain.Body.Len()/2 {
		t.Errorf("app.css: %d bytes, compressed %d", plain.Body.Len(), zipped.Body.Len())
	}
	full := plain.Body.String()
	z, err := gzip.NewReader(zipped.Body)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(z); string(b) != full {
		t.Error("the compressed file is not the same")
	}
	tag := zipped.Header().Get("ETag")
	if w := get("/app.css", "gzip", tag); w.Code != 304 || w.Body.Len() != 0 {
		t.Errorf("asked again: %d with %d bytes, want 304", w.Code, w.Body.Len())
	}
	if w := get("/app.css", "gzip;q=0", ""); w.Header().Get("Content-Encoding") != "" {
		t.Error("compressed for a browser that doesn't take it")
	}
	if w := get("/nope.js", "", ""); w.Code != 404 {
		t.Errorf("missing file: %d", w.Code)
	}
	if w := get("/", "", ""); w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Errorf("/: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
}

// The policy only allows scripts in files, so the page can't have any inline.
func TestSecurityHeaders(t *testing.T) {
	_, do := authApp(t)
	w := do("GET", "/", "", nil)
	if w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Errorf("headers: %v", w.Header())
	}
	page := do2(webServer(t), "/")
	if strings.Contains(page, "<script>") || strings.Contains(page, " onclick=") {
		t.Error("index.html has an inline script, which the policy blocks")
	}
}

func do2(h http.Handler, path string) string {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Body.String()
}

func TestSamplesAreCompressed(t *testing.T) {
	app, do := authApp(t)
	run(app, 0, 60, func(int, string) bool { return false })
	w := do("GET", "/api/samples?from=1&to=99999999999999", "", nil, func(r *http.Request) { r.Header.Set("Accept-Encoding", "gzip") })
	z, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(z); !strings.Contains(string(b), `"series":[{`) {
		t.Errorf("got %.200s", b)
	}
}

// A name with several addresses keeps the one being pinged.
func TestPickAddr(t *testing.T) {
	var addrs []netip.Addr
	for _, s := range []string{"2001:db8::1", "192.0.2.2", "192.0.2.1"} {
		addrs = append(addrs, netip.MustParseAddr(s))
	}
	for current, want := range map[string]string{
		"": "192.0.2.2", "192.0.2.1": "192.0.2.1", "2001:db8::1": "2001:db8::1", "192.0.2.9": "192.0.2.2",
	} {
		if got := pickAddr(addrs, current); got != want {
			t.Errorf("current %q: picked %s, want %s", current, got, want)
		}
	}
	if got := pickAddr(addrs[:1], ""); got != "2001:db8::1" {
		t.Errorf("only IPv6: picked %s", got)
	}
}
