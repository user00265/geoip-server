package v2

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

const (
	testEdition = "GeoLite2-Test.mmdb"
	testEntry   = "GeoLite2-Test_20260101/GeoLite2-Test.mmdb"
)

var testCreds = &updater.BasicAuth{Username: "account", Password: "license"}

// fakeMaxMind serves an archive and its checksum sidecar the way MaxMind's
// download endpoint does, with the digest overridable to simulate corruption.
type fakeMaxMind struct {
	archive     []byte
	checksum    string
	modTime     time.Time
	sidecarCode int
}

func (f *fakeMaxMind) start(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, ok := r.BasicAuth(); !ok || user != testCreds.Username || pass != testCreds.Password {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Query().Get("suffix") {
		case "tar.gz":
			w.Header().Set("Last-Modified", f.modTime.Format(http.TimeFormat))
			w.Write(f.archive)
		case "tar.gz.sha256":
			if f.sidecarCode != 0 {
				w.WriteHeader(f.sidecarCode)
				return
			}
			fmt.Fprintf(w, "%s  GeoLite2-Test_20260101.tar.gz\n", f.checksum)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/geoip/databases/GeoLite2-Test/download?suffix=tar.gz"
}

func buildArchive(t *testing.T, entry string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{Name: entry, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("writing tar header: %v", err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatalf("writing tar body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("closing tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("closing gzip: %v", err)
	}
	return buf.Bytes()
}

func newFakeMaxMind(t *testing.T, content []byte) *fakeMaxMind {
	t.Helper()
	archive := buildArchive(t, testEntry, content)
	sum := sha256.Sum256(archive)
	return &fakeMaxMind{
		archive:  archive,
		checksum: hex.EncodeToString(sum[:]),
		modTime:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Truncate(time.Second),
	}
}

func TestDownloadVerifiesChecksumAndExtracts(t *testing.T) {
	dir := t.TempDir()
	server := newFakeMaxMind(t, []byte("mmdb payload"))
	url := server.start(t)

	updated, modTime, err := download(t.Context(), updater.Target{URL: url, Name: testEdition}, dir, testCreds, time.Time{})
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if !updated {
		t.Error("updated = false, want true")
	}
	if !modTime.Equal(server.modTime) {
		t.Errorf("modTime = %s, want %s", modTime, server.modTime)
	}

	got, err := os.ReadFile(filepath.Join(dir, testEdition))
	if err != nil {
		t.Fatalf("reading extracted database: %v", err)
	}
	if string(got) != "mmdb payload" {
		t.Errorf("content = %q, want %q", got, "mmdb payload")
	}

	// The archive is buffered to disk to be hashed; leaving it behind would
	// cost another copy of every database on each refresh.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading dir: %v", err)
	}
	if len(entries) != 1 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("directory holds %v, want only the extracted database", names)
	}
}

func TestDownloadRejectsChecksumMismatch(t *testing.T) {
	dir := t.TempDir()
	server := newFakeMaxMind(t, []byte("mmdb payload"))
	// Advertise a digest that does not match the bytes served.
	server.checksum = hex.EncodeToString(bytes.Repeat([]byte{0xab}, sha256.Size))
	url := server.start(t)

	existing := filepath.Join(dir, testEdition)
	if err := os.WriteFile(existing, []byte("previous good database"), 0o644); err != nil {
		t.Fatalf("seeding database: %v", err)
	}

	if _, _, err := download(t.Context(), updater.Target{URL: url, Name: testEdition}, dir, testCreds, time.Time{}); err == nil {
		t.Fatal("download succeeded, want a checksum mismatch error")
	}

	got, err := os.ReadFile(existing)
	if err != nil {
		t.Fatalf("reading database: %v", err)
	}
	if string(got) != "previous good database" {
		t.Errorf("content = %q, want the previous database to be left untouched", got)
	}

	// The buffered archive must not survive the failure.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading dir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("directory holds %d entries, want only the existing database", len(entries))
	}
}

func TestDownloadReportsRejectedCredentialsAsAuthError(t *testing.T) {
	dir := t.TempDir()
	server := newFakeMaxMind(t, []byte("mmdb payload"))
	url := server.start(t)

	wrong := &updater.BasicAuth{Username: "account", Password: "revoked"}
	_, _, err := download(t.Context(), updater.Target{URL: url, Name: testEdition}, dir, wrong, time.Time{})
	if err == nil {
		t.Fatal("download succeeded, want an authentication error")
	}
	if !updater.IsAuthError(err) {
		t.Errorf("IsAuthError(%v) = false, want true so the runner stops retrying", err)
	}
}

func TestDownloadReportsRejectedChecksumCredentialsAsAuthError(t *testing.T) {
	dir := t.TempDir()
	server := newFakeMaxMind(t, []byte("mmdb payload"))
	// The archive downloads fine but the sidecar rejects the credentials.
	server.sidecarCode = http.StatusForbidden
	url := server.start(t)

	_, _, err := download(t.Context(), updater.Target{URL: url, Name: testEdition}, dir, testCreds, time.Time{})
	if err == nil {
		t.Fatal("download succeeded, want an authentication error")
	}
	if !updater.IsAuthError(err) {
		t.Errorf("IsAuthError(%v) = false, want true", err)
	}
}

func TestDownloadSkipsUnchangedDatabase(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Modified-Since") == "" {
			t.Error("request omitted If-Modified-Since")
		}
		w.WriteHeader(http.StatusNotModified)
	}))
	defer srv.Close()

	lastUpdate := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	url := srv.URL + "/geoip/databases/GeoLite2-Test/download?suffix=tar.gz"

	updated, modTime, err := download(t.Context(), updater.Target{URL: url, Name: testEdition}, dir, testCreds, lastUpdate)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if updated {
		t.Error("updated = true, want false for a 304 response")
	}
	if !modTime.Equal(lastUpdate) {
		t.Errorf("modTime = %s, want the unchanged %s", modTime, lastUpdate)
	}
}

func TestChecksumURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "suffix parameter",
			in:   "https://download.maxmind.com/geoip/databases/GeoLite2-City/download?suffix=tar.gz",
			want: "https://download.maxmind.com/geoip/databases/GeoLite2-City/download?suffix=tar.gz.sha256",
		},
		{
			name: "plain path",
			in:   "https://example.test/GeoLite2-City.tar.gz",
			want: "https://example.test/GeoLite2-City.tar.gz.sha256",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := checksumURL(tt.in)
			if err != nil {
				t.Fatalf("checksumURL: %v", err)
			}
			if got != tt.want {
				t.Errorf("checksumURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestParseChecksum(t *testing.T) {
	digest := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

	tests := []struct {
		name    string
		body    string
		want    string
		wantErr bool
	}{
		{name: "sha256sum line", body: digest + "  GeoLite2-City_20260101.tar.gz\n", want: digest},
		{name: "digest only", body: digest, want: digest},
		{name: "uppercase", body: "E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855", want: digest},
		{name: "empty", body: "  \n", wantErr: true},
		{name: "truncated", body: "abcdef  file", wantErr: true},
		{name: "not hexadecimal", body: "zzzzc44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseChecksum([]byte(tt.body))
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseChecksum(%q) = %q, want an error", tt.body, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseChecksum(%q): %v", tt.body, err)
			}
			if got != tt.want {
				t.Errorf("parseChecksum(%q) = %q, want %q", tt.body, got, tt.want)
			}
		})
	}
}

func TestExtractRequiresTheNamedEntry(t *testing.T) {
	dir := t.TempDir()
	archive := buildArchive(t, "GeoLite2-Other_20260101/GeoLite2-Other.mmdb", []byte("other"))

	err := extract(bytes.NewReader(archive), filepath.Join(dir, testEdition), testEdition)
	if err == nil {
		t.Fatal("extract succeeded, want an error for a missing entry")
	}
	if _, statErr := os.Stat(filepath.Join(dir, testEdition)); !os.IsNotExist(statErr) {
		t.Error("extract wrote a file despite not finding its entry")
	}
}
