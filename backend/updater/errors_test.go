package updater

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestIsAuthError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"unauthorized", &HTTPStatusError{StatusCode: 401, Status: "401 Unauthorized"}, true},
		{"forbidden", &HTTPStatusError{StatusCode: 403, Status: "403 Forbidden"}, true},
		{"wrapped unauthorized", fmt.Errorf("fetching city: %w", &HTTPStatusError{StatusCode: 401}), true},
		{"service unavailable", &HTTPStatusError{StatusCode: 503}, false},
		{"not found", &HTTPStatusError{StatusCode: 404}, false},
		{"plain error", errors.New("connection reset"), false},
		{"deadline exceeded", context.DeadlineExceeded, false},
		{"not modified", ErrNotModified, false},
		{"nil", nil, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsAuthError(tt.err); got != tt.want {
				t.Errorf("IsAuthError(%v) = %t, want %t", tt.err, got, tt.want)
			}
		})
	}
}

func TestHTTPStatusErrorMessage(t *testing.T) {
	err := &HTTPStatusError{URL: "https://example.test/db", StatusCode: 401, Status: "401 Unauthorized"}
	want := "bad status downloading https://example.test/db: 401 Unauthorized"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}

	// A response with no status text still has to name the code.
	bare := &HTTPStatusError{URL: "https://example.test/db", StatusCode: 500}
	if got, want := bare.Error(), "bad status downloading https://example.test/db: 500"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}
