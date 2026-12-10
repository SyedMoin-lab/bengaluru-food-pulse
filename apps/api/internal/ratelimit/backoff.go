package ratelimit

import (
	"math/rand/v2"
	"time"

	"github.com/cenkalti/backoff/v5"
)

// StepBackOff is a backoff.BackOff that walks a fixed list of steps (for
// Arctic Shift: 30s, 2m, 8m), adding up to Jitter (a fraction, e.g. 0.2) on
// top of each step so retries never come back earlier than the nominal step.
// After the last step it keeps returning the last step.
type StepBackOff struct {
	Steps  []time.Duration
	Jitter float64
	Rand   func() float64 // optional; math/rand/v2 by default

	i int
}

var _ backoff.BackOff = (*StepBackOff)(nil)

func (b *StepBackOff) Reset() { b.i = 0 }

func (b *StepBackOff) NextBackOff() time.Duration {
	if len(b.Steps) == 0 {
		return backoff.Stop
	}
	idx := min(b.i, len(b.Steps)-1)
	b.i++
	d := b.Steps[idx]
	if b.Jitter > 0 {
		r := rand.Float64
		if b.Rand != nil {
			r = b.Rand
		}
		d += time.Duration(float64(d) * b.Jitter * r())
	}
	return d
}

// NewExponential returns the cenkalti exponential backoff used for YouTube
// and Instagram transient errors: about 5s, 20s, 80s (±50%), capped at 2m.
func NewExponential() backoff.BackOff {
	b := backoff.NewExponentialBackOff()
	b.InitialInterval = 5 * time.Second
	b.Multiplier = 4
	b.RandomizationFactor = 0.5
	b.MaxInterval = 2 * time.Minute
	b.Reset()
	return b
}
