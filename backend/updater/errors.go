package updater

import (
	"errors"
	"net/http"
	"strconv"
)

// ErrNotModified reports that the server answered 304 Not Modified, meaning the
// local copy is already current.
var ErrNotModified = errors.New("not modified")

// HTTPStatusError reports an unexpected HTTP status from an upstream provider.
// It carries the status code so callers can tell a rejected credential apart
// from a transient server-side failure.
type HTTPStatusError struct {
	URL        string
	StatusCode int
	Status     string
}

func (e *HTTPStatusError) Error() string {
	status := e.Status
	if status == "" {
		status = strconv.Itoa(e.StatusCode)
	}
	return "bad status downloading " + e.URL + ": " + status
}

// IsAuthError reports whether err was caused by rejected credentials (HTTP 401
// or 403). Such failures are permanent: retrying with the same credentials can
// only produce the same answer, and repeated attempts risk being rate-limited
// or banned by the provider.
func IsAuthError(err error) bool {
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) {
		return false
	}
	return statusErr.StatusCode == http.StatusUnauthorized || statusErr.StatusCode == http.StatusForbidden
}
