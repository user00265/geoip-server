// Package frontend serves the downloaded databases over HTTP.
package frontend

import (
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	log "github.com/sirupsen/logrus"
)

const (
	// DefaultPort is the listen port used when PORT is unset.
	DefaultPort = "7502"

	// writeTimeout has to cover an entire database transfer: GeoLite2-City is
	// around 70 MB and http.Server applies WriteTimeout to the whole response,
	// so a short value hands slow clients a silently truncated file.
	writeTimeout = 10 * time.Minute
	readTimeout  = 5 * time.Second
	idleTimeout  = 120 * time.Second
)

// servableFiles maps a request path to the database it serves, relative to the
// database directory. Lookups are exact, so no part of a request ever reaches
// the filesystem: a path this map does not contain is a 404, which makes
// traversal impossible by construction.
var servableFiles = map[string]string{
	"/GeoIP.dat":             "v1/GeoIP.dat",
	"/GeoIPv6.dat":           "v1/GeoIPv6.dat",
	"/GeoIPCity.dat":         "v1/GeoIPCity.dat",
	"/GeoIPCityv6.dat":       "v1/GeoIPCityv6.dat",
	"/GeoIPASNum.dat":        "v1/GeoIPASNum.dat",
	"/GeoIPASNumv6.dat":      "v1/GeoIPASNumv6.dat",
	"/GeoIPISP.dat":          "v1/GeoIPISP.dat",
	"/GeoIPISPv6.dat":        "v1/GeoIPISPv6.dat",
	"/GeoIPOrg.dat":          "v1/GeoIPOrg.dat",
	"/GeoIPOrgv6.dat":        "v1/GeoIPOrgv6.dat",
	"/GeoLite2-ASN.mmdb":     "v2/GeoLite2-ASN.mmdb",
	"/GeoLite2-City.mmdb":    "v2/GeoLite2-City.mmdb",
	"/GeoLite2-Country.mmdb": "v2/GeoLite2-Country.mmdb",
}

// ServerConfig holds configuration for the HTTP server.
type ServerConfig struct {
	// DatabaseDir is the directory holding the v1 and v2 subdirectories.
	DatabaseDir string
}

// NewServer builds the HTTP server. Call ListenAndServe on the result to start
// serving, and Shutdown to stop it.
func NewServer(cfg *ServerConfig) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", handleHealth)
	mux.Handle("/", databaseHandler(cfg.DatabaseDir))

	addr := net.JoinHostPort("0.0.0.0", Port())
	log.Infof("Starting GeoIP Server on %s", addr)

	return &http.Server{
		Addr:         addr,
		Handler:      loggingMiddleware(mux),
		ReadTimeout:  readTimeout,
		WriteTimeout: writeTimeout,
		IdleTimeout:  idleTimeout,
	}
}

// Port returns the configured listen port.
func Port() string {
	if port := os.Getenv("PORT"); port != "" {
		return port
	}
	return DefaultPort
}

// handleHealth answers the liveness probe used by the healthcheck subcommand.
func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "OK\n")
}

// databaseHandler serves the allowlisted database files out of databaseDir.
func databaseHandler(databaseDir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		relPath, servable := servableFiles[r.URL.Path]
		if !servable {
			log.Debugf("Rejected request for unknown path %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}

		fullPath := filepath.Join(databaseDir, relPath)
		info, err := os.Stat(fullPath)
		if err != nil || info.IsDir() {
			log.Debugf("Database %s is not available yet", relPath)
			http.NotFound(w, r)
			return
		}

		// ServeFile sets Last-Modified and answers conditional requests,
		// including If-Modified-Since, from the file's modification time.
		http.ServeFile(w, r, fullPath)
	})
}

// statusRecorder captures the response status for the access log.
type statusRecorder struct {
	http.ResponseWriter

	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// ReadFrom keeps http.ServeFile's zero-copy path reachable. Wrapping a
// ResponseWriter hides its io.ReaderFrom, which would push every
// multi-megabyte download through a userspace copy loop instead.
func (r *statusRecorder) ReadFrom(src io.Reader) (int64, error) {
	if rf, ok := r.ResponseWriter.(io.ReaderFrom); ok {
		return rf.ReadFrom(src)
	}
	return io.Copy(r.ResponseWriter, src)
}

// loggingMiddleware writes one access-log line per request.
func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)
		elapsed := time.Since(start)

		logFunc := log.Infof
		switch {
		case recorder.status >= http.StatusInternalServerError:
			logFunc = log.Errorf
		case recorder.status >= http.StatusBadRequest:
			logFunc = log.Warnf
		}

		// The request path is quoted: it is attacker-controlled and reaches
		// this line percent-decoded, so an unquoted newline would let a client
		// forge log entries.
		logFunc("%s %q - %d (%s) - %s",
			r.Method,
			r.URL.Path,
			recorder.status,
			formatDuration(elapsed),
			remoteIP(r),
		)
	})
}

// formatDuration renders d with a unit that keeps the number readable.
func formatDuration(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return strconv.FormatInt(d.Nanoseconds(), 10) + "ns"
	case d < time.Second:
		return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
	default:
		return strconv.FormatFloat(d.Seconds(), 'f', 3, 64) + "s"
	}
}

// remoteIP returns the client address without its port.
func remoteIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
