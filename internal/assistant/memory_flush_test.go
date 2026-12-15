package assistant

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// flushFixture runs flush turns with turn, on a live session at turn 3.
func flushFixture(t *testing.T, turn func(ctx context.Context, m *member, prompt string) error) (*memFixture, *memoryFlush, *atomic.Int32) {
	f := newMemFixture(t)
	fl := f.svc.memoryFlush(turn)
	var current atomic.Int64
	current.Store(3)
	fl.live = func(*member) (int64, bool) { return current.Load(), true }
	interrupts := &atomic.Int32{}
	fl.interrupt = func(context.Context, *member) error {
		interrupts.Add(1)
		return nil
	}
	return f, fl, interrupts
}

func TestMemoryFlushRunsBeforeNewConversation(t *testing.T) {
	var prompts []string
	var fl *memoryFlush
	var f *memFixture
	f, fl, _ = flushFixture(t, func(_ context.Context, m *member, prompt string) error {
		prompts = append(prompts, prompt)
		f.a.say(4)
		_, perr := f.a.write("lessons/a.md", "lesson", "learned in this conversation")
		if perr != nil {
			return perr
		}
		return nil
	})
	if err := fl.flush(t.Context(), f.a.m.id, ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 || prompts[0] != flushPrompt {
		t.Fatalf("flush prompts = %q", prompts)
	}
	if len(f.a.chips) != 1 {
		t.Errorf("the flush's write showed %d chips", len(f.a.chips))
	}
	// No turn since the last flush: nothing runs.
	if err := fl.flush(t.Context(), f.a.m.id, ReplaceAgentSwitch); err != nil || len(prompts) != 1 {
		t.Errorf("a second flush with no turn since ran %d prompts, %v", len(prompts), err)
	}
}

func TestMemoryFlushSkippedWhenOffTemporaryOrSwitchOff(t *testing.T) {
	ran := 0
	f, fl, _ := flushFixture(t, func(context.Context, *member, string) error {
		ran++
		return nil
	})
	if err := f.db.SetAssistantTemporary(t.Context(), f.a.m.id, true); err != nil {
		t.Fatal(err)
	}
	_ = fl.flush(t.Context(), f.a.m.id, ReplaceNewConversation)
	if err := f.db.SetAssistantTemporary(t.Context(), f.a.m.id, false); err != nil {
		t.Fatal(err)
	}
	if err := f.db.PutAssistantSettings(t.Context(), f.a.m.id, store.AssistantSettings{PreferencesEnabled: false}); err != nil {
		t.Fatal(err)
	}
	_ = fl.flush(t.Context(), f.a.m.id, ReplaceNewConversation)
	if err := f.db.PutAssistantSettings(t.Context(), f.a.m.id, store.AssistantSettings{PreferencesEnabled: true}); err != nil {
		t.Fatal(err)
	}
	f.svc.cfg.Memory = false
	_ = fl.flush(t.Context(), f.a.m.id, ReplaceNewConversation)
	f.svc.cfg.Memory = true
	fl.live = func(*member) (int64, bool) { return 0, false }
	_ = fl.flush(t.Context(), f.a.m.id, ReplaceNewConversation)
	if ran != 0 {
		t.Errorf("%d flush turns ran", ran)
	}
}

func TestMemoryFlushOffersOnlyMemoryTools(t *testing.T) {
	var f *memFixture
	var other, memory *protocol.Error
	f, fl, _ := flushFixture(t, func(context.Context, *member, string) error {
		_, other = f.a.call(protocol.MethodRunLaunch, map[string]string{"task": "x"})
		_, memory = f.a.write("lessons/a.md", "lesson", "x")
		return nil
	})
	if err := fl.flush(t.Context(), f.a.m.id, ReplaceNewConversation); err != nil {
		t.Fatal(err)
	}
	refused(t, "run.launch in a flush", other, refuseFlushOther(protocol.MethodRunLaunch))
	if memory != nil {
		t.Errorf("a memory write in a flush = %v", memory)
	}
	if len(f.next.methods) != 0 {
		t.Errorf("the flush passed on %v", f.next.methods)
	}
	if _, perr := f.a.call(protocol.MethodRunList, struct{}{}); perr != nil {
		t.Errorf("after the flush run.list = %v", perr)
	}
}

func TestMemoryFlushTimeoutDoesNotBlockReset(t *testing.T) {
	f, fl, interrupts := flushFixture(t, func(ctx context.Context, _ *member, _ string) error {
		<-ctx.Done()
		time.Sleep(time.Second)
		return ctx.Err()
	})
	fl.limit = 50 * time.Millisecond
	start := time.Now()
	err := fl.flush(t.Context(), f.a.m.id, ReplaceNewConversation)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("flush past its limit = %v", err)
	}
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Errorf("flush returned after %s", took)
	}
	if interrupts.Load() != 1 {
		t.Errorf("%d interrupts", interrupts.Load())
	}
}

func TestMemoryFlushFailureLeavesANotice(t *testing.T) {
	f, fl, _ := flushFixture(t, func(context.Context, *member, string) error { return errors.New("agent exited") })
	err := fl.flush(t.Context(), f.a.m.id, ReplaceNewConversation)
	if err == nil {
		t.Fatal("a failed flush returned nil")
	}
	n := memoryFlushNotice(err)
	if n.Title != "Saving what I learned before the new conversation failed: agent exited" || n.Severity != "warning" {
		t.Errorf("notice = %+v", n)
	}
	if !strings.Contains(n.Title, "agent exited") {
		t.Error("the notice hides the error")
	}
}
