// Package backend holds the server's configuration.
package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

const (
	// DefaultUpdateInterval is how often databases are refreshed, in seconds.
	DefaultUpdateInterval = 86400 // 24 hours
	// DefaultDatabaseDir is where databases are stored when DATABASE_DIR is unset.
	DefaultDatabaseDir = "db"
	// DefaultGeoIPv1URLs lists the legacy databases downloaded by default.
	DefaultGeoIPv1URLs = "https://mailfud.org/geoip-legacy/GeoIP.dat.gz,https://mailfud.org/geoip-legacy/GeoIPv6.dat.gz,https://mailfud.org/geoip-legacy/GeoIPCity.dat.gz,https://mailfud.org/geoip-legacy/GeoIPCityv6.dat.gz,https://mailfud.org/geoip-legacy/GeoIPASNum.dat.gz,https://mailfud.org/geoip-legacy/GeoIPASNumv6.dat.gz,https://mailfud.org/geoip-legacy/GeoIPISP.dat.gz,https://mailfud.org/geoip-legacy/GeoIPISPv6.dat.gz,https://mailfud.org/geoip-legacy/GeoIPOrg.dat.gz,https://mailfud.org/geoip-legacy/GeoIPOrgv6.dat.gz"
)

// Config holds the application configuration.
type Config struct {
	// UpdateInterval is how long the updaters wait between successful passes.
	UpdateInterval time.Duration
	// GeoIPv1URLs are the legacy databases to download.
	GeoIPv1URLs []string
	// MaxMindAccountID and MaxMindLicenseKey authenticate to MaxMind.
	MaxMindAccountID  string
	MaxMindLicenseKey string
	// DatabaseDir is the root holding the v1 and v2 subdirectories.
	DatabaseDir string
	// V1DBsDir and V2DBsDir are where each generation's databases are written.
	V1DBsDir string
	V2DBsDir string
	// V1TimestampFile and V2TimestampFile track upstream publication times.
	V1TimestampFile string
	V2TimestampFile string
}

// LoadConfig loads configuration from environment variables and creates the
// database directories.
func LoadConfig() (*Config, error) {
	dbDir := DefaultDatabaseDir
	if envDir := strings.TrimSpace(os.Getenv("DATABASE_DIR")); envDir != "" {
		dbDir = envDir
	}

	cfg := &Config{
		UpdateInterval:    updateInterval(),
		GeoIPv1URLs:       geoIPv1URLs(),
		MaxMindAccountID:  os.Getenv("MAXMIND_ACCOUNT_ID"),
		MaxMindLicenseKey: os.Getenv("MAXMIND_LICENSE_KEY"),
		DatabaseDir:       dbDir,
		V1DBsDir:          filepath.Join(dbDir, "v1"),
		V2DBsDir:          filepath.Join(dbDir, "v2"),
		V1TimestampFile:   filepath.Join(dbDir, "v1.txt"),
		V2TimestampFile:   filepath.Join(dbDir, "v2.txt"),
	}

	for _, dir := range []string{cfg.V1DBsDir, cfg.V2DBsDir} {
		// security: the path derives from DATABASE_DIR, which is part of the
		// trusted configuration surface — anyone who can set the environment
		// already controls where this process reads and writes.
		if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G703: operator-supplied configuration, not request input
			return nil, fmt.Errorf("failed to create database directory %s: %w", dir, err)
		}
	}
	return cfg, nil
}

// MaxMindConfigured reports whether credentials for the v2 databases are set.
func (c *Config) MaxMindConfigured() bool {
	return c.MaxMindAccountID != "" && c.MaxMindLicenseKey != ""
}

// updateInterval reads UPDATE_INTERVAL, falling back to the default when it is
// unset or unusable.
func updateInterval() time.Duration {
	seconds := DefaultUpdateInterval
	if env := os.Getenv("UPDATE_INTERVAL"); env != "" {
		parsed, err := strconv.Atoi(env)
		if err != nil || parsed <= 0 {
			log.Warnf("Invalid UPDATE_INTERVAL %q; using the default of %d seconds", env, DefaultUpdateInterval)
		} else {
			seconds = parsed
		}
	}
	return time.Duration(seconds) * time.Second
}

// geoIPv1URLs reads GEOIPV1_URLS, falling back to the default list.
func geoIPv1URLs() []string {
	if urls := splitAndTrim(os.Getenv("GEOIPV1_URLS"), ","); len(urls) > 0 {
		return urls
	}
	return splitAndTrim(DefaultGeoIPv1URLs, ",")
}

// splitAndTrim splits s on sep, trimming each part and dropping empty ones.
func splitAndTrim(s, sep string) []string {
	parts := strings.Split(s, sep)
	result := make([]string, 0, len(parts))
	for _, item := range parts {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}
