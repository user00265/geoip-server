package v1

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/user00265/geoip-server/backend/updater"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	os.Exit(m.Run())
}

func TestOutputName(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		want    string
		wantErr bool
	}{
		{name: "gzipped database", url: "https://mailfud.org/geoip-legacy/GeoIP.dat.gz", want: "GeoIP.dat"},
		{name: "uncompressed", url: "https://mailfud.org/geoip-legacy/GeoIP.dat", want: "GeoIP.dat"},
		{name: "query string is ignored", url: "https://example.test/GeoIP.dat.gz?token=abc", want: "GeoIP.dat"},
		{name: "traversal segment", url: "https://example.test/a/..", wantErr: true},
		{name: "directory", url: "https://example.test/", wantErr: true},
		{name: "no path", url: "https://example.test", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := outputName(tt.url)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("outputName(%q) = %q, want an error", tt.url, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("outputName(%q): %v", tt.url, err)
			}
			if got != tt.want {
				t.Errorf("outputName(%q) = %q, want %q", tt.url, got, tt.want)
			}
		})
	}
}

func TestDownloadDecompressesDatabase(t *testing.T) {
	modTime := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC).Truncate(time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Last-Modified", modTime.Format(http.TimeFormat))
		gz := gzip.NewWriter(w)
		gz.Write([]byte("legacy database"))
		gz.Close()
	}))
	defer srv.Close()

	dir := t.TempDir()
	target := updater.Target{URL: srv.URL + "/GeoIP.dat.gz", Name: "GeoIP.dat"}

	updated, got, err := download(t.Context(), target, dir, time.Time{})
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if !updated {
		t.Error("updated = false, want true")
	}
	if !got.Equal(modTime) {
		t.Errorf("modTime = %s, want %s", got, modTime)
	}

	content, err := os.ReadFile(filepath.Join(dir, "GeoIP.dat"))
	if err != nil {
		t.Fatalf("reading result: %v", err)
	}
	if string(content) != "legacy database" {
		t.Errorf("content = %q, want %q", content, "legacy database")
	}
}

func TestDownloadReportsBadStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	target := updater.Target{URL: srv.URL + "/GeoIP.dat.gz", Name: "GeoIP.dat"}
	_, _, err := download(t.Context(), target, t.TempDir(), time.Time{})
	if err == nil {
		t.Fatal("download succeeded, want an error")
	}
	// A 503 is transient: it must not be mistaken for a credential problem,
	// which would stop updates permanently.
	if updater.IsAuthError(err) {
		t.Errorf("IsAuthError(%v) = true, want false", err)
	}
}

func TestDownloadLeavesTruncatedTransferUnpublished(t *testing.T) {
	// Serve a gzip stream that ends mid-record; its CRC never checks out.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		var truncated []byte
		func() {
			rec := httptest.NewRecorder()
			gz := gzip.NewWriter(rec)
			gz.Write([]byte("legacy database"))
			gz.Close()
			body := rec.Body.Bytes()
			truncated = body[:len(body)-6]
		}()
		w.Write(truncated)
	}))
	defer srv.Close()

	dir := t.TempDir()
	target := updater.Target{URL: srv.URL + "/GeoIP.dat.gz", Name: "GeoIP.dat"}

	if _, _, err := download(t.Context(), target, dir, time.Time{}); err == nil {
		t.Fatal("download succeeded, want an error for a truncated stream")
	}
	if _, err := os.Stat(filepath.Join(dir, "GeoIP.dat")); !os.IsNotExist(err) {
		t.Error("a truncated download was published to the database directory")
	}
}
