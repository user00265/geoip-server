package updater

import (
	"testing"
	"time"
)

func noJitter() float64  { return 0 }
func maxJitter() float64 { return 0.999999 }

func TestBackoffDelayGrowsAndCaps(t *testing.T) {
	b := TransientBackoff
	b.randFloat = noJitter

	// With no jitter the delay is exactly half the base, so these values also
	// document the base schedule: 30s, 1m, 2m ... 1h.
	want := []time.Duration{
		15 * time.Second,
		30 * time.Second,
		1 * time.Minute,
		2 * time.Minute,
		4 * time.Minute,
		8 * time.Minute,
		16 * time.Minute,
		30 * time.Minute, // base would be 64m, capped to 1h
		30 * time.Minute,
		30 * time.Minute,
	}
	for i, w := range want {
		if got := b.Delay(i + 1); got != w {
			t.Errorf("Delay(%d) = %s, want %s", i+1, got, w)
		}
	}
}

func TestBackoffDelayStaysWithinJitterWindow(t *testing.T) {
	b := TransientBackoff
	b.randFloat = maxJitter

	for attempt := 1; attempt <= 10; attempt++ {
		got := b.Delay(attempt)

		lower := TransientBackoff // no jitter is the floor
		lower.randFloat = noJitter
		floor := lower.Delay(attempt)

		if got < floor {
			t.Errorf("Delay(%d) = %s, want >= %s", attempt, got, floor)
		}
		if got >= 2*floor {
			t.Errorf("Delay(%d) = %s, want < %s (base)", attempt, got, 2*floor)
		}
	}
}

func TestBackoffDelayClampsNonPositiveAttempts(t *testing.T) {
	b := TransientBackoff
	b.randFloat = noJitter

	first := b.Delay(1)
	for _, attempt := range []int{0, -1, -1000} {
		if got := b.Delay(attempt); got != first {
			t.Errorf("Delay(%d) = %s, want %s", attempt, got, first)
		}
	}
}

func TestBackoffDelayNeverExceedsMax(t *testing.T) {
	b := AuthBackoff
	b.randFloat = maxJitter

	// A huge attempt count overflows the exponential to +Inf; the cap must
	// still hold rather than producing a nonsensical duration.
	for _, attempt := range []int{6, 50, 5000} {
		if got := b.Delay(attempt); got > AuthBackoff.Max {
			t.Errorf("Delay(%d) = %s, want <= %s", attempt, got, AuthBackoff.Max)
		}
	}
}
