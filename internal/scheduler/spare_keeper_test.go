package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// A spare's start takes the keeper started ahead for it, as a launch's
// does: each session's attach is held here until the server is attached to
// that session's keeper. The launch that claims the spare starts no keeper
// and leaves no keeper start behind.
func TestASpareTakesItsKeeperStartedAheadAndItsClaimStartsNone(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	sessions := map[runtime.ID]bool{}
	var hold func(context.Context, runtime.ID) (runtime.Attachment, error)
	hold = func(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
		e.rt.mu.Lock()
		sessions[id] = true
		want := len(sessions)
		e.rt.attachHook = nil
		e.rt.mu.Unlock()
		defer func() {
			e.rt.mu.Lock()
			e.rt.attachHook = hold
			e.rt.mu.Unlock()
		}()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			rt.mu.Lock()
			attached := len(rt.attached)
			rt.mu.Unlock()
			if attached >= want {
				break
			}
			if time.Now().After(deadline) {
				return nil, errors.New("the session's keeper had not started when its launch attached")
			}
		}
		return e.rt.Attach(ctx, id)
	}
	e.rt.attachHook = hold
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	e.opened(t, first.ID)
	spare := e.waitSpare(t)
	// A claim leaves a spare of its own, so only these two are counted.
	check := func(when string) {
		t.Helper()
		for _, run := range []domain.RunID{first.ID, spare} {
			keepers := 0
			for _, exec := range rt.all() {
				if exec.identity.ContainerID == e.cid(t, run) {
					keepers++
				}
			}
			e.sched.acp.mu.Lock()
			ahead := e.sched.acp.ahead[run]
			e.sched.acp.mu.Unlock()
			if keepers != 1 || ahead != nil {
				t.Fatalf("%s: session %s has %d keepers, a keeper start not taken %t; want its one keeper, taken", when, run, keepers, ahead != nil)
			}
		}
	}
	check("with the spare ready")
	if claimed := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); claimed.ID != spare {
		t.Fatalf("the second launch made %s, want the spare %s", claimed.ID, spare)
	}
	check("after the claim")
}
