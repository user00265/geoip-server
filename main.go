// Command geoip-server downloads GeoIP databases and serves them over HTTP.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/user00265/geoip-server/backend"
	v1 "github.com/user00265/geoip-server/backend/v1"
	v2 "github.com/user00265/geoip-server/backend/v2"
	"github.com/user00265/geoip-server/frontend"
	"github.com/user00265/geoip-server/logging"
	"github.com/user00265/geoip-server/version"
)

const (
	// shutdownTimeout bounds how long in-flight downloads may finish after a
	// termination signal.
	shutdownTimeout = 5 * time.Second
	// healthcheckTimeout bounds the healthcheck subcommand's probe.
	healthcheckTimeout = 3 * time.Second
)

// geoLite2Editions maps each MaxMind download endpoint to the database file its
// archive contains.
var geoLite2Editions = map[string]string{
	"https://download.maxmind.com/geoip/databases/GeoLite2-ASN/download?suffix=tar.gz":     "GeoLite2-ASN.mmdb",
	"https://download.maxmind.com/geoip/databases/GeoLite2-City/download?suffix=tar.gz":    "GeoLite2-City.mmdb",
	"https://download.maxmind.com/geoip/databases/GeoLite2-Country/download?suffix=tar.gz": "GeoLite2-Country.mmdb",
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}

	logging.Setup(os.Getenv("LOGLEVEL"))
	log.Infof("Starting geoip-server %s (%s)", version.BuildVersion, version.GitCommit)

	if err := run(); err != nil {
		log.Fatalf("%v", err)
	}
	log.Info("Server stopped")
}

// run starts the updaters and serves databases until a termination signal
// arrives. It returns once the server has shut down.
func run() error {
	cfg, err := backend.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	// A single context stops the updaters and the server together, so a
	// termination signal ends in-flight downloads instead of killing them.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go v1.UpdateDatabases(ctx, v1.Options{
		URLs:           cfg.GeoIPv1URLs,
		DBDir:          cfg.V1DBsDir,
		TimestampFile:  cfg.V1TimestampFile,
		UpdateInterval: cfg.UpdateInterval,
	})

	if cfg.MaxMindConfigured() {
		go v2.UpdateDatabases(ctx, v2.Options{
			URLs:           geoLite2Editions,
			AccountID:      cfg.MaxMindAccountID,
			LicenseKey:     cfg.MaxMindLicenseKey,
			DBDir:          cfg.V2DBsDir,
			TimestampFile:  cfg.V2TimestampFile,
			UpdateInterval: cfg.UpdateInterval,
		})
	} else {
		log.Warn("MAXMIND_ACCOUNT_ID and MAXMIND_LICENSE_KEY are required for GeoLite2 (v2) databases; those updates are disabled")
	}

	server := frontend.NewServer(&frontend.ServerConfig{DatabaseDir: cfg.DatabaseDir})
	go func() {
		<-ctx.Done()
		log.Info("Shutting down")
		// Detach from ctx before adding the deadline: ctx is already canceled —
		// that is why we are here — so inheriting it would abort every
		// in-flight download instead of letting it finish.
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			log.Errorf("Server shutdown failed: %v", err)
		}
	}()

	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("server failed to run: %w", err)
	}
	return nil
}

// healthcheck probes the running server and returns a process exit code. It
// backs the container HEALTHCHECK, so it has to fail when the server cannot
// answer rather than reporting success unconditionally.
func healthcheck() int {
	ctx, cancel := context.WithTimeout(context.Background(), healthcheckTimeout)
	defer cancel()

	url := "http://127.0.0.1:" + frontend.Port() + "/health"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck: %v\n", err)
		return 1
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "healthcheck: server reported %s\n", resp.Status)
		return 1
	}
	fmt.Fprintln(os.Stdout, "OK")
	return 0
}
