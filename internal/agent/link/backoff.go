package link

import (
	"math/rand/v2"
	"time"
)

// backoff produces reconnect delays that double from min to max, with jitter
// so many agents do not reconnect in lockstep after a broker restart.
type backoff struct {
	min, max time.Duration
	cur      time.Duration
}

// next returns a delay in [cur/2, cur], where cur doubles on every call.
func (b *backoff) next() time.Duration {
	if b.cur == 0 {
		b.cur = b.min
	} else {
		b.cur *= 2
	}
	if b.cur > b.max {
		b.cur = b.max
	}
	half := b.cur / 2
	return half + rand.N(b.cur-half+1)
}

func (b *backoff) reset() { b.cur = 0 }
