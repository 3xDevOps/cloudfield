package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// wakeSpec is a wake one-off sending prompt, offering run.list only.
func wakeSpec(prompt string) OneOffSpec {
	return OneOffSpec{Kind: OneOffWake, Ref: "wake-1", Origin: Door(protocol.AssistantDoorDashboard), Prompt: prompt,
		Instructions: "Prepare what the member will need.", Methods: []string{protocol.MethodRunList}, Deadline: 10 * time.Minute}
}

// wakeWorld is a queueWorld with wake turns on and the conversation's
// adapter running.
func wakeWorld(t *testing.T) *queueWorld {
	t.Helper()
	w := newIdleWorld(t)
	w.configure = func(c *Config) { c.Wake = true }
	w.start()
	return w
}

// runAsync runs spec and returns where its result arrives.
func (w *queueWorld) runAsync(ctx context.Context, spec OneOffSpec) <-chan oneOffOutcome {
	out := make(chan oneOffOutcome, 1)
	go func() {
		res, err := w.svc.RunOneOff(ctx, w.member, spec)
		out <- oneOffOutcome{res, err}
	}()
	return out
}

type oneOffOutcome struct {
	res OneOffResult
	err error
}

// untilOneOff waits until a one-off runs, as Status reports it.
func (w *queueWorld) untilOneOff() *protocol.AssistantOneOff {
	w.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := w.svc.Status(w.t.Context(), w.member)
		if err != nil {
			w.t.Fatal(err)
		}
		if st.OneOff != nil && len(w.host.started()) > 0 && len(w.host.started()[len(w.host.started())-1].agent.Prompts()) > 0 {
			return st.OneOff
		}
		if time.Now().After(deadline) {
			w.t.Fatal("no one-off runs")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (w *queueWorld) outcome(ch <-chan oneOffOutcome) oneOffOutcome {
	w.t.Helper()
	select {
	case o := <-ch:
		return o
	case <-time.After(10 * time.Second):
		w.t.Fatal("the one-off did not end")
	}
	return oneOffOutcome{}
}

func TestWakeTurnIsASeparateSession(t *testing.T) {
	w := newIdleWorld(t)
	w.configure = func(c *Config) { c.Wake = true }
	w.host.sessions = true
	w.host.launch = &scheduler.AssistantLaunch{Argv: []string{"acpmock"}, Mode: "auto", ClaudeOptions: map[string]any{"tools": []string{}}}
	w.start()
	conversation := w.lastExec().sessionID
	before, err := w.svc.stored(t.Context(), w.member)
	if err != nil {
		t.Fatal(err)
	}
	type opening struct {
		method string
		params json.RawMessage
	}
	var mu sync.Mutex
	var opened []opening
	w.host.onRequest = func(method string, params json.RawMessage) {
		if method != acp.AgentMethodSessionNew && method != acp.AgentMethodSessionLoad && method != acp.AgentMethodSessionResume {
			return
		}
		mu.Lock()
		opened = append(opened, opening{method, params})
		mu.Unlock()
	}
	res, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("what changed?"))
	if err != nil || res.Ended != OneOffDone {
		t.Fatalf("RunOneOff = %+v, %v; want done", res, err)
	}
	mu.Lock()
	if len(opened) != 1 || opened[0].method != acp.AgentMethodSessionNew {
		t.Fatalf("the one-off opened %v, want one session/new", opened)
	}
	var params struct {
		SessionID string `json:"sessionId"`
		Meta      struct {
			ClaudeCode struct {
				Options json.RawMessage `json:"options"`
			} `json:"claudeCode"`
		} `json:"_meta"`
		MCPServers []struct {
			Args []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err = json.Unmarshal(opened[0].params, &params); err != nil {
		t.Fatal(err)
	}
	if params.SessionID != "" || string(params.Meta.ClaudeCode.Options) != `{"tools":[]}` || len(params.MCPServers) != 1 ||
		!slices.Contains(params.MCPServers[0].Args, "--methods") || params.MCPServers[0].Args[slices.Index(params.MCPServers[0].Args, "--methods")+1] != protocol.MethodRunList {
		t.Fatalf("the one-off's session/new = %s, want no session, the sandbox's options and only its methods", opened[0].params)
	}
	opened = nil
	mu.Unlock()
	after, err := w.svc.stored(t.Context(), w.member)
	if err != nil {
		t.Fatal(err)
	}
	if after.HarnessSessionID != before.HarnessSessionID || after.Generation != before.Generation {
		t.Fatalf("the conversation is %s/%d after the one-off, want %s/%d", after.HarnessSessionID, after.Generation, before.HarnessSessionID, before.Generation)
	}
	w.until(w.prompt("hello", "k1").ID, protocol.AssistantQueueDone)
	mu.Lock()
	defer mu.Unlock()
	if len(opened) == 0 {
		t.Fatal("the next prompt opened no session")
	}
	// The turn's end starts the conversation's next adapter too.
	for _, o := range opened {
		var resumed struct {
			SessionID string `json:"sessionId"`
		}
		if err = json.Unmarshal(o.params, &resumed); err != nil || o.method == acp.AgentMethodSessionNew || resumed.SessionID != conversation {
			t.Fatalf("after the one-off, %s of %q, want only the conversation's %q resumed", o.method, resumed.SessionID, conversation)
		}
	}
}

func TestOneOffSocketAnswersOnlyItsMethods(t *testing.T) {
	w := wakeWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := w.runAsync(ctx, wakeSpec(acpmock.PromptWait))
	w.untilOneOff()
	socket := filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), scheduler.AssistantOneOffSocket)
	var out json.RawMessage
	if err := coordtransport.Call(t.Context(), socket, protocol.MethodRunList, map[string]any{}, &out); err != nil {
		t.Fatalf("run.list on the one-off's socket: %v", err)
	}
	err := coordtransport.ProtocolError(coordtransport.Call(t.Context(), socket, protocol.MethodRunGet, map[string]any{"run_id": "run-1"}, &out))
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeMethodNotFound ||
		perr.Message != "method not offered in this session: run.get; offered: run.list" {
		t.Fatalf("run.get on the one-off's socket = %v, want it not offered", err)
	}
	cancel()
	w.outcome(done)
}

// originSpy records the one-off binding of each call it answers.
type originSpy struct {
	mu    sync.Mutex
	calls []oneOffBinding
	found []bool
}

func (o *originSpy) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodRunList {
		b, ok := boundOneOff(ctx)
		o.mu.Lock()
		o.calls, o.found = append(o.calls, b), append(o.found, ok)
		o.mu.Unlock()
	}
	return agentLister{}.Call(ctx, method, params)
}

func TestOneOffCallsCarryTheirListenersOrigin(t *testing.T) {
	w := newIdleWorld(t)
	spy := &originSpy{}
	w.configure = func(c *Config) {
		c.Wake, c.Caller = true, func(domain.MemberID) tools.Caller { return spy }
		c.NoteWakeCall = func(context.Context, string, store.WakeTry, string) (bool, error) { return false, nil }
	}
	w.start()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	spec := wakeSpec(acpmock.PromptWait)
	spec.Origin = Origin{AssistantOrigin: protocol.AssistantOrigin{Door: "wake"}}
	done := w.runAsync(ctx, spec)
	w.untilOneOff()
	conversation := filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), scheduler.AssistantToolSocket)
	var out json.RawMessage
	closed, cancelClosed := context.WithTimeout(t.Context(), time.Second)
	defer cancelClosed()
	if err := coordtransport.Call(closed, conversation, protocol.MethodRunList, map[string]any{}, &out); err == nil {
		t.Fatal("the conversation's socket answered while the one-off ran")
	}
	if origin, entry := w.svc.member(w.member).turn(); origin.Door != "" || entry != "" {
		t.Fatalf("the member's turn is %+v/%q while the one-off runs, want none", origin, entry)
	}
	socket := filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), scheduler.AssistantOneOffSocket)
	if err := coordtransport.Call(t.Context(), socket, protocol.MethodRunList, map[string]any{}, &out); err != nil {
		t.Fatal(err)
	}
	cancel()
	w.outcome(done)
	spy.mu.Lock()
	defer spy.mu.Unlock()
	if len(spy.calls) != 1 || !spy.found[0] || spy.calls[0].Origin.Door != "wake" || spy.calls[0].Ref != "wake-1" || spy.calls[0].Kind != OneOffWake {
		t.Fatalf("the call carried %+v (%v), want the one-off's origin and ref", spy.calls, spy.found)
	}
}

func TestOneOffNeverRunsBesideAConversationTurn(t *testing.T) {
	t.Run("turn", func(t *testing.T) {
		w := wakeWorld(t)
		e := w.prompt(acpmock.PromptWait, "k1")
		w.until(e.ID, protocol.AssistantQueueRunning)
		if _, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("x")); !errors.Is(err, ErrOneOffBusy) {
			t.Fatalf("RunOneOff during a turn = %v, want ErrOneOffBusy", err)
		}
		if err := w.svc.Cancel(t.Context(), w.member); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("queued prompt", func(t *testing.T) {
		w := wakeWorld(t)
		if _, err := w.svc.enqueue(t.Context(), w.svc.member(w.member), "later", "k2", nil, Door(protocol.AssistantDoorPhone), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("x")); !errors.Is(err, ErrOneOffBusy) {
			t.Fatalf("RunOneOff with a queued prompt = %v, want ErrOneOffBusy", err)
		}
	})
	t.Run("side question or sign-in", func(t *testing.T) {
		w := wakeWorld(t)
		m := w.svc.member(w.member)
		m.mu.Lock()
		m.starting = true
		m.mu.Unlock()
		if _, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("x")); !errors.Is(err, ErrOneOffBusy) {
			t.Fatalf("RunOneOff while a start runs = %v, want ErrOneOffBusy", err)
		}
		m.mu.Lock()
		m.starting = false
		m.mu.Unlock()
		m.queue.Lock()
		_, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("x"))
		m.queue.Unlock()
		if !errors.Is(err, ErrOneOffBusy) {
			t.Fatalf("RunOneOff while a side question holds the queue = %v, want ErrOneOffBusy", err)
		}
	})
	t.Run("another one-off", func(t *testing.T) {
		w := wakeWorld(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := w.runAsync(ctx, wakeSpec(acpmock.PromptWait))
		w.untilOneOff()
		if _, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("x")); !errors.Is(err, ErrOneOffBusy) {
			t.Fatalf("RunOneOff beside a one-off = %v, want ErrOneOffBusy", err)
		}
		if strings.Contains(ErrOneOffBusy.Error(), "your conversation") {
			t.Fatalf("another one-off blamed the conversation: %v", ErrOneOffBusy)
		}
		cancel()
		w.outcome(done)
	})
}

func TestOneOffEndsUnderTheTurnEndStop(t *testing.T) {
	cases := []struct {
		name   string
		prompt string
		end    func(w *queueWorld, cancel context.CancelFunc)
		spec   func(*OneOffSpec)
		want   OneOffEnd
	}{
		{name: "idle", prompt: "hello", want: OneOffDone},
		{name: "deadline", prompt: acpmock.PromptWait, spec: func(s *OneOffSpec) { s.Deadline = 200 * time.Millisecond }, want: OneOffDeadline},
		{name: "caller", prompt: acpmock.PromptWait, end: func(w *queueWorld, cancel context.CancelFunc) {
			w.untilOneOff()
			cancel()
		}, want: OneOffCancelled},
		{name: "stop", prompt: acpmock.PromptWait, end: func(w *queueWorld, _ context.CancelFunc) {
			w.untilOneOff()
			if err := w.svc.Cancel(w.t.Context(), w.member); err != nil {
				w.t.Fatal(err)
			}
		}, want: OneOffCancelled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := wakeWorld(t)
			spec := wakeSpec(tc.prompt)
			if tc.spec != nil {
				tc.spec(&spec)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := w.runAsync(ctx, spec)
			if tc.end != nil {
				tc.end(w, cancel)
			}
			o := w.outcome(done)
			if o.err != nil || o.res.Ended != tc.want {
				t.Fatalf("RunOneOff = %+v, %v; want %s", o.res, o.err, tc.want)
			}
			execs := w.host.started()
			if last := execs[len(execs)-1]; !last.stopped() {
				t.Fatal("the one-off's adapter still runs")
			}
			if running, _ := w.host.containers(); running {
				t.Fatal("the one-off's container was not removed")
			}
			if st, err := w.svc.Status(t.Context(), w.member); err != nil || st.OneOff != nil {
				t.Fatalf("Status after the one-off = %+v, %v; want no one-off", st.OneOff, err)
			}
		})
	}
}

func TestPromptDuringAOneOffIsSentAfterIt(t *testing.T) {
	w := wakeWorld(t)
	spec := wakeSpec(acpmock.PromptWait)
	spec.Deadline = 300 * time.Millisecond
	done := w.runAsync(t.Context(), spec)
	w.untilOneOff()
	e := w.prompt("after the wake", "k1")
	if e.State != protocol.AssistantQueueQueued {
		t.Fatalf("a prompt during a one-off is %s, want queued", e.State)
	}
	if o := w.outcome(done); o.res.Ended != OneOffDeadline {
		t.Fatalf("the one-off ended %+v, %v; want deadline", o.res, o.err)
	}
	w.until(e.ID, protocol.AssistantQueueDone)
	if sent := w.sent(); sent[len(sent)-1] != "after the wake" {
		t.Fatalf("sent %q, want the prompt last", sent)
	}
}

func TestStopOnAOneOffSendsTheWaitingPromptAtOnce(t *testing.T) {
	w := wakeWorld(t)
	done := w.runAsync(t.Context(), wakeSpec(acpmock.PromptWait))
	one := w.untilOneOff()
	if one.Kind != string(OneOffWake) || !one.EndsBy.Equal(one.StartedAt.Add(10*time.Minute)) {
		t.Fatalf("Status's one-off = %+v, want a wake that ends by its start plus 10 minutes", one)
	}
	e := w.prompt("waiting", "k1")
	if e.State != protocol.AssistantQueueQueued {
		t.Fatalf("the prompt is %s, want queued", e.State)
	}
	if err := w.svc.Cancel(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	if o := w.outcome(done); o.err != nil || o.res.Ended != OneOffCancelled {
		t.Fatalf("the one-off ended %+v, %v; want cancelled", o.res, o.err)
	}
	w.until(e.ID, protocol.AssistantQueueDone)
}

func TestOneOffLeavesNoSessionFiles(t *testing.T) {
	w := newIdleWorld(t)
	w.configure = func(c *Config) { c.Wake = true }
	w.host.sessions = true
	w.start()
	conversation := w.lastExec().sessionID
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := w.runAsync(ctx, wakeSpec(acpmock.PromptWait))
	w.untilOneOff()
	oneOff := w.lastExec().sessionID
	project := filepath.Join(scheduler.AssistantHomeDir(w.dir, w.member), ".claude", "projects", "-assistant")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{conversation, oneOff} {
		if err := os.WriteFile(filepath.Join(project, id+".jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The adapter writes until its container is gone.
	w.host.set(func() {
		w.host.removing = func(context.Context) error {
			return os.WriteFile(filepath.Join(project, oneOff+".jsonl"), []byte("{}\n{}\n"), 0o600)
		}
	})
	cancel()
	w.outcome(done)
	if _, err := os.Stat(filepath.Join(project, oneOff+".jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the one-off's session file is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, conversation+".jsonl")); err != nil {
		t.Fatalf("the conversation's session file: %v", err)
	}
}

func TestAOneOffWhoseContainerStaysKeepsItsSessionRecorded(t *testing.T) {
	for _, tc := range []struct {
		name    string
		recover func(w *queueWorld) error
	}{
		{"stopped later", func(w *queueWorld) error { return w.svc.StopOneOffExec(w.t.Context(), w.member, "") }},
		{"the next one-off", func(w *queueWorld) error {
			// The last one-off's hand-on may still hold the queue.
			for deadline := time.Now().Add(5 * time.Second); ; {
				o := w.outcome(w.runAsync(w.t.Context(), wakeSpec("hello")))
				if errors.Is(o.err, ErrOneOffBusy) && time.Now().Before(deadline) {
					time.Sleep(10 * time.Millisecond)
					continue
				}
				if o.err == nil && o.res.Ended != OneOffDone {
					return errors.New(o.res.Error)
				}
				return o.err
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newIdleWorld(t)
			w.configure = func(c *Config) { c.Wake = true }
			w.host.sessions = true
			w.start()
			down := errors.New("runtime down")
			w.host.set(func() {
				w.host.attaching = func(e *mockExec) { e.stopErr = down }
				w.host.removing = func(context.Context) error { return down }
			})
			o := w.outcome(w.runAsync(t.Context(), wakeSpec("hello")))
			if o.err != nil || o.res.Ended != OneOffFailed || !strings.Contains(o.res.Error, down.Error()) {
				t.Fatalf("a one-off whose container could not be removed = %+v, %v; want failed with why", o.res, o.err)
			}
			marker := oneOffSessionPath(w.dir, w.member)
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("the one-off's session is no longer recorded: %v", err)
			}
			project := filepath.Join(scheduler.AssistantHomeDir(w.dir, w.member), ".claude", "projects", "-assistant")
			if err := os.MkdirAll(project, 0o755); err != nil {
				t.Fatal(err)
			}
			transcript := filepath.Join(project, w.lastExec().sessionID+".jsonl")
			// The adapter writes until its container is gone.
			var once sync.Once
			w.host.set(func() {
				w.host.attaching = nil
				w.host.removing = func(context.Context) (err error) {
					once.Do(func() { err = os.WriteFile(transcript, []byte("{}\n"), 0o600) })
					return err
				}
			})
			removals := w.host.removalCount()
			if err := tc.recover(w); err != nil {
				t.Fatal(err)
			}
			if w.host.removalCount() == removals {
				t.Fatal("the one-off's container was not removed")
			}
			if _, err := os.Stat(transcript); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the one-off's session file is still there after its container was removed: %v", err)
			}
		})
	}
}

func TestOneOffLogIsKeptThirtyDays(t *testing.T) {
	w := wakeWorld(t)
	dir := filepath.Join(w.dir, string(w.member), "one-offs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old, recent := filepath.Join(dir, "wake-old.items.jsonl"), filepath.Join(dir, "wake-recent.items.jsonl")
	for _, f := range []string{old, recent} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-31 * 24 * time.Hour)
	if err := os.Chtimes(old, at, at); err != nil {
		t.Fatal(err)
	}
	at = time.Now().Add(-29 * 24 * time.Hour)
	if err := os.Chtimes(recent, at, at); err != nil {
		t.Fatal(err)
	}
	if res, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("hello")); err != nil || res.Ended != OneOffDone {
		t.Fatalf("RunOneOff = %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "wake-wake-1.items.jsonl")); err != nil {
		t.Fatalf("the one-off's log: %v", err)
	}
	if _, err := os.Stat(recent); err != nil {
		t.Fatalf("a log 29 days old: %v", err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a log 31 days old is still there: %v", err)
	}
}

// codexLister lists Codex as the member's only agent.
type codexLister struct{}

func (codexLister) Call(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAgentList {
		return json.RawMessage(`{"agents":[{"name":"codex","display_name":"Codex"}]}`), nil
	}
	return json.RawMessage(`{}`), nil
}

func TestRunOneOffRefusesCodex(t *testing.T) {
	w := newIdleWorld(t)
	w.configure = func(c *Config) {
		c.Wake, c.Caller = true, func(domain.MemberID) tools.Caller { return codexLister{} }
	}
	w.boot()
	_, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("x"))
	var no *NoOneOffError
	if !errors.As(err, &no) || err.Error() != "assistant: Codex cannot yet run turns the Assistant starts on its own, so it prepares nothing while you are away" {
		t.Fatalf("RunOneOff for Codex = %v, want NoOneOffError", err)
	}
	if len(w.host.started()) != 0 {
		t.Fatal("RunOneOff for Codex started an adapter")
	}
}

func TestRunOneOffRefusesAWakeWithWakeTurnsOff(t *testing.T) {
	w := newQueueWorld(t)
	_, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("x"))
	if err == nil || err.Error() != "assistant: turns the Assistant starts on its own are switched off on this server" {
		t.Fatalf("RunOneOff with assistant-wake off = %v", err)
	}
}

func TestRunOneOffRefusesARefThatIsNotAName(t *testing.T) {
	w := wakeWorld(t)
	spec := wakeSpec("x")
	spec.Ref = "../items"
	if _, err := w.svc.RunOneOff(t.Context(), w.member, spec); err == nil || !strings.Contains(err.Error(), "not a name") {
		t.Fatalf("RunOneOff with ref %q = %v, want it refused", spec.Ref, err)
	}
}

func TestStartedCarriesTheExecIdentityOnce(t *testing.T) {
	w := wakeWorld(t)
	var got []string
	spec := wakeSpec("hello")
	spec.Started = func(identity string) error {
		got = append(got, identity)
		return nil
	}
	if _, err := w.svc.RunOneOff(t.Context(), w.member, spec); err != nil {
		t.Fatal(err)
	}
	execs := w.host.started()
	want, err := json.Marshal(execs[len(execs)-1].Identity())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != string(want) {
		t.Fatalf("Started got %q, want once %s", got, want)
	}
}

func TestStopOneOffExecStopsARecordedAdapter(t *testing.T) {
	w := newIdleWorld(t)
	stop := &stopRecorder{mockHost: w.host}
	w.configure = func(c *Config) { c.Wake, c.Host = true, stop }
	w.start()
	var recorded string
	spec := wakeSpec(acpmock.PromptWait)
	spec.Started = func(identity string) error {
		recorded = identity
		return nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := w.runAsync(ctx, spec)
	w.untilOneOff()
	execs := w.host.started()
	last := execs[len(execs)-1]
	// Stopping the adapter can end the prompt before StopOneOffExec tries
	// m.op. Hold the one-off in teardown until both checks have run.
	w.host.set(func() {
		w.host.removing = func(cleanup context.Context) error {
			if cleanup == t.Context() {
				return errors.New("StopOneOffExec tried to remove containers during the one-off")
			}
			<-ctx.Done()
			return nil
		}
	})
	if err := w.svc.StopOneOffExec(t.Context(), w.member, recorded); !errors.Is(err, ErrOneOffBusy) {
		t.Fatalf("StopOneOffExec beside the running one-off = %v, want ErrOneOffBusy", err)
	}
	if !last.stopped() {
		t.Fatal("StopOneOffExec left the recorded adapter running")
	}
	cancel()
	w.outcome(done)
	w.host.set(func() { w.host.removing = nil })
	stop.smu.Lock()
	stop.stopped = nil
	stop.smu.Unlock()
	removals := w.host.removalCount()
	if err := w.svc.StopOneOffExec(t.Context(), w.member, ""); err != nil {
		t.Fatal(err)
	}
	stop.smu.Lock()
	defer stop.smu.Unlock()
	if len(stop.stopped) != 0 || w.host.removalCount() != removals+1 {
		t.Fatalf("StopOneOffExec with no identity stopped %v and removed the containers %d times, want only the containers removed", stop.stopped, w.host.removalCount()-removals)
	}
}

// stopRecorder stops recorded adapters as the scheduler does, by identity.
type stopRecorder struct {
	*mockHost
	smu     sync.Mutex
	stopped []runtime.ExecIdentity
}

func (h *stopRecorder) StopAssistantExec(ctx context.Context, identity runtime.ExecIdentity) error {
	h.smu.Lock()
	h.stopped = append(h.stopped, identity)
	h.smu.Unlock()
	for _, e := range h.started() {
		if e.Identity() == identity {
			_, err := e.Stop(ctx, 0)
			return err
		}
	}
	return nil
}

func TestOneOffCallbacksBracketTheExecAndThePrompt(t *testing.T) {
	t.Run("order", func(t *testing.T) {
		w := wakeWorld(t)
		var mu sync.Mutex
		var order []string
		w.host.onRequest = func(method string, _ json.RawMessage) {
			if method == acp.AgentMethodSessionPrompt {
				return
			}
			mu.Lock()
			order = append(order, method)
			mu.Unlock()
		}
		w.host.write = func(p []byte) error {
			if isPrompt(p) {
				mu.Lock()
				order = append(order, acp.AgentMethodSessionPrompt)
				mu.Unlock()
			}
			return nil
		}
		spec := wakeSpec("hello")
		spec.Started = func(string) error {
			mu.Lock()
			order = append(order, "started")
			mu.Unlock()
			return nil
		}
		spec.Sent = func() error {
			mu.Lock()
			order = append(order, "sent")
			mu.Unlock()
			return nil
		}
		w.from = len(w.host.started())
		if _, err := w.svc.RunOneOff(t.Context(), w.member, spec); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		started, prompt, sent := slices.Index(order, "started"), slices.Index(order, acp.AgentMethodSessionPrompt), slices.Index(order, "sent")
		initialize := slices.Index(order[max(started, 0):], acp.AgentMethodInitialize)
		if started < 0 || initialize < 0 || sent < started || prompt < sent {
			t.Fatalf("order = %v, want started before the adapter's first request and sent before its prompt", order)
		}
	})
	t.Run("started fails", func(t *testing.T) {
		w := wakeWorld(t)
		refused := errors.New("record the wake: disk full")
		spec := wakeSpec("hello")
		spec.Started = func(string) error { return refused }
		before, created := len(w.host.started()), w.host.created
		_, err := w.svc.RunOneOff(t.Context(), w.member, spec)
		if !errors.Is(err, refused) {
			t.Fatalf("RunOneOff = %v, want Started's error", err)
		}
		if w.host.created != created+1 {
			t.Fatalf("%d execs created, want the one Started refused", w.host.created-created)
		}
		if len(w.host.started()) != before {
			t.Fatal("the exec Started refused was started")
		}
	})
	t.Run("started fails as the one-off is stopped", func(t *testing.T) {
		w := wakeWorld(t)
		refused := errors.New("record the wake: disk full")
		spec := wakeSpec("hello")
		spec.Started = func(string) error {
			if err := w.svc.Cancel(t.Context(), w.member); err != nil {
				t.Error(err)
			}
			return refused
		}
		before := len(w.host.started())
		_, err := w.svc.RunOneOff(t.Context(), w.member, spec)
		if !errors.Is(err, refused) {
			t.Fatalf("RunOneOff = %v, want Started's error", err)
		}
		if len(w.host.started()) != before {
			t.Fatal("the exec Started refused was started")
		}
	})
	t.Run("sent fails", func(t *testing.T) {
		w := wakeWorld(t)
		refused := errors.New("record the wake: disk full")
		spec := wakeSpec(acpmock.PromptWait)
		spec.Sent = func() error { return refused }
		_, err := w.svc.RunOneOff(t.Context(), w.member, spec)
		if !errors.Is(err, refused) {
			t.Fatalf("RunOneOff = %v, want Sent's error", err)
		}
		execs := w.host.started()
		if !execs[len(execs)-1].stopped() {
			t.Fatal("the adapter still runs after Sent failed")
		}
	})
}

// A one-off loads its own instructions alone: no MEMORY.md is beside them.
func TestAOneOffLoadsNoMemoryFile(t *testing.T) {
	w := newIdleWorld(t)
	w.configure = func(c *Config) { c.Wake = true }
	w.boot()
	dir := scheduler.AssistantInstructionsDir(w.dir, w.member)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "MEMORY.md"), []byte("a remembered line"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := wakeSpec("hello")
	if res, err := w.svc.RunOneOff(t.Context(), w.member, spec); err != nil || res.Ended != OneOffDone {
		t.Fatalf("RunOneOff = %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "MEMORY.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("MEMORY.md after a one-off: %v; want none", err)
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != spec.Instructions {
			t.Fatalf("%s = %q, %v; want the one-off's instructions alone", name, got, err)
		}
	}
}

// TestOneOffTitlesItsSessionBeforeItsPrompt: a one-off titles its session
// through the host before it prompts the agent, and a title the host
// refuses fails the one-off with nothing prompted.
func TestOneOffTitlesItsSessionBeforeItsPrompt(t *testing.T) {
	for name, refused := range map[string]error{"titled": nil, "refused": errors.New("scheduler: the Claude Code transcript is not a regular file")} {
		t.Run(name, func(t *testing.T) {
			w := newIdleWorld(t)
			w.configure = func(c *Config) { c.Wake = true }
			w.host.sessions = true
			w.start()
			conversation := w.lastExec().sessionID
			var mu sync.Mutex
			var order []string
			w.host.onRequest = func(method string, params json.RawMessage) {
				if method != acp.AgentMethodSessionPrompt {
					return
				}
				var p struct {
					SessionID string `json:"sessionId"`
				}
				_ = json.Unmarshal(params, &p)
				mu.Lock()
				order = append(order, "prompt "+p.SessionID)
				mu.Unlock()
			}
			w.host.mu.Lock()
			w.host.titled = func(agent, sessionID string) error {
				mu.Lock()
				order = append(order, "title "+agent+" "+sessionID)
				mu.Unlock()
				return refused
			}
			w.host.mu.Unlock()
			res, err := w.svc.RunOneOff(t.Context(), w.member, wakeSpec("what changed?"))
			mu.Lock()
			defer mu.Unlock()
			var oneOff string
			for _, o := range order {
				if id, ok := strings.CutPrefix(o, "title claude "); ok && id != conversation {
					oneOff = id
					break
				}
			}
			if oneOff == "" {
				t.Fatalf("calls %v, want the one-off's session titled", order)
			}
			title, prompt := slices.Index(order, "title claude "+oneOff), slices.Index(order, "prompt "+oneOff)
			if refused == nil {
				if err != nil || res.Ended != OneOffDone || prompt < title {
					t.Fatalf("RunOneOff = %+v, %v; calls %v, want done with the title before the prompt", res, err, order)
				}
				return
			}
			if err != nil || res.Ended != OneOffFailed || !strings.Contains(res.Error, refused.Error()) || prompt >= 0 {
				t.Fatalf("RunOneOff = %+v, %v; calls %v, want failed with the title's error and no prompt", res, err, order)
			}
		})
	}
}
