// Package updater keeps a set of downloadable databases current.
//
// Each updater is an actor: a Runner owns all of its mutable state and is
// driven by exactly one goroutine, so there is no shared state to race over.
// The Runner decides when to retry a failed download, backing off
// exponentially, and distinguishes rejected credentials — which no amount of
// retrying can fix — from transient failures.
package updater

import (
	"context"
	"time"

	log "github.com/sirupsen/logrus"
)

// DefaultAuthMaxAttempts is how many consecutive credential failures an updater
// tolerates under AuthPolicyStop before abandoning updates. With AuthBackoff
// that spans roughly 15 hours of increasingly spaced attempts.
const DefaultAuthMaxAttempts = 5

// AuthPolicy selects what an updater does when a provider rejects its
// credentials.
type AuthPolicy int

const (
	// AuthPolicyStop abandons updates after AuthMaxAttempts consecutive
	// credential failures. This is the zero value, and the right default here:
	// credentials come from the environment, so a corrected key cannot reach a
	// running process anyway, and continuing to try invites a ban.
	AuthPolicyStop AuthPolicy = iota

	// AuthPolicyLongBackoff retries indefinitely on the Auth schedule, which
	// tops out at one attempt per day. Use it when the provider is expected to
	// heal on its own.
	AuthPolicyLongBackoff
)

// Target is one downloadable database.
type Target struct {
	// URL is where the database is fetched from.
	URL string
	// Name is the file the download produces, used for logging and as the
	// name written into the database directory.
	Name string
}

// DownloadFunc fetches one target, skipping the transfer when the provider
// reports nothing newer than lastUpdate. A zero lastUpdate forces an
// unconditional download. It reports whether new data was written, and the
// modification time the provider gave for it.
type DownloadFunc func(ctx context.Context, t Target, lastUpdate time.Time) (updated bool, modTime time.Time, err error)

// Runner keeps one set of targets up to date on a single upstream host.
//
// Only Name, Targets, Download and TimestampFile are required; the backoff and
// authentication fields fall back to package defaults.
type Runner struct {
	// Name identifies this updater in log lines, e.g. "v1".
	Name string
	// Targets is the full set of databases to keep current.
	Targets []Target
	// Download fetches a single target.
	Download DownloadFunc
	// TimestampFile records when the newest database was published upstream.
	TimestampFile string

	// UpdateInterval is how long to wait between successful passes. Zero or
	// less makes Run return after the first fully successful pass instead of
	// refreshing periodically.
	UpdateInterval time.Duration

	// Transient paces retries after recoverable failures; zero uses
	// TransientBackoff.
	Transient Backoff
	// Auth paces retries after credential failures; zero uses AuthBackoff.
	Auth Backoff
	// AuthPolicy selects the response to rejected credentials.
	AuthPolicy AuthPolicy
	// AuthMaxAttempts bounds AuthPolicyStop; zero uses DefaultAuthMaxAttempts.
	AuthMaxAttempts int
	// AuthHint is appended to credential-failure logs to tell the operator
	// which settings to check.
	AuthHint string
}

// Run keeps the targets up to date until ctx is canceled, until a fully
// successful pass completes with periodic refresh disabled, or until repeated
// credential failures make further attempts pointless.
//
// It blocks, and owns every piece of state it touches: call it in its own
// goroutine and communicate with it by canceling ctx.
func (r *Runner) Run(ctx context.Context) {
	s := r.schedule()

	lastUpdate := ReadTimestamp(r.TimestampFile)
	pending := r.Targets
	var failedPasses, authPasses int

	for {
		// Retry passes deliberately drop If-Modified-Since. One timestamp
		// covers every target, so a target that failed while a sibling
		// succeeded would be answered 304 against the sibling's newer
		// timestamp and stay stale or missing indefinitely.
		since := lastUpdate
		if failedPasses > 0 {
			since = time.Time{}
		}

		attempted := len(pending)
		result := r.pass(ctx, pending, since)
		lastUpdate = r.publish(result, lastUpdate)

		switch {
		case ctx.Err() != nil:
			log.Infof("%s: updater stopped", r.Name)
			return

		case len(result.failed) == 0:
			failedPasses, authPasses = 0, 0
			pending = r.Targets
			if r.UpdateInterval <= 0 {
				log.Infof("%s: all databases are up to date; periodic refresh is disabled", r.Name)
				return
			}
			log.Infof("%s: all databases are up to date; next check in %s", r.Name, r.UpdateInterval)
			if !r.wait(ctx, r.UpdateInterval) {
				return
			}

		case result.sawAuth:
			pending, failedPasses, authPasses = result.failed, failedPasses+1, authPasses+1
			delay, keepTrying := s.authDelay(r.Name, authPasses)
			if !keepTrying {
				return
			}
			if !r.wait(ctx, delay) {
				return
			}

		default:
			pending, failedPasses, authPasses = result.failed, failedPasses+1, 0
			delay := s.transient.Delay(failedPasses)
			log.Warnf("%s: %d of %d downloads failed (attempt %d); retrying in %s",
				r.Name, len(result.failed), attempted, failedPasses, delay.Round(time.Second))
			if !r.wait(ctx, delay) {
				return
			}
		}
	}
}

// passResult summarizes one attempt at every pending target.
type passResult struct {
	failed  []Target
	sawAuth bool
	updated bool
	newest  time.Time
}

// pass attempts each target once, collecting the ones that need retrying.
func (r *Runner) pass(ctx context.Context, targets []Target, since time.Time) passResult {
	var result passResult
	for _, t := range targets {
		if ctx.Err() != nil {
			result.failed = append(result.failed, t)
			continue
		}

		updated, modTime, err := r.Download(ctx, t, since)
		switch {
		case IsAuthError(err):
			result.sawAuth = true
			result.failed = append(result.failed, t)
			log.Errorf("%s: authentication failed for %s: %v%s", r.Name, t.Name, err, r.hint())

		case err != nil:
			result.failed = append(result.failed, t)
			log.Warnf("%s: download failed for %s: %v", r.Name, t.Name, err)

		case updated:
			result.updated = true
			if modTime.After(result.newest) {
				result.newest = modTime
			}
			log.Infof("Updated %s", t.Name)

		default:
			log.Debugf("%s: %s is already up to date", r.Name, t.Name)
		}
	}
	return result
}

// publish records the newest upstream modification time seen in a pass and
// returns the high-water mark the next pass should send as If-Modified-Since.
func (r *Runner) publish(result passResult, lastUpdate time.Time) time.Time {
	if !result.updated || result.newest.IsZero() {
		return lastUpdate
	}
	if err := WriteTimestamp(r.TimestampFile, result.newest); err != nil {
		log.Errorf("%s: failed to write %s: %v", r.Name, r.TimestampFile, err)
	}
	if result.newest.After(lastUpdate) {
		return result.newest
	}
	return lastUpdate
}

// wait sleeps for d, reporting whether the updater should keep running.
func (r *Runner) wait(ctx context.Context, d time.Duration) bool {
	if sleepCtx(ctx, d) {
		return true
	}
	log.Infof("%s: updater stopped", r.Name)
	return false
}

func (r *Runner) hint() string {
	if r.AuthHint == "" {
		return ""
	}
	return " (" + r.AuthHint + ")"
}

// schedule is a Runner's retry configuration with defaults filled in.
type schedule struct {
	transient       Backoff
	auth            Backoff
	policy          AuthPolicy
	maxAuthAttempts int
}

func (r *Runner) schedule() schedule {
	s := schedule{
		transient:       r.Transient,
		auth:            r.Auth,
		policy:          r.AuthPolicy,
		maxAuthAttempts: r.AuthMaxAttempts,
	}
	if s.transient.Initial <= 0 {
		s.transient = TransientBackoff
	}
	if s.auth.Initial <= 0 {
		s.auth = AuthBackoff
	}
	if s.maxAuthAttempts <= 0 {
		s.maxAuthAttempts = DefaultAuthMaxAttempts
	}
	return s
}

// authDelay reports how long to wait after credentials were rejected, and
// whether retrying is worth doing at all.
func (s schedule) authDelay(name string, attempt int) (time.Duration, bool) {
	if s.policy == AuthPolicyStop && attempt >= s.maxAuthAttempts {
		log.Errorf("%s: giving up after %d consecutive authentication failures; database updates are disabled until restart", name, attempt)
		return 0, false
	}
	delay := s.auth.Delay(attempt)
	log.Errorf("%s: credentials are still being rejected (attempt %d); next retry in %s", name, attempt, delay.Round(time.Second))
	return delay, true
}

// sleepCtx waits for d, reporting whether the full wait elapsed rather than
// ctx being canceled.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
