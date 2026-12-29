package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sudo-kraken/finances-tracker/server/webui"
)

// TestAssetsServedWithCorrectTypes guards the embedded-asset route. The
// FileServer must NOT strip the /assets/ URL prefix: the embedded FS already
// mirrors it (dist/assets/...), and stripping made every asset 404 as
// text/plain, which browsers then refused to execute (nosniff), leaving the
// SPA a white page.
func TestAssetsServedWithCorrectTypes(t *testing.T) {
	handler := http.FileServer(http.FS(webui.Assets()))

	shell := httptest.NewRequest("GET", "/login", nil)
	rec := httptest.NewRecorder()
	http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(webui.IndexHTML())
	}).ServeHTTP(rec, shell)

	shellHTML := rec.Body.String()
	start := strings.Index(shellHTML, "/assets/")
	if start < 0 {
		// The checked-in placeholder shell carries no asset references; the
		// real bundle is embedded by the Dockerfile. CI builds the frontend
		// before running the Go tests, so this skip only fires for a bare
		// `go test` without the frontend toolchain.
		t.Skip("placeholder index.html has no asset references")
	}
	rest := shellHTML[start:]
	end := strings.IndexAny(rest, "\"'")
	if end < 0 {
		t.Fatal("unterminated asset reference in the SPA shell")
	}
	script := rest[:end]

	req := httptest.NewRequest("GET", script, nil)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", script, rec2.Code)
	}
	contentType := rec2.Header().Get("Content-Type")
	if !strings.Contains(contentType, "javascript") {
		t.Errorf("GET %s content type = %q, want javascript", script, contentType)
	}
	if strings.Contains(rec2.Header().Get("Cache-Control"), "no-store") {
		t.Errorf("hashed assets must not be sent with no-store")
	}
}
