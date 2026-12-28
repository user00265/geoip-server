package frontend

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	log "github.com/sirupsen/logrus"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	os.Exit(m.Run())
}

// newTestServer builds the handler over a database directory holding one v1 and
// one v2 database.
func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	dir := t.TempDir()
	for _, db := range []struct{ sub, name, content string }{
		{"v1", "GeoIP.dat", "legacy database"},
		{"v2", "GeoLite2-City.mmdb", "city database"},
	} {
		if err := os.MkdirAll(filepath.Join(dir, db.sub), 0o755); err != nil {
			t.Fatalf("creating %s: %v", db.sub, err)
		}
		path := filepath.Join(dir, db.sub, db.name)
		if err := os.WriteFile(path, []byte(db.content), 0o644); err != nil {
			t.Fatalf("seeding %s: %v", path, err)
		}
	}
	return NewServer(&ServerConfig{DatabaseDir: dir}).Handler
}

func TestServerServesAllowlistedDatabases(t *testing.T) {
	handler := newTestServer(t)

	tests := []struct {
		path string
		want string
	}{
		{path: "/GeoIP.dat", want: "legacy database"},
		{path: "/GeoLite2-City.mmdb", want: "city database"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if got := rec.Body.String(); got != tt.want {
				t.Errorf("body = %q, want %q", got, tt.want)
			}
			if rec.Header().Get("Last-Modified") == "" {
				t.Error("Last-Modified header is missing")
			}
		})
	}
}

func TestServerRejectsEverythingElse(t *testing.T) {
	handler := newTestServer(t)

	paths := []string{
		"/",
		"/GeoIPCity.dat",    // allowlisted, but not downloaded yet
		"/notadatabase.txt", // not allowlisted
		"/v1/GeoIP.dat",     // the layout on disk is not part of the URL space
		"/GeoIP.dat/",
		"/geoip.dat", // the allowlist is case-sensitive
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

			if rec.Code != http.StatusNotFound {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusNotFound)
			}
		})
	}
}

func TestServerRejectsPathTraversal(t *testing.T) {
	handler := newTestServer(t)

	// ServeMux normalizes a traversal before any handler sees it, answering
	// with a redirect to the cleaned path...
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/../../etc/passwd", nil))

	if rec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusTemporaryRedirect)
	}
	cleaned := rec.Header().Get("Location")
	if cleaned != "/etc/passwd" {
		t.Fatalf("redirected to %q, want %q", cleaned, "/etc/passwd")
	}

	// ...and the cleaned path is not on the allowlist, so it ends in a 404
	// without any filesystem path ever being built from the request.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, cleaned, nil))

	if rec.Code != http.StatusNotFound {
		t.Errorf("status for %q = %d, want %d", cleaned, rec.Code, http.StatusNotFound)
	}
}

func TestServerHealthEndpoint(t *testing.T) {
	handler := newTestServer(t)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "OK\n" {
		t.Errorf("body = %q, want %q", got, "OK\n")
	}
}

func TestServerAnswersConditionalRequests(t *testing.T) {
	handler := newTestServer(t)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/GeoIP.dat", nil))
	lastModified := rec.Header().Get("Last-Modified")

	// Re-requesting with the timestamp just served must produce a 304.
	conditional := httptest.NewRequest(http.MethodGet, "/GeoIP.dat", nil)
	conditional.Header.Set("If-Modified-Since", lastModified)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, conditional)

	if rec.Code != http.StatusNotModified {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusNotModified)
	}

	// A client holding a newer timestamp is also up to date; the previous
	// hand-rolled comparison required an exact match and re-sent the file.
	newer := httptest.NewRequest(http.MethodGet, "/GeoIP.dat", nil)
	newer.Header.Set("If-Modified-Since", "Wed, 01 Jan 2098 00:00:00 GMT")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, newer)

	if rec.Code != http.StatusNotModified {
		t.Errorf("status for a newer If-Modified-Since = %d, want %d", rec.Code, http.StatusNotModified)
	}
}

func TestPortFallsBackToDefault(t *testing.T) {
	t.Setenv("PORT", "")
	if got := Port(); got != DefaultPort {
		t.Errorf("Port() = %q, want %q", got, DefaultPort)
	}

	t.Setenv("PORT", "9999")
	if got := Port(); got != "9999" {
		t.Errorf("Port() = %q, want %q", got, "9999")
	}
}
