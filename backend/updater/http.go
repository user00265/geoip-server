package updater

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/user00265/geoip-server/version"
)

// BasicAuth carries HTTP Basic credentials for providers that require them.
type BasicAuth struct {
	Username string
	Password string
}

// ConditionalGet issues a GET for url, identifying this server by User-Agent,
// applying creds when non-nil, and asking for the body only if it changed since
// lastUpdate (when lastUpdate is non-zero).
//
// It returns ErrNotModified when the server answers 304, and *HTTPStatusError
// for any other non-200 status so callers can tell rejected credentials from
// transient failures. On success the caller owns the response body and must
// close it.
func ConditionalGet(ctx context.Context, client *http.Client, url string, lastUpdate time.Time, creds *BasicAuth) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request for %s: %w", url, err)
	}
	req.Header.Set("User-Agent", version.UserAgent())
	if creds != nil && creds.Username != "" && creds.Password != "" {
		req.SetBasicAuth(creds.Username, creds.Password)
	}
	if !lastUpdate.IsZero() {
		req.Header.Set("If-Modified-Since", lastUpdate.UTC().Format(http.TimeFormat))
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to download %s: %w", url, err)
	}

	switch {
	case resp.StatusCode == http.StatusNotModified:
		resp.Body.Close()
		return nil, ErrNotModified
	case resp.StatusCode != http.StatusOK:
		resp.Body.Close()
		return nil, &HTTPStatusError{URL: url, StatusCode: resp.StatusCode, Status: resp.Status}
	}
	return resp, nil
}

// ModTime returns the response's Last-Modified time, falling back to now when
// the header is absent or unparsable.
func ModTime(resp *http.Response) time.Time {
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		if t, err := http.ParseTime(lm); err == nil {
			return t.UTC()
		}
	}
	return time.Now().UTC()
}
