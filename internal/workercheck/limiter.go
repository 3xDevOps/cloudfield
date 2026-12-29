package workercheck

import (
	"fmt"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// Rates are one team's limits on what its controller may ask of a worker.
type Rates struct {
	// CallsPerSecond refills a bucket of CallBurst calls.
	CallsPerSecond float64
	CallBurst      float64
	// Streams is how many streams may be open at once.
	Streams int
	// StagedBytesPerSecond refills a bucket of StagedBurst bytes.
	StagedBytesPerSecond float64
	StagedBurst          float64
}

type bucket struct {
	tokens float64
	at     time.Time
}

// take refills b to now and takes n tokens if it holds them.
func (b *bucket) take(n, rate, burst float64, now time.Time) bool {
	if b.at.IsZero() {
		b.tokens = burst
	} else if d := now.Sub(b.at); d > 0 {
		b.tokens = min(burst, b.tokens+d.Seconds()*rate)
	}
	b.at = now
	if n > b.tokens {
		return false
	}
	b.tokens -= n
	return true
}

type teamUse struct {
	calls, staged bucket
	streams       int
}

// Limiter holds every team to Rates. Each team has buckets of its own, so
// what one team spends is never taken from another.
type Limiter struct {
	rates Rates

	mu    sync.Mutex
	teams map[teamkey.Key]*teamUse
}

func NewLimiter(r Rates) (*Limiter, error) {
	if r.CallsPerSecond <= 0 || r.CallBurst < 1 || r.Streams < 1 || r.StagedBytesPerSecond <= 0 || r.StagedBurst < 1 {
		return nil, fmt.Errorf("workercheck: rates %+v leave a team nothing", r)
	}
	return &Limiter{rates: r, teams: map[teamkey.Key]*teamUse{}}, nil
}

func (l *Limiter) use(team teamkey.Key) *teamUse {
	u, ok := l.teams[team]
	if !ok {
		u = &teamUse{}
		l.teams[team] = u
	}
	return u
}

// Call reports whether team may make one more call now.
func (l *Limiter) Call(team teamkey.Key, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.use(team).calls.take(1, l.rates.CallsPerSecond, l.rates.CallBurst, now)
}

// Stage reports whether team may stage n more bytes now. A piece larger
// than StagedBurst never fits: the caller splits it.
func (l *Limiter) Stage(team teamkey.Key, n int64, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return n >= 0 && l.use(team).staged.take(float64(n), l.rates.StagedBytesPerSecond, l.rates.StagedBurst, now)
}

// OpenStream reports whether team may open one more stream. The caller
// calls closed when the stream ends.
func (l *Limiter) OpenStream(team teamkey.Key) (closed func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.use(team)
	if u.streams >= l.rates.Streams {
		return nil, false
	}
	u.streams++
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		u.streams--
	}), true
}

// Forget drops team's buckets when its last link closes. A team with a
// stream still open is kept.
func (l *Limiter) Forget(team teamkey.Key) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if u, ok := l.teams[team]; ok && u.streams == 0 {
		delete(l.teams, team)
	}
}
