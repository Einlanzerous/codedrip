package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const shellHTML = `<!doctype html><div id="app"></div>`

func newTestHandler() http.Handler {
	return New(Deps{
		Version: "dev",
		Web: fstest.MapFS{
			"index.html":    {Data: []byte(shellHTML)},
			"assets/a-1.js": {Data: []byte("console.log(1)")},
		},
	})
}

func get(h http.Handler, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func TestHealthz(t *testing.T) {
	rec := get(newTestHandler(), "/healthz")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type = %q", ct)
	}
	if got, want := strings.TrimSpace(rec.Body.String()), `{"status":"ok","version":"dev","sha":null}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestHealthzWithCommit(t *testing.T) {
	sha := strings.Repeat("a", 40)
	h := New(Deps{Version: "1.2.3", Commit: &sha, Web: fstest.MapFS{}})
	want := `{"status":"ok","version":"1.2.3","sha":"` + sha + `"}`
	if got := strings.TrimSpace(get(h, "/healthz").Body.String()); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestUnknownAPIPathIsJSON404(t *testing.T) {
	rec := get(newTestHandler(), "/api/nope")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type = %q", ct)
	}
	if strings.Contains(rec.Body.String(), "<") {
		t.Fatalf("body looks like HTML: %s", rec.Body)
	}
	want := `{"error":{"code":"not_found","message":"no such API route"}}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestSPAFallbackServesIndex(t *testing.T) {
	rec := get(newTestHandler(), "/some/spa/route")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Body.String() != shellHTML {
		t.Fatalf("body = %q, want the shell", rec.Body)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("cache-control = %q", cc)
	}
}

func TestAssetsAreImmutableAndMissingAssetIs404(t *testing.T) {
	h := newTestHandler()
	rec := get(h, "/assets/a-1.js")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("asset: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	if rec := get(h, "/assets/gone.js"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing asset status = %d", rec.Code)
	}
}

func TestNoBuildIs503(t *testing.T) {
	h := New(Deps{Version: "dev", Web: fstest.MapFS{}})
	if rec := get(h, "/"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
}
