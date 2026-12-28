// Package v1 keeps the legacy GeoIP (.dat) databases up to date.
package v1

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/user00265/geoip-server/backend/updater"
)

// httpClient is shared across downloads so connections to the single upstream
// host are reused.
var httpClient = &http.Client{Timeout: 300 * time.Second}

// Options configures the legacy database updater.
type Options struct {
	// URLs are the gzipped .dat databases to download.
	URLs []string
	// DBDir is where the decompressed databases are written.
	DBDir string
	// TimestampFile records when the newest database was published upstream.
	TimestampFile string
	// UpdateInterval is how long to wait between successful passes.
	UpdateInterval time.Duration
}

// UpdateDatabases keeps the legacy databases current until ctx is canceled.
// It blocks, so run it in its own goroutine.
func UpdateDatabases(ctx context.Context, opts Options) {
	if err := os.MkdirAll(opts.DBDir, 0o755); err != nil {
		log.Errorf("v1: failed to create database directory %s: %v", opts.DBDir, err)
		return
	}

	targets := make([]updater.Target, 0, len(opts.URLs))
	for _, rawURL := range opts.URLs {
		name, err := outputName(rawURL)
		if err != nil {
			log.Warnf("v1: skipping %q: %v", rawURL, err)
			continue
		}
		targets = append(targets, updater.Target{URL: rawURL, Name: name})
	}
	if len(targets) == 0 {
		log.Warn("v1: no usable database URLs are configured; updates are disabled")
		return
	}

	runner := &updater.Runner{
		Name:           "v1",
		Targets:        targets,
		TimestampFile:  opts.TimestampFile,
		UpdateInterval: opts.UpdateInterval,
		Download: func(ctx context.Context, t updater.Target, lastUpdate time.Time) (bool, time.Time, error) {
			return download(ctx, t, opts.DBDir, lastUpdate)
		},
	}
	runner.Run(ctx)
}

// download fetches one legacy database and decompresses it into destDir.
//
// mailfud.org publishes no checksums for these files — none on the index and
// none in its own update script — so the CRC that gzip verifies while
// decompressing is the only integrity check available here.
func download(ctx context.Context, t updater.Target, destDir string, lastUpdate time.Time) (bool, time.Time, error) {
	resp, err := updater.ConditionalGet(ctx, httpClient, t.URL, lastUpdate, nil)
	if err != nil {
		if errors.Is(err, updater.ErrNotModified) {
			return false, lastUpdate, nil
		}
		return false, time.Time{}, err
	}
	defer resp.Body.Close()
	modTime := updater.ModTime(resp)

	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return false, time.Time{}, fmt.Errorf("failed to read gzip stream from %s: %w", t.URL, err)
	}
	defer gz.Close()

	if err := updater.WriteFileAtomic(filepath.Join(destDir, t.Name), gz); err != nil {
		return false, time.Time{}, err
	}
	return true, modTime, nil
}

// outputName derives the on-disk filename for a database URL, rejecting URLs
// whose last path segment is not a plain filename. The URLs are
// operator-supplied through GEOIPV1_URLS, so the result is never trusted as a
// path fragment without this check.
func outputName(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("unparsable URL: %w", err)
	}
	name := strings.TrimSuffix(path.Base(parsed.Path), ".gz")
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("cannot derive a filename from path %q", parsed.Path)
	}
	return name, nil
}
