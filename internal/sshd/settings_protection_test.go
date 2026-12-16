package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type failingPublishBus struct {
	events.Bus
	mu     sync.Mutex
	calls  int
	failAt int
	err    error
}

func (b *failingPublishBus) Publish(ctx context.Context, event events.Event) (events.Event, error) {
	b.mu.Lock()
	b.calls++
	call := b.calls
	b.mu.Unlock()
	if call == b.failAt {
		return events.Event{}, b.err
	}
	return b.Bus.Publish(ctx, event)
}

func (b *failingPublishBus) Calls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

func TestRunProtectReportsPublicationFailures(t *testing.T) {
	for _, failAt := range []int{1, 2} {
		t.Run("event-"+string(rune('0'+failAt)), func(t *testing.T) {
			env := newTestEnv(t, nil)
			publishErr := errors.New("event log unavailable")
			bus := &failingPublishBus{Bus: env.bus, failAt: failAt, err: publishErr}
			env.srv.cfg.Bus = bus
			params, err := json.Marshal(protocol.RunProtectParams{RunID: string(env.run.ID), Protected: true})
			if err != nil {
				t.Fatal(err)
			}

			if _, perr := env.srv.runProtect(context.Background(), env.member.ID, params); perr == nil ||
				perr.Code != protocol.CodeInternal || !strings.Contains(perr.Message, "publish session protection") ||
				!strings.Contains(perr.Message, publishErr.Error()) {
				t.Fatalf("runProtect publication error = %+v, want contextual internal error", perr)
			}
			if got := bus.Calls(); got != 2 {
				t.Fatalf("protection publication calls = %d, want both events attempted", got)
			}
			protected, err := env.store.GetRun(context.Background(), env.run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !protected.Protected {
				t.Fatal("protection mutation was lost when publication failed")
			}
		})
	}
}

// Unprotecting a session lets the messages people send it later reach its
// agent again.
func TestUnprotectLetsLaterMessagesThrough(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, protected := range []bool{true, false} {
		params, err := json.Marshal(protocol.RunProtectParams{RunID: string(env.run.ID), Protected: protected})
		if err != nil {
			t.Fatal(err)
		}
		if _, perr := env.srv.runProtect(context.Background(), env.member.ID, params); perr != nil {
			t.Fatalf("runProtect(%t): %+v", protected, perr)
		}
	}
	env.runs.mu.Lock()
	defer env.runs.mu.Unlock()
	if !slices.Equal(env.runs.unwithheld, []domain.RunID{env.run.ID}) {
		t.Fatalf("let through %q, want the session once, when unprotected", env.runs.unwithheld)
	}
}
