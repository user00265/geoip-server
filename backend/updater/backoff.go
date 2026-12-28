package updater

import (
	"math"
	"math/rand/v2"
	"time"
)

// Predefined backoff schedules. Both are deliberately slow: every target of a
// given updater lives on a single upstream host, so a tight retry loop reads as
// abuse and risks a rate limit or an IP ban.
var (
	// TransientBackoff paces retries after network errors, timeouts and 5xx
	// responses. Base delays: 30s, 1m, 2m, 4m, 8m, 16m, 32m, then 1h.
	TransientBackoff = Backoff{Initial: 30 * time.Second, Factor: 2, Max: time.Hour}

	// AuthBackoff paces retries after rejected credentials. Base delays: 1h,
	// 2h, 4h, 8h, 16h, then 24h.
	AuthBackoff = Backoff{Initial: time.Hour, Factor: 2, Max: 24 * time.Hour}
)

// Backoff computes exponentially growing, jittered retry delays.
//
// The zero value is not usable; use TransientBackoff or AuthBackoff, or set
// Initial, Factor and Max explicitly.
type Backoff struct {
	// Initial is the base delay after the first failure.
	Initial time.Duration
	// Factor multiplies the base delay after each additional failure.
	Factor float64
	// Max caps the base delay. Zero means uncapped.
	Max time.Duration

	// randFloat returns a value in [0,1). Tests inject a deterministic source;
	// nil uses math/rand/v2.
	randFloat func() float64
}

// Delay returns how long to wait before the next attempt, given the number of
// consecutive failures so far (1 after the first failure). Values below 1 are
// treated as 1.
//
// The result carries "equal jitter": it is drawn from [base/2, base) where base
// is the capped exponential delay. The floor keeps retries from bunching up
// right after a failure, and the random half decorrelates instances that
// restarted together.
func (b Backoff) Delay(failures int) time.Duration {
	failures = max(failures, 1)

	base := float64(b.Initial) * math.Pow(b.Factor, float64(failures-1))
	if b.Max > 0 && (math.IsNaN(base) || base > float64(b.Max)) {
		base = float64(b.Max)
	}

	half := base / 2
	return time.Duration(half + b.random()*half)
}

func (b Backoff) random() float64 {
	if b.randFloat != nil {
		return b.randFloat()
	}
	return rand.Float64() //nolint:gosec // G404: jitter only needs spread, not unpredictability
}
