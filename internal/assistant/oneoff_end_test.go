package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/wake"
)

func (w *queueWorld) lastExec() *mockExec {
	w.t.Helper()
	execs := w.host.started()
	if len(execs) == 0 {
		w.t.Fatal("no adapter started")
	}
	return execs[len(execs)-1]
}

// eventually fails the test unless cond holds within five seconds.
func (w *queueWorld) eventually(what string, cond func() bool) {
	w.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			w.t.Fatal(what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func isPrompt(p []byte) bool { return bytes.Contains(p, []byte(`"`+acp.AgentMethodSessionPrompt+`"`)) }

func TestSentDecidesBeforeThePromptIsWritten(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		w := wakeWorld(t)
		var prompts atomic.Int32
		w.host.set(func() {
			w.host.write = func(p []byte) error {
				if isPrompt(p) {
					prompts.Add(1)
				}
				return nil
			}
		})
		refused := errors.New("the Assistant is paused")
		spec := wakeSpec("hello")
		spec.Sent = func() error { return refused }
		o := w.outcome(w.runAsync(t.Context(), spec))
		if !errors.Is(o.err, refused) {
			t.Fatalf("RunOneOff with Sent refused = %+v, %v; want Sent's error", o.res, o.err)
		}
		if prompts.Load() != 0 {
			t.Fatalf("%d prompts written after Sent refused, want none", prompts.Load())
		}
	})
	t.Run("before the write", func(t *testing.T) {
		w := wakeWorld(t)
		var sent atomic.Int32
		var late atomic.Bool
		w.host.set(func() {
			w.host.write = func(p []byte) error {
				if isPrompt(p) && sent.Load() == 0 {
					late.Store(true)
				}
				return nil
			}
		})
		spec := wakeSpec("hello")
		spec.Sent = func() error {
			sent.Add(1)
			return nil
		}
		if o := w.outcome(w.runAsync(t.Context(), spec)); o.err != nil || o.res.Ended != OneOffDone {
			t.Fatalf("RunOneOff = %+v, %v; want done", o.res, o.err)
		}
		if late.Load() || sent.Load() != 1 {
			t.Fatalf("Sent ran %d times, after the write %v; want once, before it", sent.Load(), late.Load())
		}
	})
	t.Run("failed write", func(t *testing.T) {
		w := wakeWorld(t)
		w.host.set(func() {
			w.host.write = func(p []byte) error {
				if isPrompt(p) {
					return errors.New("broken pipe")
				}
				return nil
			}
		})
		var sent atomic.Int32
		spec := wakeSpec("hello")
		spec.Sent = func() error {
			sent.Add(1)
			return nil
		}
		o := w.outcome(w.runAsync(t.Context(), spec))
		if o.err != nil || o.res.Ended != OneOffFailed || o.res.Error == "" {
			t.Fatalf("RunOneOff with an unwritten prompt = %+v, %v; want failed with why", o.res, o.err)
		}
		if sent.Load() != 1 {
			t.Fatalf("Sent ran %d times before a write that failed, want once", sent.Load())
		}
		if o.res.Unsent {
			t.Fatalf("RunOneOff whose write failed = %+v; want it not marked unsent", o.res)
		}
	})
	t.Run("adapter gone before the write", func(t *testing.T) {
		w := wakeWorld(t)
		var prompts atomic.Int32
		w.host.set(func() {
			w.host.write = func(p []byte) error {
				if isPrompt(p) {
					prompts.Add(1)
				}
				return nil
			}
		})
		spec := wakeSpec("hello")
		spec.Sent = func() error {
			e := w.lastExec()
			_ = e.agentOut.Close()
			_ = e.agentIn.Close()
			<-e.done
			time.Sleep(100 * time.Millisecond)
			return nil
		}
		res, err := WakeRunner{S: w.svc}.RunOneOff(t.Context(), w.member, wake.Spec{Batch: spec.Ref, Prompt: spec.Prompt,
			Methods: spec.Methods, Deadline: spec.Deadline, Started: func(string) error { return nil }, Sent: spec.Sent})
		if err != nil || res.Ended != wake.EndedFailed || !res.Unsent || prompts.Load() != 0 {
			t.Fatalf("RunOneOff whose adapter went away before the write = %+v, %v, %d prompts written; want failed, unsent, none",
				res, err, prompts.Load())
		}
	})
	t.Run("adapter gone before acceptance", func(t *testing.T) {
		w := wakeWorld(t)
		w.host.set(func() {
			w.host.onRequest = func(method string, _ json.RawMessage) {
				if method == acp.AgentMethodSessionPrompt {
					execs := w.host.started()
					_ = execs[len(execs)-1].agentOut.Close()
				}
			}
		})
		var sent atomic.Int32
		spec := wakeSpec(acpmock.PromptWait)
		spec.Sent = func() error {
			sent.Add(1)
			return nil
		}
		o := w.outcome(w.runAsync(t.Context(), spec))
		if o.err != nil || o.res.Ended != OneOffFailed || o.res.Error == "" {
			t.Fatalf("RunOneOff whose adapter went away = %+v, %v; want failed with why", o.res, o.err)
		}
		if sent.Load() != 1 {
			t.Fatalf("Sent ran %d times for a prompt the adapter read, want once", sent.Load())
		}
	})
	t.Run("refused at once", func(t *testing.T) {
		w := wakeWorld(t)
		var sent atomic.Int32
		spec := wakeSpec(acpmock.PromptUsageLimit)
		spec.Sent = func() error {
			sent.Add(1)
			return nil
		}
		o := w.outcome(w.runAsync(t.Context(), spec))
		if o.err != nil || o.res.Ended != OneOffUsageLimit || o.res.Error == "" {
			t.Fatalf("RunOneOff at the usage limit = %+v, %v; want usage_limit", o.res, o.err)
		}
		if sent.Load() != 1 {
			t.Fatalf("Sent ran %d times for a written prompt, want once", sent.Load())
		}
	})
}

func TestTheTurnEndStopDoesNotWaitForSent(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(w *queueWorld)
		spec func(*OneOffSpec)
		want OneOffEnd
	}{
		{name: "stop", end: func(w *queueWorld) {
			if err := w.svc.Cancel(w.t.Context(), w.member); err != nil {
				w.t.Fatal(err)
			}
		}, want: OneOffCancelled},
		{name: "deadline", spec: func(s *OneOffSpec) { s.Deadline = time.Second }, want: OneOffDeadline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := wakeWorld(t)
			var prompts atomic.Int32
			w.host.set(func() {
				w.host.write = func(p []byte) error {
					if isPrompt(p) && bytes.Contains(p, []byte(`"`+acpmock.PromptWait+`"`)) {
						prompts.Add(1)
					}
					return nil
				}
			})
			entered, release := make(chan struct{}), make(chan struct{})
			spec := wakeSpec(acpmock.PromptWait)
			spec.Sent = func() error {
				close(entered)
				<-release
				return nil
			}
			if tc.spec != nil {
				tc.spec(&spec)
			}
			done := w.runAsync(t.Context(), spec)
			select {
			case <-entered:
			case o := <-done:
				t.Fatalf("the one-off ended %+v, %v before Sent", o.res, o.err)
			}
			removals := w.host.removalCount()
			e := w.prompt("mine", "k1")
			if tc.end != nil {
				tc.end(w)
			}
			last := w.lastExec()
			w.eventually("the adapter runs while Sent waits", last.stopped)
			socket := filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), scheduler.AssistantOneOffSocket)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			var out json.RawMessage
			if err := coordtransport.Call(ctx, socket, protocol.MethodRunList, map[string]any{}, &out); err == nil {
				t.Fatal("the one-off's socket answers while Sent waits")
			}
			w.eventually("the one-off's container stays while Sent waits", func() bool { return w.host.removalCount() > removals })
			w.until(e.ID, protocol.AssistantQueueDone)
			close(release)
			if o := w.outcome(done); o.err != nil || o.res.Ended != tc.want {
				t.Fatalf("RunOneOff = %+v, %v; want %s", o.res, o.err, tc.want)
			}
			if prompts.Load() != 0 {
				t.Fatalf("%d prompts written by a one-off that ended while Sent decided, want none", prompts.Load())
			}
		})
	}
}

func TestAPromptBehindASlowTeardownStartsByEndsBy(t *testing.T) {
	w := wakeWorld(t)
	var receivedAt atomic.Pointer[time.Time]
	w.host.onRequest = func(method string, params json.RawMessage) {
		if method == acp.AgentMethodSessionPrompt && bytes.Contains(params, []byte("waiting")) {
			now := time.Now()
			receivedAt.Store(&now)
		}
	}
	spec := wakeSpec(acpmock.PromptWait)
	spec.Deadline = 3 * time.Second
	done := w.runAsync(t.Context(), spec)
	one := w.untilOneOff()
	w.host.set(func() {
		w.host.removing = func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}
	})
	e := w.prompt("waiting", "k1")
	if e.State != protocol.AssistantQueueQueued {
		t.Fatalf("the prompt is %s, want queued", e.State)
	}
	if o := w.outcome(done); o.res.Ended != OneOffDeadline {
		t.Fatalf("the one-off ended %+v, %v; want deadline", o.res, o.err)
	}
	w.host.set(func() { w.host.removing = nil })
	w.until(e.ID, protocol.AssistantQueueDone)
	if at := receivedAt.Load(); at == nil || at.After(one.EndsBy.Add(time.Second)) {
		t.Fatalf("the prompt reached the adapter at %v, want by %v", at, one.EndsBy)
	}
}

func TestAOneOffCutOffIsNotDone(t *testing.T) {
	w := wakeWorld(t)
	done := w.runAsync(t.Context(), wakeSpec(acpmock.PromptWait))
	w.untilOneOff()
	last := w.lastExec()
	_ = last.agentOut.Close()
	_ = last.agentIn.Close()
	o := w.outcome(done)
	if o.err != nil || o.res.Ended != OneOffFailed || o.res.Error == "" {
		t.Fatalf("a one-off whose adapter went away = %+v, %v; want failed with why", o.res, o.err)
	}
}

func TestStopWhileTheSessionOpensEndsTheOneOffCancelled(t *testing.T) {
	w := wakeWorld(t)
	release := make(chan struct{})
	defer close(release)
	var opening atomic.Bool
	w.host.onRequest = func(method string, _ json.RawMessage) {
		if method == acp.AgentMethodSessionNew {
			opening.Store(true)
			<-release
		}
	}
	var started atomic.Int32
	spec := wakeSpec("hello")
	spec.Started = func(string) error {
		started.Add(1)
		return nil
	}
	done := w.runAsync(t.Context(), spec)
	w.eventually("the one-off's session never opened", opening.Load)
	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	o := w.outcome(done)
	if o.err != nil || o.res.Ended != OneOffCancelled || started.Load() != 1 {
		t.Fatalf("RunOneOff stopped while its session opened = %+v, %v (Started %d); want cancelled", o.res, o.err, started.Load())
	}
	if !w.lastExec().stopped() {
		t.Fatal("the one-off's adapter still runs")
	}
}

func TestStopAsTheAdapterStartsEndsTheOneOffCancelled(t *testing.T) {
	w := wakeWorld(t)
	var once sync.Once
	w.host.set(func() {
		w.host.attaching = func(e *mockExec) {
			once.Do(func() {
				if err := w.svc.Cancel(t.Context(), w.member); err != nil {
					t.Error(err)
				}
				for deadline := time.Now().Add(time.Second); !e.detached.Load() && time.Now().Before(deadline); {
					time.Sleep(5 * time.Millisecond)
				}
			})
		}
	})
	o := w.outcome(w.runAsync(t.Context(), wakeSpec("hello")))
	if o.err != nil || o.res.Ended != OneOffCancelled {
		t.Fatalf("RunOneOff stopped as its adapter started = %+v, %v; want cancelled", o.res, o.err)
	}
	if n := w.lastExec().detaches.Load(); n != 1 {
		t.Fatalf("the one-off's adapter was detached %d times, want once", n)
	}
}

func TestStopEndsAOneOffWhoseStartedHangs(t *testing.T) {
	w := wakeWorld(t)
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	spec := wakeSpec("hello")
	spec.Started = func(string) error {
		close(entered)
		<-release
		return nil
	}
	before := len(w.host.started())
	done := w.runAsync(t.Context(), spec)
	<-entered
	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	if o := w.outcome(done); o.err != nil || o.res.Ended != OneOffCancelled {
		t.Fatalf("RunOneOff stopped while Started hung = %+v, %v; want cancelled", o.res, o.err)
	}
	if len(w.host.started()) != before {
		t.Fatal("the adapter started after the one-off was stopped")
	}
}

func TestStopOneOffExecRemovesTheContainersWhateverFails(t *testing.T) {
	t.Run("unreadable identity", func(t *testing.T) {
		w := newIdleWorld(t)
		w.configure = func(c *Config) { c.Wake = true }
		w.boot()
		before := w.host.removalCount()
		if err := w.svc.StopOneOffExec(t.Context(), w.member, "{"); err == nil {
			t.Fatal("StopOneOffExec with an unreadable identity = nil")
		}
		if w.host.removalCount() != before+1 {
			t.Fatal("StopOneOffExec with an unreadable identity left the containers")
		}
	})
	t.Run("both fail", func(t *testing.T) {
		w := newIdleWorld(t)
		stopFails, removeFails := errors.New("exec: helper lost"), errors.New("docker: daemon gone")
		w.configure = func(c *Config) { c.Wake, c.Host = true, &failingStop{mockHost: w.host, err: stopFails} }
		w.boot()
		w.host.set(func() { w.host.removing = func(context.Context) error { return removeFails } })
		identity, err := json.Marshal(runtime.ExecIdentity{ContainerID: "c", ExecID: "e", CreationKey: oneOffKeyPrefix(w.member) + "K", ClaimToken: "t"})
		if err != nil {
			t.Fatal(err)
		}
		err = w.svc.StopOneOffExec(t.Context(), w.member, string(identity))
		if !errors.Is(err, stopFails) || !errors.Is(err, removeFails) {
			t.Fatalf("StopOneOffExec = %v, want both failures", err)
		}
	})
}

func TestStopOneOffExecRefusesAnotherMembersAdapter(t *testing.T) {
	w := newIdleWorld(t)
	stop := &stopRecorder{mockHost: w.host}
	w.configure = func(c *Config) { c.Wake, c.Host = true, stop }
	w.boot()
	identity, err := json.Marshal(runtime.ExecIdentity{ContainerID: "c", ExecID: "e", CreationKey: oneOffKeyPrefix("mem-other") + "K", ClaimToken: "t"})
	if err != nil {
		t.Fatal(err)
	}
	before := w.host.removalCount()
	if err = w.svc.StopOneOffExec(t.Context(), w.member, string(identity)); err == nil {
		t.Fatal("StopOneOffExec stopped another member's adapter")
	}
	stop.smu.Lock()
	defer stop.smu.Unlock()
	if len(stop.stopped) != 0 || w.host.removalCount() != before {
		t.Fatalf("StopOneOffExec of another member's adapter stopped %v and removed the containers %d times", stop.stopped, w.host.removalCount()-before)
	}
}

func TestStopOneOffExecKeepsALiveConversation(t *testing.T) {
	w := wakeWorld(t)
	before := w.host.removalCount()
	if err := w.svc.StopOneOffExec(t.Context(), w.member, ""); err != nil {
		t.Fatal(err)
	}
	if w.host.removalCount() != before || w.lastExec().stopped() {
		t.Fatal("StopOneOffExec removed the container of a live conversation")
	}
}

type failingStop struct {
	*mockHost
	err error
}

func (f *failingStop) StopAssistantExec(context.Context, runtime.ExecIdentity) error { return f.err }

// leftOneOff is a world restarted after a crash during a one-off, with the
// one-off's session left recorded and written. It returns the Assistant's
// project directory and the conversation's and the one-off's session ids.
func leftOneOff(t *testing.T) (w *queueWorld, project, conversation, oneOff string) {
	t.Helper()
	w = newIdleWorld(t)
	w.configure = func(c *Config) { c.Wake = true }
	w.host.sessions = true
	w.start()
	conversation = w.lastExec().sessionID
	done := w.runAsync(t.Context(), wakeSpec(acpmock.PromptWait))
	w.untilOneOff()
	oneOff = w.lastExec().sessionID
	project = filepath.Join(scheduler.AssistantHomeDir(w.dir, w.member), ".claude", "projects", "-assistant")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{conversation, oneOff} {
		if err := os.WriteFile(filepath.Join(project, id+".jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The server stops before the one-off's end deletes its session.
	marker, err := os.ReadFile(oneOffSessionPath(w.dir, w.member))
	if err != nil || !bytes.Contains(marker, []byte(oneOff)) {
		t.Fatalf("the one-off's session is not recorded while it runs: %q, %v", marker, err)
	}
	w.crash()
	w.outcome(done)
	if err = os.WriteFile(oneOffSessionPath(w.dir, w.member), marker, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(project, oneOff+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.boot()
	return w, project, conversation, oneOff
}

// oneOffDeleted fails the test unless the one-off's session and its record
// are gone and the conversation's session is kept.
func oneOffDeleted(t *testing.T, w *queueWorld, project, conversation, oneOff string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(project, oneOff+".jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the one-off's session is still there after a restart: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, conversation+".jsonl")); err != nil {
		t.Fatalf("the conversation's session: %v", err)
	}
	if _, err := os.Stat(oneOffSessionPath(w.dir, w.member)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the one-off's session is still recorded: %v", err)
	}
}

func TestARestartDeletesTheOneOffSessionLeftBehind(t *testing.T) {
	w, project, conversation, oneOff := leftOneOff(t)
	if err := w.svc.StopOneOffExec(t.Context(), w.member, ""); err != nil {
		t.Fatal(err)
	}
	oneOffDeleted(t, w, project, conversation, oneOff)
}

func TestARestartDeletesTheOneOffSessionBesideAResumedConversation(t *testing.T) {
	w, project, conversation, oneOff := leftOneOff(t)
	if live, err := w.svc.ensure(t.Context(), w.member, "claude"); err != nil || live == nil {
		t.Fatalf("resume the conversation = %v, %v", live, err)
	}
	resumed := w.lastExec()
	if err := w.svc.StopOneOffExec(t.Context(), w.member, ""); err != nil {
		t.Fatal(err)
	}
	if resumed.stopped() {
		t.Fatal("StopOneOffExec stopped the resumed conversation")
	}
	oneOffDeleted(t, w, project, conversation, oneOff)
}

func TestStopOneOffExecAsksForARetryWhileTheAssistantIsBusy(t *testing.T) {
	w, project, conversation, oneOff := leftOneOff(t)
	m := w.svc.member(w.member)
	m.op.Lock()
	err := w.svc.StopOneOffExec(t.Context(), w.member, "")
	m.op.Unlock()
	if !errors.Is(err, ErrOneOffBusy) {
		t.Fatalf("StopOneOffExec while the Assistant is busy = %v, want ErrOneOffBusy", err)
	}
	if err = w.svc.StopOneOffExec(t.Context(), w.member, ""); err != nil {
		t.Fatal(err)
	}
	oneOffDeleted(t, w, project, conversation, oneOff)
}

func TestBootRemovesOneOffLogsPastThirtyDays(t *testing.T) {
	w := newIdleWorld(t)
	dir := filepath.Join(w.dir, string(w.member), "one-offs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old, recent := filepath.Join(dir, "wake-old.items.jsonl"), filepath.Join(dir, "wake-recent.items.jsonl")
	for f, age := range map[string]time.Duration{old: 31 * 24 * time.Hour, recent: 29 * 24 * time.Hour} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(f, at, at); err != nil {
			t.Fatal(err)
		}
	}
	w.boot()
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a log 31 days old is still there: %v", err)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Fatalf("a log 29 days old: %v", err)
	}
	if len(w.host.started()) != 0 {
		t.Fatal("the boot started an adapter")
	}
}

// failOnce fails the next queue read once armed.
type failOnce struct {
	Store
	armed atomic.Bool
}

func (f *failOnce) AssistantQueue(ctx context.Context, id domain.MemberID, states ...string) ([]store.AssistantQueueEntry, error) {
	if f.armed.CompareAndSwap(true, false) {
		return nil, errors.New("database is locked")
	}
	return f.Store.AssistantQueue(ctx, id, states...)
}

func TestAPromptBehindAOneOffSurvivesAFailedRead(t *testing.T) {
	w := newIdleWorld(t)
	reads := &failOnce{}
	w.wrap = func(st Store) Store { reads.Store = st; return reads }
	w.configure = func(c *Config) { c.Wake = true }
	w.boot()
	done := w.runAsync(t.Context(), wakeSpec(acpmock.PromptWait))
	w.untilOneOff()
	e := w.prompt("waiting", "k1")
	if e.State != protocol.AssistantQueueQueued {
		t.Fatalf("the prompt is %s, want queued", e.State)
	}
	reads.armed.Store(true)
	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	w.outcome(done)
	w.until(e.ID, protocol.AssistantQueueDone)
	if sent := w.sent(); len(slices.DeleteFunc(sent, func(s string) bool { return s != "waiting" })) != 1 {
		t.Fatal("the waiting prompt was not sent once")
	}
}

func TestToolSocketPathStaysWhileItIsReplaced(t *testing.T) {
	w := wakeWorld(t)
	path := filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), scheduler.AssistantOneOffSocket)
	first, err := w.svc.listen(w.member, scheduler.AssistantOneOffSocket)
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close()
	stop := make(chan struct{})
	var missing atomic.Int32
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
				missing.Add(1)
			}
		}
	})
	for range 500 {
		ln, err := w.svc.listen(w.member, scheduler.AssistantOneOffSocket)
		if err != nil {
			t.Fatal(err)
		}
		_ = ln.Close()
	}
	close(stop)
	wg.Wait()
	if n := missing.Load(); n != 0 {
		t.Fatalf("the socket's path was missing %d times while it was replaced", n)
	}
}

func TestAToolSocketPathOf105BytesListens(t *testing.T) {
	base, err := os.MkdirTemp("", "sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	const member = domain.MemberID("mem-1")
	probe := filepath.Join(scheduler.AssistantSocketDir(filepath.Join(base, "x"), member), scheduler.AssistantOneOffSocket)
	if len(probe) > 105 {
		t.Skipf("the temporary directory's path is too long: %s", base)
	}
	dir := filepath.Join(base, strings.Repeat("x", 105-len(probe)+1))
	path := filepath.Join(scheduler.AssistantSocketDir(dir, member), scheduler.AssistantOneOffSocket)
	svc := &Service{cfg: Config{Dir: dir}}
	for range 2 {
		ln, err := svc.listen(member, scheduler.AssistantOneOffSocket)
		if err != nil {
			t.Fatalf("listen at a %d-byte path: %v", len(path), err)
		}
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatalf("dial the %d-byte path: %v", len(path), err)
		}
		_ = conn.Close()
		_ = ln.Close()
	}
}

func TestOneOffEndsAsItsTurnStopped(t *testing.T) {
	for _, tc := range []struct {
		reason string
		want   OneOffEnd
	}{
		{"end_turn", OneOffDone}, {"", OneOffDone}, {"cancelled", OneOffCancelled},
		{"interrupted", OneOffFailed}, {"max_tokens", OneOffFailed}, {"refusal", OneOffFailed},
	} {
		end, why := idleEnd(acphost.TurnState{Reason: tc.reason})
		if end != tc.want || end == OneOffFailed && why == "" {
			t.Errorf("a turn that stopped on %q ended %s (%q), want %s with why", tc.reason, end, why, tc.want)
		}
		if tc.reason == "max_tokens" || tc.reason == "refusal" {
			if !strings.Contains(why, tc.reason) {
				t.Errorf("a turn that stopped on %q says %q, want the reason", tc.reason, why)
			}
		}
	}
}

func TestAOneOffWhoseReplyWasNotRecordedFails(t *testing.T) {
	full := errors.New("acphost: append item: no space left on device")
	end, why := idleEnd(acphost.TurnState{Reason: "end_turn", Unrecorded: full})
	if end != OneOffFailed || !strings.Contains(why, full.Error()) {
		t.Fatalf("a turn whose reply was not recorded ended %s (%q), want failed with the error", end, why)
	}
}
