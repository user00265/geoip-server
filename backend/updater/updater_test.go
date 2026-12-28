package updater

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	log "github.com/sirupsen/logrus"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	os.Exit(m.Run())
}

// call records one invocation of the fake download function.
type call struct {
	name  string
	since time.Time
	at    time.Time
}

// fastBackoff keeps the schedule short and deterministic. Under synctest the
// waits cost no real time, but a jitter-free schedule makes assertions exact.
func fastBackoff() Backoff {
	return Backoff{Initial: time.Minute, Factor: 2, Max: time.Hour, randFloat: noJitter}
}

func newTestRunner(t *testing.T, targets []Target, download DownloadFunc) *Runner {
	t.Helper()
	return &Runner{
		Name:          "test",
		Targets:       targets,
		Download:      download,
		TimestampFile: filepath.Join(t.TempDir(), "timestamp.txt"),
		Transient:     fastBackoff(),
		Auth:          fastBackoff(),
	}
}

func TestRunnerRetriesOnlyFailedTargetsAndForcesFullDownload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls []call
		published := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		alreadyHave := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

		failuresLeft := 1
		r := newTestRunner(t,
			[]Target{{URL: "https://example.test/a", Name: "a"}, {URL: "https://example.test/b", Name: "b"}},
			func(_ context.Context, target Target, since time.Time) (bool, time.Time, error) {
				calls = append(calls, call{name: target.Name, since: since})
				if target.Name == "b" && failuresLeft > 0 {
					failuresLeft--
					return false, time.Time{}, errors.New("upstream unavailable")
				}
				return true, published, nil
			},
		)
		if err := WriteTimestamp(r.TimestampFile, alreadyHave); err != nil {
			t.Fatalf("seeding timestamp: %v", err)
		}

		r.Run(t.Context())

		if len(calls) != 3 {
			t.Fatalf("got %d download attempts, want 3: %+v", len(calls), calls)
		}
		// The first pass asks conditionally, using the timestamp on disk.
		for _, c := range calls[:2] {
			if !c.since.Equal(alreadyHave) {
				t.Errorf("first pass for %s used since=%s, want %s", c.name, c.since, alreadyHave)
			}
		}
		// The retry pass covers only the failed target, and must not send a
		// condition: the shared timestamp advanced when "a" succeeded, so a
		// conditional request would be answered 304 and leave "b" missing.
		if calls[2].name != "b" {
			t.Errorf("retried %s, want only the failed target b", calls[2].name)
		}
		if !calls[2].since.IsZero() {
			t.Errorf("retry used since=%s, want an unconditional request", calls[2].since)
		}
	})
}

func TestRunnerStopsAfterRepeatedAuthFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		r := newTestRunner(t,
			[]Target{{URL: "https://example.test/db", Name: "db"}},
			func(_ context.Context, _ Target, _ time.Time) (bool, time.Time, error) {
				attempts++
				return false, time.Time{}, &HTTPStatusError{StatusCode: 401, Status: "401 Unauthorized"}
			},
		)
		r.AuthMaxAttempts = 3
		// Periodic refresh is on, so returning at all proves the runner gave
		// up rather than retrying a dead credential forever.
		r.UpdateInterval = time.Hour

		r.Run(t.Context())

		if attempts != 3 {
			t.Errorf("made %d attempts, want exactly AuthMaxAttempts (3)", attempts)
		}
	})
}

func TestRunnerLongBackoffPolicyKeepsRetryingAuthFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		attempts := 0
		r := newTestRunner(t,
			[]Target{{URL: "https://example.test/db", Name: "db"}},
			func(_ context.Context, _ Target, _ time.Time) (bool, time.Time, error) {
				attempts++
				if attempts == 6 {
					cancel()
				}
				return false, time.Time{}, &HTTPStatusError{StatusCode: 403, Status: "403 Forbidden"}
			},
		)
		r.AuthPolicy = AuthPolicyLongBackoff
		r.AuthMaxAttempts = 3

		r.Run(ctx)

		if attempts != 6 {
			t.Errorf("made %d attempts, want 6: the long-backoff policy must ignore AuthMaxAttempts", attempts)
		}
	})
}

func TestRunnerRefreshesOnIntervalWithFreshTimestamp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		const interval = 24 * time.Hour
		published := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)

		var calls []call
		r := newTestRunner(t,
			[]Target{{URL: "https://example.test/db", Name: "db"}},
			func(_ context.Context, target Target, since time.Time) (bool, time.Time, error) {
				calls = append(calls, call{name: target.Name, since: since, at: time.Now()})
				if len(calls) == 3 {
					cancel()
				}
				return true, published, nil
			},
		)
		r.UpdateInterval = interval

		r.Run(ctx)

		if len(calls) != 3 {
			t.Fatalf("got %d passes, want 3", len(calls))
		}
		if gap := calls[1].at.Sub(calls[0].at); gap != interval {
			t.Errorf("second pass ran %s after the first, want %s", gap, interval)
		}
		// Later passes must see the timestamp the first pass recorded, not the
		// value captured when the runner started.
		if !calls[1].since.Equal(published) {
			t.Errorf("refresh pass used since=%s, want the freshly published %s", calls[1].since, published)
		}
	})
}

func TestRunnerReturnsAfterSuccessWhenRefreshDisabled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		r := newTestRunner(t,
			[]Target{{URL: "https://example.test/db", Name: "db"}},
			func(_ context.Context, _ Target, _ time.Time) (bool, time.Time, error) {
				attempts++
				return true, time.Now(), nil
			},
		)
		r.UpdateInterval = 0

		r.Run(t.Context())

		if attempts != 1 {
			t.Errorf("made %d attempts, want 1", attempts)
		}
	})
}

func TestRunnerStopsPromptlyWhenContextIsCanceledDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		r := newTestRunner(t,
			[]Target{{URL: "https://example.test/db", Name: "db"}},
			func(_ context.Context, _ Target, _ time.Time) (bool, time.Time, error) {
				return false, time.Time{}, errors.New("upstream unavailable")
			},
		)
		r.UpdateInterval = time.Hour

		start := time.Now()
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.Run(ctx)
		}()

		// The runner is now parked in its retry backoff, which is far longer
		// than this wait.
		time.Sleep(100 * time.Millisecond)
		cancel()
		<-done

		if elapsed := time.Since(start); elapsed != 100*time.Millisecond {
			t.Errorf("runner returned after %s, want it to abandon the backoff at 100ms", elapsed)
		}
	})
}
