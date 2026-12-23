package runtime

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"
)

type stepsKey struct{}

// steps is how long each step of one launch or wake took, in order.
type steps struct {
	mu    sync.Mutex
	began time.Time
	last  time.Time
	attrs []any
}

type partsKey struct{}

// parts is how long each part of one or more steps took, in order.
type parts struct {
	mu    sync.Mutex
	last  time.Time
	attrs []any
}

// WithSteps returns a context that times the steps of one launch or wake:
// Step ends a step, LogSteps writes them all as one log line. A context that
// already times steps is returned as it is, so the outermost caller decides
// where the first step begins.
func WithSteps(ctx context.Context) context.Context {
	if ctx.Value(stepsKey{}) != nil {
		return ctx
	}
	now := time.Now()
	return context.WithValue(ctx, stepsKey{}, &steps{began: now, last: now})
}

type observerKey struct{}

// WithStepObserver returns a context in which every step calls observe with
// its name as it ends, whether or not the context times steps.
func WithStepObserver(ctx context.Context, observe func(name string)) context.Context {
	return context.WithValue(ctx, observerKey{}, observe)
}

type setupEndKey struct{}

// WithSetupEnd returns a context in which a container's setup script calls
// end once it succeeded, before the main command starts. An error of end
// fails the start. A VM's helper does its own.
func WithSetupEnd(ctx context.Context, end func(context.Context) error) context.Context {
	return context.WithValue(ctx, setupEndKey{}, end)
}

type ignoredMovedKey struct{}

// WithIgnoredMoved returns a context in which the start of a VM tells moved
// where the ignored files a setup script displaced are now, in words.
func WithIgnoredMoved(ctx context.Context, moved func([]string)) context.Context {
	return context.WithValue(ctx, ignoredMovedKey{}, moved)
}

// IgnoredMoved is the function of WithIgnoredMoved, or nil.
func IgnoredMoved(ctx context.Context) func([]string) {
	moved, _ := ctx.Value(ignoredMovedKey{}).(func([]string))
	return moved
}

// Step records name as everything done since the step before it ended. It
// records nothing in a context WithSteps did not make.
func Step(ctx context.Context, name string) {
	StepAt(ctx, name, time.Now())
}

// StepAt is Step for a step that ended at a time learned afterwards, such
// as from a file's modification time. A time before the last step's end
// records nothing.
func StepAt(ctx context.Context, name string, at time.Time) {
	if observe, _ := ctx.Value(observerKey{}).(func(string)); observe != nil {
		observe(name)
	}
	s, _ := ctx.Value(stepsKey{}).(*steps)
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if at.Before(s.last) {
		return
	}
	s.attrs = append(s.attrs, name+"_ms", milliseconds(at.Sub(s.last)))
	s.last = at
}

// Within records name as d of a step already recorded, after the steps so
// far. It ends no step: the next one still covers everything since the last.
func Within(ctx context.Context, name string, d time.Duration) {
	s, _ := ctx.Value(stepsKey{}).(*steps)
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attrs = append(s.attrs, name+"_ms", milliseconds(d))
}

// WithParts returns a context that times the parts of the steps that end
// after it, on its own: a goroutine that runs beside the steps of the
// context it was given records its parts on none of that context's lines.
func WithParts(ctx context.Context) context.Context {
	return context.WithValue(ctx, partsKey{}, &parts{last: time.Now()})
}

// WithPartsBeside returns a context that times the parts of work running
// beside ctx's steps: each part covers everything since the part before it,
// whatever step ends meanwhile. JoinParts puts them on the line they belong
// on.
func WithPartsBeside(ctx context.Context) context.Context {
	return WithParts(context.WithValue(ctx, stepsKey{}, (*steps)(nil)))
}

// JoinParts appends the parts timed in beside to ctx's own.
func JoinParts(ctx, beside context.Context) {
	p, _ := ctx.Value(partsKey{}).(*parts)
	b, _ := beside.Value(partsKey{}).(*parts)
	if p == nil || b == nil {
		return
	}
	b.mu.Lock()
	attrs := slices.Clone(b.attrs)
	b.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.attrs = append(p.attrs, attrs...)
}

// Part records name as everything done since the later of the last step's
// end and the part before it, followed by args. The step it is part of
// keeps its own time. It does nothing in a context WithParts did not make.
func Part(ctx context.Context, name string, args ...any) {
	p, _ := ctx.Value(partsKey{}).(*parts)
	if p == nil {
		return
	}
	now := time.Now()
	var step time.Time
	if s, _ := ctx.Value(stepsKey{}).(*steps); s != nil {
		s.mu.Lock()
		step = s.last
		s.mu.Unlock()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	from := p.last
	if step.After(from) {
		from = step
	}
	p.attrs = append(append(p.attrs, name+"_ms", milliseconds(now.Sub(from))), args...)
	p.last = now
}

// LogSteps writes one log line with msg, args, the time since WithSteps as
// total_ms, every step as <name>_ms in the order they ended, and then every
// part. Time after the last step is in the total only.
func LogSteps(ctx context.Context, msg string, args ...any) {
	LogStepsAt(ctx, slog.LevelInfo, msg, args...)
}

// LogStepsAt is LogSteps at level.
func LogStepsAt(ctx context.Context, level slog.Level, msg string, args ...any) {
	s, _ := ctx.Value(stepsKey{}).(*steps)
	if s == nil {
		return
	}
	s.mu.Lock()
	args = append(append(args, "total_ms", milliseconds(time.Since(s.began))), s.attrs...)
	s.mu.Unlock()
	if p, _ := ctx.Value(partsKey{}).(*parts); p != nil {
		p.mu.Lock()
		args = append(args, p.attrs...)
		p.mu.Unlock()
	}
	slog.Log(ctx, level, msg, args...)
}

func milliseconds(d time.Duration) float64 {
	return float64(d.Round(100*time.Microsecond).Microseconds()) / 1000
}
