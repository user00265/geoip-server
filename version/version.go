// Package version holds build metadata stamped in at link time.
package version

// Build metadata, overridden via -ldflags -X at build time. Keep these in one
// package so every caller sees the linked values; local copies in other
// packages silently shadow them with their defaults.
var (
	BuildVersion = "dev"
	GitCommit    = "none"
)

// UserAgent returns the User-Agent this server identifies itself with when
// fetching databases from upstream providers.
func UserAgent() string {
	return "geoip-server/" + BuildVersion + "-" + GitCommit + " (+https://github.com/user00265/geoip-server)"
}
