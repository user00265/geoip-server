// Package v2 keeps the MaxMind GeoLite2 (.mmdb) databases up to date.
package v2

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/user00265/geoip-server/backend/updater"
)

const (
	// maxChecksumBytes bounds the checksum sidecar read; it holds a single line.
	maxChecksumBytes = 4096

	// authHint points the operator at the settings a rejected credential
	// implicates.
	authHint = "check MAXMIND_ACCOUNT_ID and MAXMIND_LICENSE_KEY"
)

// httpClient is shared across downloads so connections to the single upstream
// host are reused.
var httpClient = &http.Client{Timeout: 300 * time.Second}

// Options configures the GeoLite2 updater.
type Options struct {
	// URLs maps each download URL to the .mmdb filename its archive yields.
	URLs map[string]string
	// AccountID and LicenseKey authenticate to MaxMind.
	AccountID  string
	LicenseKey string
	// DBDir is where the extracted databases are written.
	DBDir string
	// TimestampFile records when the newest database was published upstream.
	TimestampFile string
	// UpdateInterval is how long to wait between successful passes.
	UpdateInterval time.Duration
}

// UpdateDatabases keeps the GeoLite2 databases current until ctx is canceled.
// It blocks, so run it in its own goroutine.
func UpdateDatabases(ctx context.Context, opts Options) {
	if err := os.MkdirAll(opts.DBDir, 0o755); err != nil {
		log.Errorf("v2: failed to create database directory %s: %v", opts.DBDir, err)
		return
	}

	targets := make([]updater.Target, 0, len(opts.URLs))
	for rawURL, name := range opts.URLs {
		targets = append(targets, updater.Target{URL: rawURL, Name: name})
	}
	// Map iteration is randomized; sort so log output has a stable order.
	slices.SortFunc(targets, func(a, b updater.Target) int {
		return strings.Compare(a.Name, b.Name)
	})

	creds := &updater.BasicAuth{Username: opts.AccountID, Password: opts.LicenseKey}
	runner := &updater.Runner{
		Name:           "v2",
		Targets:        targets,
		TimestampFile:  opts.TimestampFile,
		UpdateInterval: opts.UpdateInterval,
		AuthHint:       authHint,
		Download: func(ctx context.Context, t updater.Target, lastUpdate time.Time) (bool, time.Time, error) {
			return download(ctx, t, opts.DBDir, creds, lastUpdate)
		},
	}
	runner.Run(ctx)
}

// download fetches one GeoLite2 archive, checks it against the SHA-256 digest
// MaxMind publishes beside it, and extracts the database only if the two agree.
//
// A mismatch is reported as an ordinary error, which the runner treats as
// transient: the usual cause is the database rotating between the two requests,
// and the next attempt picks up the matching pair.
func download(ctx context.Context, t updater.Target, destDir string, creds *updater.BasicAuth, lastUpdate time.Time) (bool, time.Time, error) {
	resp, err := updater.ConditionalGet(ctx, httpClient, t.URL, lastUpdate, creds)
	if err != nil {
		if errors.Is(err, updater.ErrNotModified) {
			return false, lastUpdate, nil
		}
		return false, time.Time{}, err
	}
	defer resp.Body.Close()
	modTime := updater.ModTime(resp)

	// Buffer the archive to disk, hashing it as it arrives: nothing may be
	// extracted before the digest has been confirmed.
	archive, err := os.CreateTemp(destDir, ".download-*.tar.gz")
	if err != nil {
		return false, time.Time{}, fmt.Errorf("failed to create temporary file in %s: %w", destDir, err)
	}
	defer func() {
		archive.Close()
		os.Remove(archive.Name())
	}()

	digest := sha256.New()
	if _, err := updater.CopyLimited(io.MultiWriter(archive, digest), resp.Body); err != nil {
		return false, time.Time{}, fmt.Errorf("failed to download %s: %w", t.Name, err)
	}

	want, err := fetchChecksum(ctx, t.URL, creds)
	if err != nil {
		return false, time.Time{}, err
	}
	if got := hex.EncodeToString(digest.Sum(nil)); got != want {
		return false, time.Time{}, fmt.Errorf("checksum mismatch for %s: upstream published %s but the download hashes to %s", t.Name, want, got)
	}

	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return false, time.Time{}, fmt.Errorf("failed to rewind archive for %s: %w", t.Name, err)
	}
	if err := extract(archive, filepath.Join(destDir, t.Name), t.Name); err != nil {
		return false, time.Time{}, err
	}
	return true, modTime, nil
}

// extract writes the archive entry called name to destPath.
func extract(archive io.Reader, destPath, name string) error {
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("failed to read gzip stream for %s: %w", name, err)
	}
	defer gz.Close()

	tarReader := tar.NewReader(gz)
	for {
		hdr, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%s not found in archive", name)
		}
		if err != nil {
			return fmt.Errorf("failed to read archive for %s: %w", name, err)
		}
		// destPath comes from the caller's configured name, never from the
		// archive, so a crafted entry name cannot redirect the write.
		if hdr.Typeflag == tar.TypeReg && path.Base(hdr.Name) == name {
			return updater.WriteFileAtomic(destPath, tarReader)
		}
	}
}

// fetchChecksum retrieves the SHA-256 digest MaxMind publishes for an archive.
func fetchChecksum(ctx context.Context, archiveURL string, creds *updater.BasicAuth) (string, error) {
	sidecar, err := checksumURL(archiveURL)
	if err != nil {
		return "", err
	}

	resp, err := updater.ConditionalGet(ctx, httpClient, sidecar, time.Time{}, creds)
	if err != nil {
		return "", fmt.Errorf("failed to fetch checksum for %s: %w", archiveURL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumBytes))
	if err != nil {
		return "", fmt.Errorf("failed to read checksum for %s: %w", archiveURL, err)
	}
	return parseChecksum(body)
}

// checksumURL returns the address of an archive's checksum sidecar. MaxMind
// serves it from the same endpoint with ".sha256" appended to the suffix
// parameter.
func checksumURL(archiveURL string) (string, error) {
	parsed, err := url.Parse(archiveURL)
	if err != nil {
		return "", fmt.Errorf("unparsable URL %q: %w", archiveURL, err)
	}
	if query := parsed.Query(); query.Get("suffix") != "" {
		query.Set("suffix", query.Get("suffix")+".sha256")
		parsed.RawQuery = query.Encode()
	} else {
		parsed.Path += ".sha256"
	}
	return parsed.String(), nil
}

// parseChecksum reads the digest out of a sha256sum-style line, which pairs the
// hex digest with the dated filename it was computed over.
func parseChecksum(body []byte) (string, error) {
	fields := strings.Fields(string(body))
	if len(fields) == 0 {
		return "", errors.New("checksum response is empty")
	}
	sum := strings.ToLower(fields[0])
	if len(sum) != hex.EncodedLen(sha256.Size) {
		return "", fmt.Errorf("checksum response is not a SHA-256 digest: %q", sum)
	}
	if _, err := hex.DecodeString(sum); err != nil {
		return "", fmt.Errorf("checksum response is not hexadecimal: %q", sum)
	}
	return sum, nil
}
