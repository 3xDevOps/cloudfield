package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/codexapp"
	"github.com/cloudfield-ai/cloudfield/internal/codexapp/codexmock"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// codexRuntime serves every pipe exec, the app-server bridge, from its
// container's fake app-server.
type codexRuntime struct {
	*fakeRuntime

	mu       sync.Mutex
	servers  map[runtime.ID]*codexmock.Server
	execs    []*acpExec
	startErr error
	// hold, when set, keeps each bridge from starting until it is closed.
	hold chan struct{}
}

func (r *codexRuntime) StartExecTTY(context.Context, runtime.ID, runtime.ExecSpec) (runtime.ManagedExec, error) {
	return nil, errors.New("codexRuntime: no terminal execs")
}

func (r *codexRuntime) StartExecPipe(_ context.Context, id runtime.ID, spec runtime.ExecSpec) (runtime.ManagedExec, error) {
	r.mu.Lock()
	hold := r.hold
	r.mu.Unlock()
	if hold != nil {
		<-hold
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.startErr != nil {
		return nil, r.startErr
	}
	serverIn, hostOut := io.Pipe()
	hostIn, serverOut := io.Pipe()
	e := &acpExec{
		identity: runtime.ExecIdentity{ContainerID: id, ExecID: rand.Text(), CreationKey: spec.CreationKey, ClaimToken: "claim"},
		argv:     spec.Argv,
		stdin:    hostOut, stdout: hostIn, agentIn: serverIn, agentOut: serverOut,
		done: make(chan struct{}),
	}
	srv := r.servers[id]
	if srv == nil {
		srv = codexmock.New()
		r.servers[id] = srv
	}
	go func() {
		srv.Serve(serverIn, serverOut)
		_ = serverOut.Close()
		close(e.done)
	}()
	r.execs = append(r.execs, e)
	return e, nil
}

func (r *codexRuntime) RecoverExec(context.Context, runtime.ExecIdentity) (runtime.ManagedExec, error) {
	return nil, runtime.ErrExecUnavailable
}

// bridge waits for the nth bridge exec, counting from 1.
func (r *codexRuntime) bridge(t *testing.T, n int) (*codexmock.Server, *acpExec) {
	t.Helper()
	waitFor(t, "the app-server bridge", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.execs) >= n
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.execs[n-1]
	return r.servers[e.identity.ContainerID], e
}

// dialed waits until n clients have connected to srv.
func dialed(t *testing.T, srv *codexmock.Server, n int) {
	t.Helper()
	waitFor(t, "the client to connect", func() bool { return len(srv.Requests("thread/loaded/list")) >= n })
}

func newCodexEnv(t *testing.T, opts ...func(*Config)) (*testEnv, *codexRuntime, *fakeCoordinator) {
	t.Helper()
	rt := &codexRuntime{fakeRuntime: newFakeRuntime(), servers: make(map[runtime.ID]*codexmock.Server)}
	e := newTestEnv(t, func(cfg *Config) {
		cfg.ServerBinary = fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")
		cfg.Runtime = rt
		for _, opt := range opts {
			opt(cfg)
		}
	})
	e.rt = rt.fakeRuntime
	coord, _ := withCoordination(t, e)
	return e, rt, coord
}

func TestStandardCodexRunsThroughItsAppServer(t *testing.T) {
	t.Parallel()
	e, rt, coord := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, bridge := rt.bridge(t, 1)
	if want := codexapp.BridgeCommand(coordtransport.BinaryPath); !slices.Equal(bridge.argv, want) {
		t.Fatalf("bridge argv = %v, want %v", bridge.argv, want)
	}
	dialed(t, srv, 1)

	srv.StartThread("title", true, "")
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("title", "active")
	srv.SetStatus("thread-1", "active")
	srv.SetStatus("thread-1", "idle")
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	waitFor(t, "the recorded session", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.HarnessSessionID == "thread-1"
	})
	coord.mu.Lock()
	opened := slices.Clone(coord.opened)
	coord.mu.Unlock()
	if !slices.Equal(opened, []domain.RunID{run.ID}) {
		t.Fatalf("sessions opened = %v, want the swarm baseline taken once for %s", opened, run.ID)
	}

	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "also add a test"}, false, nil); err != nil {
		t.Fatalf("Inject: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if !e.sched.Wakeable(run.ID) || !e.sched.InTurn(run.ID) {
		t.Fatal("a connected Standard Codex session is not wakeable mid-turn")
	}
	if err := e.sched.Wake(t.Context(), run.ID, "Cloudfield has 1 unacknowledged inbox item(s)."); err != nil {
		t.Fatalf("Wake: %v", err)
	}
	if got := promptTexts(t, srv.Requests("turn/start")); !slices.Equal(got, []string{"also add a test"}) {
		t.Fatalf("turn/start inputs = %q", got)
	}
	if got := promptTexts(t, srv.Requests("turn/steer")); len(got) != 1 || !strings.HasPrefix(got[0], "Cloudfield has 1") {
		t.Fatalf("turn/steer inputs = %q, want the mail notice", got)
	}
	e.pty.mu.Lock()
	injects, annotations := len(e.pty.injects), slices.Clone(e.pty.annotations)
	e.pty.mu.Unlock()
	if injects != 0 || len(annotations) != 1 || annotations[0].name != e.member.DisplayName || annotations[0].message != "also add a test" {
		t.Fatalf("terminal injects = %d, annotations = %+v; want the message shown, not typed", injects, annotations)
	}

	if err := e.sched.Kill(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	waitFor(t, "the bridge to stop", bridge.exited)
}

func TestCodexLateOverlapWithAnnouncedMailStartsNoTurn(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("main", false, "")
	srv.SetStatus("main", "idle")
	waitFor(t, "the recorded thread", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.HarnessSessionID == "main"
	})
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "start"}, false, nil); err != nil {
		t.Fatal(err)
	}
	srv.FailSteers()
	prompt := protocol.CoordInboxContext(1) + protocol.CoordOverlapContext("[]")
	if err := e.sched.Wake(t.Context(), run.ID, prompt); !errors.Is(err, domain.ErrPromptNotSent) {
		t.Fatalf("late overlap: %v", err)
	}
	if got := promptTexts(t, srv.Requests("turn/start")); !slices.Equal(got, []string{"start"}) {
		t.Fatalf("late overlap started a turn: %q", got)
	}
}

// A person's message reaches a Standard Codex agent through its app-server
// only once taken, and reads delivered once sent; one the store does not let
// go, as one taken already, is not sent.
func TestStandardCodexSendsAMessageOnlyOnceTaken(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "idle")
	waitFor(t, "the recorded session", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.HarnessSessionID == "thread-1"
	})
	taken := e.sending(t, run.ID, "taken elsewhere")
	if ok, err := e.db.TakeRoomMessage(t.Context(), taken); err != nil || !ok {
		t.Fatalf("take = (%v, %v)", ok, err)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "taken elsewhere", MessageID: taken}, false, nil); !errors.Is(err, acphost.ErrNotTaken) {
		t.Fatalf("Inject of a message taken already = %v, want acphost.ErrNotTaken", err)
	}
	sent := e.sending(t, run.ID, "also add a test")
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "also add a test", MessageID: sent}, false, nil); err != nil {
		t.Fatalf("Inject: %v", err)
	}
	if got := promptTexts(t, srv.Requests("turn/start")); !slices.Equal(got, []string{"also add a test"}) {
		t.Fatalf("turn/start inputs = %q, want the taken message alone", got)
	}
	if m, err := e.db.GetRoomMessage(t.Context(), sent); err != nil || m.AgentDelivery != store.AgentDelivered {
		t.Fatalf("the sent message is %+v, %v; want it delivered", m, err)
	}
}

// A restarted server reattaches to the app-server its terminal kept, and
// sends to its conversation only once it is the one loaded there.
func TestRecoveredStandardCodexReattachesToItsAppServer(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "active")
	srv.SetStatus("thread-1", "idle")
	waitFor(t, "the recorded session", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.HarnessSessionID == "thread-1"
	})
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// The terminal opened a newer thread the old server never saw.
	srv.LoadThread("thread-2", false, "", 9)

	cfg := e.cfg
	cfg.PTY = newFakePTY()
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	rt.bridge(t, 2)
	dialed(t, srv, 2)
	waitFor(t, "the reattached client", func() bool { return s2.Wakeable(run.ID) })
	if err := s2.Wake(t.Context(), run.ID, "mail"); !errors.Is(err, codexapp.ErrNoConversation) {
		t.Fatalf("Wake with two conversations loaded = %v, want codexapp.ErrNoConversation", err)
	}
	srv.SetStatus("thread-2", "notLoaded")
	if err := s2.Wake(t.Context(), run.ID, "mail"); err != nil {
		t.Fatalf("Wake: %v", err)
	}
	var start struct {
		ThreadID string `json:"threadId"`
	}
	starts := srv.Requests("turn/start")
	if len(starts) != 1 || json.Unmarshal(starts[0], &start) != nil || start.ThreadID != "thread-1" {
		t.Fatalf("turn/start = %s, want one on the recorded thread-1", starts)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
}

func TestCodexMailWaitsForPause(t *testing.T) {
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "active")
	srv.SetStatus("thread-1", "idle")
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	entry := e.entryOf(run.ID)
	if !entry.lifecycleMu.TryLock() {
		t.Fatal("busy session")
	}
	err := e.sched.Wake(t.Context(), run.ID, "unread mail")
	entry.lifecycleMu.Unlock()
	if !errors.Is(err, domain.ErrPromptNotSent) {
		t.Fatalf("wake during pause = %v", err)
	}
	if err := e.sched.Wake(t.Context(), run.ID, "unread mail"); err != nil {
		t.Fatal(err)
	}
}

// Mail a terminal's turn takes while the run shows a question does not
// answer it; the member's own message does.
func TestStandardCodexKeepsAQuestionThroughAMailTurn(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "active")
	srv.SetStatus("thread-1", "idle")
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if err := e.sched.ReportNeedsInput(t.Context(), run.ID, "needs-input-1", "which region?", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the question", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.Reason == heldQuestion
	})

	if err := e.sched.Wake(t.Context(), run.ID, "unread mail"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the mail turn's working report", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID].agentReport.State == agentstatus.Working
	})
	srv.EndTurn("thread-1", "completed")
	waitFor(t, "the mail turn's end", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID].agentReport.State == agentstatus.Idle
	})
	if r, err := e.db.GetRun(t.Context(), run.ID); err != nil || r.Status != domain.RunNeedsAttention || r.Reason != heldQuestion {
		t.Fatalf("run = %+v, %v; want the question kept through the mail turn", r, err)
	}

	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "us-east"}, false, nil); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if reason := e.idleReason(run.ID); reason != "" {
		t.Fatalf("idle reason %q after the answer reached Codex, want none", reason)
	}
}

// A Standard Codex subsession's finished turn forwards the last agent
// message of its thread. A turn cut off with Esc forwards nothing.
func TestStandardCodexChildForwardsItsLastMessage(t *testing.T) {
	shortProvisionalGrace(t)
	e, rt, coord := newCodexEnv(t)
	parent, _ := e.launchFake(t, "parent")
	child := launchChildRun(t, e, parent, "codex", domain.LaunchTUI)
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	waitFor(t, "the connected client", func() bool { return e.sched.Wakeable(child.ID) })
	prompt := func() {
		t.Helper()
		if _, err := e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
			t.Fatal(err)
		}
		e.waitAgentWorking(t, child.ID)
	}
	prompt()
	srv.EndTurn("thread-1", "interrupted", "looking")
	e.waitStoreStatus(t, child.ID, domain.RunNeedsAttention)
	time.Sleep(provisionalGrace * 3 / 2)
	if calls := coord.provisionalReports(); len(calls) != 0 {
		t.Fatalf("provisional reports %+v after a turn cut off, want none", calls)
	}
	prompt()
	srv.EndTurn("thread-1", "completed", "pong")
	waitFor(t, "the thread's last message at the parent", func() bool {
		calls := coord.provisionalReports()
		return len(calls) == 1 && calls[0].run == child.ID && calls[0].message == "pong"
	})
}

// A Standard Codex turn cut off with Esc is not asked for a report, nor is one
// with no agent message, as a !command or /compact lists. A turn the agent
// answered without a report is asked once, in a turn its app-server starts,
// and a parent gets the asked turn's message.
func TestStandardCodexTurnWithoutAReportIsAskedOnce(t *testing.T) {
	shortProvisionalGrace(t)
	e, rt, coord := newCodexEnv(t)
	coord.remind = e.sched.Wake
	parent, _ := e.launchFake(t, "parent")
	child := launchChildRun(t, e, parent, "codex", domain.LaunchTUI)
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	waitFor(t, "the connected client", func() bool { return e.sched.Wakeable(child.ID) })
	prompt := func() *domain.Run {
		t.Helper()
		if _, err := e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
			t.Fatal(err)
		}
		e.waitAgentWorking(t, child.ID)
		return e.waitStoreStatus(t, child.ID, domain.RunRunning)
	}

	prompt()
	srv.EndTurn("thread-1", "interrupted", "looking")
	e.waitStoreStatus(t, child.ID, domain.RunNeedsAttention)
	prompt()
	srv.EndTurn("thread-1", "completed")
	e.waitStoreStatus(t, child.ID, domain.RunNeedsAttention)

	working := prompt()
	srv.EndTurn("thread-1", "completed", "pong")
	waitFor(t, "the reminder's turn", func() bool { return len(srv.Requests("turn/start")) == 4 })
	if r := e.waitStoreStatus(t, child.ID, domain.RunRunning); r.StatusSeq != working.StatusSeq {
		t.Fatalf("status seq %d once reminded, want %d: the asked turn's end is not shown", r.StatusSeq, working.StatusSeq)
	}
	srv.EndTurn("thread-1", "completed", "reported")
	e.waitStoreStatus(t, child.ID, domain.RunNeedsAttention)
	want := []string{"say pong", "say pong", "say pong", reminderPrefix + " (answered, waiting, needs-input, blocked, success or failure) before ending the turn."}
	if got := promptTexts(t, srv.Requests("turn/start")); !slices.Equal(got, want) {
		t.Fatalf("turn/start inputs = %q, want %q", got, want)
	}
	waitFor(t, "the asked turn's message at the parent", func() bool {
		calls := coord.provisionalReports()
		return len(calls) > 0 && calls[len(calls)-1].run == child.ID && calls[len(calls)-1].message == "pong"
	})
}

// The asked turn completed, so a parent gets its message even when the
// reminder's turn is cut off with Esc or fails.
func TestStandardCodexAskedTurnForwardsWhenItsReminderDoesNotFinish(t *testing.T) {
	shortProvisionalGrace(t)
	for name, end := range map[string]func(*codexmock.Server){
		"cut off": func(srv *codexmock.Server) { srv.EndTurn("thread-1", "interrupted") },
		"failed":  func(srv *codexmock.Server) { srv.SetStatus("thread-1", "systemError") },
	} {
		t.Run(name, func(t *testing.T) {
			e, rt, coord := newCodexEnv(t)
			coord.remind = e.sched.Wake
			parent, _ := e.launchFake(t, "parent")
			child := launchChildRun(t, e, parent, "codex", domain.LaunchTUI)
			srv, _ := rt.bridge(t, 1)
			dialed(t, srv, 1)
			srv.StartThread("thread-1", false, "")
			waitFor(t, "the connected client", func() bool { return e.sched.Wakeable(child.ID) })
			if _, err := e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
				t.Fatal(err)
			}
			e.waitAgentWorking(t, child.ID)
			srv.EndTurn("thread-1", "completed", "pong")
			waitFor(t, "the reminder's turn", func() bool { return len(srv.Requests("turn/start")) == 2 })
			end(srv)
			e.waitStoreStatus(t, child.ID, domain.RunNeedsAttention)
			waitFor(t, "the asked turn's message at the parent", func() bool {
				calls := coord.provisionalReports()
				return len(calls) == 1 && calls[0].run == child.ID && calls[0].message == "pong"
			})
		})
	}
}

// A turn that starts before the reminder is sent, as a follow-up queued in the
// terminal does, is not asked about the turn before it: that turn's end is
// shown, and the new turn is asked for its own report at its end.
func TestStandardCodexReminderJoinsNoLaterTurn(t *testing.T) {
	shortProvisionalGrace(t)
	e, rt, coord := newCodexEnv(t)
	parent, _ := e.launchFake(t, "parent")
	child := launchChildRun(t, e, parent, "codex", domain.LaunchTUI)
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	waitFor(t, "the connected client", func() bool { return e.sched.Wakeable(child.ID) })
	var followUp sync.Once
	reminded := make(chan error, 2)
	coord.remind = func(ctx context.Context, run domain.RunID, reminder string) error {
		followUp.Do(func() {
			if _, err := e.sched.Inject(ctx, run, e.member.ID, domain.AgentPrompt{Text: "say ping"}, false, nil); err != nil {
				t.Errorf("Inject: %v", err)
			}
		})
		err := e.sched.Wake(ctx, run, reminder)
		reminded <- err
		return err
	}
	if _, err := e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatal(err)
	}
	e.waitAgentWorking(t, child.ID)

	srv.EndTurn("thread-1", "completed", "pong")
	waitFor(t, "the asked turn's reminder", func() bool { return len(reminded) == 1 })
	if err := <-reminded; err == nil {
		t.Fatalf("the reminder was sent into the follow-up's turn: turn/steer = %s", srv.Requests("turn/steer"))
	}
	srv.EndTurn("thread-1", "completed", "ping")
	waitFor(t, "the follow-up's reminder", func() bool { return len(reminded) == 1 })
	if err := <-reminded; err != nil {
		t.Fatalf("the follow-up's reminder: %v", err)
	}
	srv.EndTurn("thread-1", "completed", "reported")
	e.waitStoreStatus(t, child.ID, domain.RunNeedsAttention)
	want := []string{"say pong", "say ping", reminderPrefix + " (answered, waiting, needs-input, blocked, success or failure) before ending the turn."}
	if got := promptTexts(t, srv.Requests("turn/start")); !slices.Equal(got, want) {
		t.Fatalf("turn/start inputs = %q, want %q", got, want)
	}
	waitFor(t, "the follow-up's message at the parent", func() bool {
		calls := coord.provisionalReports()
		return len(calls) > 0 && calls[len(calls)-1].run == child.ID && calls[len(calls)-1].message == "ping"
	})
}

// A restarted server finds a Standard Codex thread idle after a turn nobody
// reported. No turn ends there, so the session is not asked.
func TestRecoveredStandardCodexIsNotAskedForAnOldTurn(t *testing.T) {
	t.Parallel()
	e, rt, coord := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	waitFor(t, "the connected client", func() bool { return e.sched.Wakeable(run.ID) })
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatal(err)
	}
	e.waitAgentWorking(t, run.ID)
	srv.EndTurn("thread-1", "completed", "pong")
	waitFor(t, "the turn's end", func() bool { return len(coord.idleWakeRuns()) == 2 })
	reads := len(srv.Requests("thread/turns/list"))
	binDir := e.sched.coordinationSeam().binDir
	if err := e.sched.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	cfg := e.cfg
	cfg.PTY = newFakePTY()
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	s2.UseCoordination(coord, binDir)
	coord.remind = s2.Wake
	startScheduler(t, s2)
	waitFor(t, "the idle thread's report", func() bool { return len(coord.idleWakeRuns()) == 3 })
	if starts := srv.Requests("turn/start"); len(starts) != 1 {
		t.Fatalf("turn/start = %s, want the member's prompt only", starts)
	}
	if got := len(srv.Requests("thread/turns/list")); got != reads {
		t.Fatalf("thread/turns/list read %d times after the restart, want no read of a thread no turn ended on", got-reads)
	}
}

// A bridge whose attachment is lost while the terminal goes on is replaced.
func TestStandardCodexReconnectsALostBridge(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, bridge := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	waitFor(t, "the connected client", func() bool { return e.sched.Wakeable(run.ID) })
	_ = bridge.agentOut.Close()
	rt.bridge(t, 2)
	dialed(t, srv, 2)
	waitFor(t, "the reconnected client", func() bool { return e.sched.Wakeable(run.ID) })
	waitFor(t, "a record of the lost bridge even after reconnect", func() bool {
		last := e.sched.LastInterruption(run.ID, true)
		return last != nil && strings.Contains(last.Reason, "Codex app-server")
	})
	if err := e.sched.Wake(t.Context(), run.ID, "mail"); err != nil {
		t.Fatalf("Wake after the reconnect: %v", err)
	}
}

func TestCodexQuitReportsOnlyTheTerminalExit(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, bridge := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	waitFor(t, "connected client", func() bool { return e.sched.Wakeable(run.ID) })
	sub := e.subscribe(t)
	rt.mu.Lock()
	rt.startErr = errors.New("the app-server stopped")
	rt.mu.Unlock()
	e.rt.mu.Lock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, supervisorStateFile) {
			return 0, "exited 0\n", nil
		}
		return 0, "", nil
	}
	e.rt.mu.Unlock()
	_ = bridge.agentOut.Close()
	note := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload)
	if !strings.Contains(note.Message, "exited with code 0") {
		t.Fatalf("first note after quitting Codex: %q", note.Message)
	}
}

func TestStandardCodexBridgeRunsFromTheContainersServerPath(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, bridge := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	waitFor(t, "the connected client", func() bool { return e.sched.Wakeable(run.ID) })
	_ = bridge.agentOut.Close()
	_, restarted := rt.bridge(t, 2)
	if want := codexapp.BridgeCommand(coordtransport.BinaryPath); !slices.Equal(restarted.argv, want) {
		t.Fatalf("restarted bridge argv = %v, want %v", restarted.argv, want)
	}
}

// A connect that fails while the run is paused is retried when it resumes.
func TestStandardCodexConnectsAfterAPause(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	rt.mu.Lock()
	rt.startErr = errors.New("container is paused")
	rt.mu.Unlock()
	run, _ := e.launchOn(t, "codex")
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	rt.startErr = nil
	rt.mu.Unlock()
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	waitFor(t, "the connected client", func() bool { return e.sched.Wakeable(run.ID) })
}

func TestStandardCodexWithoutItsAppServerShowsWhy(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	rt.startErr = errors.New("no such container")
	run, _ := e.launchOn(t, "codex")
	parked := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if !strings.Contains(parked.Reason, "codex app-server unavailable: start the bridge: no such container") {
		t.Fatalf("reason = %q", parked.Reason)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); !errors.Is(err, codexapp.ErrNoConversation) {
		t.Fatalf("Inject without the app-server = %v, want codexapp.ErrNoConversation", err)
	}
	e.pty.mu.Lock()
	defer e.pty.mu.Unlock()
	if len(e.pty.injects) != 0 {
		t.Fatalf("terminal injects = %+v, want nothing typed", e.pty.injects)
	}
}

// A message to a connected Standard Codex session reaches only the one main
// conversation its app-server has loaded, and is refused, typing nothing,
// with none or two. A connection that failed is dialed again for the next
// message.
func TestStandardCodexSendsChatOnlyToItsOneMainConversation(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, bridge := rt.bridge(t, 1)
	dialed(t, srv, 1)
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	entry.agentStartedAt = time.Now().Add(-heldCodexWait)
	e.sched.mu.Unlock()
	inject := func(text string) error {
		_, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: text}, false, nil)
		return err
	}
	if err := inject("before any conversation"); !errors.Is(err, codexapp.ErrNoConversation) {
		t.Fatalf("Inject before the terminal opened a conversation = %v, want codexapp.ErrNoConversation", err)
	}
	srv.StartThread("thread-1", false, "")
	srv.LoadThread("thread-2", false, "", 9)
	if err := inject("which one"); !errors.Is(err, codexapp.ErrNoConversation) {
		t.Fatalf("Inject with two conversations loaded = %v, want codexapp.ErrNoConversation", err)
	}
	srv.SetStatus("thread-2", "notLoaded")
	if err := inject("now"); err != nil {
		t.Fatalf("Inject to the one conversation: %v", err)
	}
	srv.EndTurn("thread-1", "completed")
	rt.mu.Lock()
	rt.startErr = errors.New("no such container")
	rt.mu.Unlock()
	_ = bridge.agentOut.Close()
	waitFor(t, "the failed reconnect", func() bool { return !e.sched.Wakeable(run.ID) })
	time.Sleep(2 * appServerReconnectDelay)
	rt.mu.Lock()
	rt.startErr = nil
	rt.mu.Unlock()
	if err := inject("after the reconnect failed"); err != nil {
		t.Fatalf("Inject after a failed reconnect: %v", err)
	}
	if got := promptTexts(t, srv.Requests("turn/start")); !slices.Equal(got, []string{"now", "after the reconnect failed"}) {
		t.Fatalf("turn/start inputs = %q", got)
	}
	e.pty.mu.Lock()
	defer e.pty.mu.Unlock()
	if len(e.pty.injects) != 0 {
		t.Fatalf("terminal injects = %+v, want nothing typed", e.pty.injects)
	}
}

// Within the wait from its start, a connected Codex with two main
// conversations, or whose conversations cannot be read, refuses a message at
// once and holds nothing, even when a later read would find one.
func TestAStartingCodexRefusesAtOnceWithTwoConversationsOrAFailedRead(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		loaded func(*codexmock.Server)
		reason string
	}{
		"two conversations": {func(srv *codexmock.Server) {
			srv.StartThread("thread-1", false, "")
			srv.LoadThread("thread-2", false, "", 9)
		}, "could not identify one main Codex conversation"},
		"a failed read": {func(srv *codexmock.Server) {
			srv.StartThread("thread-1", false, "")
			srv.FailReads(map[string]any{"code": -32001, "message": "failed to read thread"})
		}, "Codex answered error -32001"},
		"two conversations, then one": {func(srv *codexmock.Server) {
			srv.StartThread("thread-1", false, "")
			srv.LoadThread("thread-2", false, "", 9)
			srv.UnloadAfterNextList("thread-2")
		}, "could not identify one main Codex conversation"},
		"a failed read, then one": {func(srv *codexmock.Server) {
			srv.StartThread("thread-1", false, "")
			srv.FailNextRead(map[string]any{"code": -32001, "message": "failed to read thread"})
		}, "Codex answered error -32001"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, _ := newCodexEnv(t)
			run, _ := e.launchOn(t, "codex")
			srv, _ := rt.bridge(t, 1)
			dialed(t, srv, 1)
			_, send := roomSender(t, e, run, func(cfg *collab.Config) { cfg.Awaiting, cfg.TakeBackHeld = e.sched.Awaiting, e.sched.TakeBackHeld })
			c.loaded(srv)
			result, err := send("hello", false)
			if err != nil {
				t.Fatalf("post: %v", err)
			}
			if !e.sched.codexWaits(run.ID) {
				t.Fatal("the message was sent after the wait from the agent's start")
			}
			m, err := e.db.GetRoomMessage(t.Context(), result.Message.ID)
			if err != nil {
				t.Fatal(err)
			}
			if result.Outcome == acphost.OutcomeQueued || m.State != store.RoomMessageNotSent || m.Failure == nil || !strings.Contains(m.Failure.Message, c.reason) {
				t.Fatalf("post = outcome %q, stored %s %+v; want not sent at once: %s", result.Outcome, m.State, m.Failure, c.reason)
			}
			if got := e.sched.Awaiting(run.ID, m.ID); got != "" {
				t.Fatalf("the message is held for %q, want nothing held", got)
			}
			if starts := srv.Requests("turn/start"); len(starts) != 0 {
				t.Fatalf("turn/start = %s, want none", starts)
			}
		})
	}
}

// Within the wait from its start, a message to a Codex with one main
// conversation is sent on the one read that found it.
func TestAStartingCodexSendsOnOneReadOfItsConversations(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	_, send := roomSender(t, e, run, func(cfg *collab.Config) { cfg.Awaiting, cfg.TakeBackHeld = e.sched.Awaiting, e.sched.TakeBackHeld })
	srv.StartThread("thread-1", false, "")
	lists := len(srv.Requests("thread/loaded/list"))
	if _, err := send("hello", false); err != nil {
		t.Fatalf("post: %v", err)
	}
	if !e.sched.codexWaits(run.ID) {
		t.Fatal("the message was sent after the wait from the agent's start")
	}
	if got := promptTexts(t, srv.Requests("turn/start")); !slices.Equal(got, []string{"hello"}) {
		t.Fatalf("turn/start inputs = %q, want the message", got)
	}
	if n := len(srv.Requests("thread/loaded/list")) - lists; n != 1 {
		t.Fatalf("thread/loaded/list = %d reads for the message, want 1", n)
	}
}

// Messages sent while a started Codex is still loading its conversation
// wait for it, in order, and are then sent through its app-server.
func TestMessagesToACodexLoadingItsConversationWaitForIt(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	_, post := heldRoom(t, e, run.ID)
	ids := []string{post("first"), post("second")}
	for _, id := range ids {
		waitCause(t, e, id, store.CauseSandbox, store.AgentQueued)
	}
	srv.StartThread("thread-1", false, "")
	for _, id := range ids {
		waitCause(t, e, id, "", store.AgentDelivered)
	}
	if got := promptTexts(t, append(srv.Requests("turn/start"), srv.Requests("turn/steer")...)); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("turns and steers = %q, want both messages in order", got)
	}
	if typed := e.pty.injected(); len(typed) != 0 {
		t.Fatalf("terminal injects = %+v, want nothing typed", typed)
	}
}

// A Codex agent the server starts in a terminal that booted a shell runs on
// its app-server, whether or not the start's answer arrives, and also as a
// server that restarts finds it; no message is then typed.
func TestAStandardCodexStartedOverAShellIsManagedHoweverItsStartEnds(t *testing.T) {
	t.Parallel()
	e, rt, coord := newCodexEnv(t)
	sup := &fakeSupervisor{coord: coord, faults: []string{"lost"}}
	e.rt.execHandler = sup.exec
	run, _ := e.launchOn(t, "codex")
	sup.run = run.ID
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "idle")
	waitFor(t, "the recorded session", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.HarnessSessionID == "thread-1"
	})
	sup.setState("exited 0\n")
	if err := e.sched.TerminalChanged(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	e.waitNotRunning(t, e.sched, run.ID, "the agent exited with code 0")
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	entry.appServer = false
	e.sched.mu.Unlock()
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err == nil {
		t.Fatal("Resume whose start lost its answer succeeded")
	}
	inject := func(s *Scheduler) {
		t.Helper()
		_, _ = s.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil)
	}
	inject(e.sched)
	e.sched.mu.Lock()
	entry.appServer = false
	sidecarErr := e.sched.writeSidecar(entry.sidecar())
	e.sched.mu.Unlock()
	if sidecarErr != nil {
		t.Fatal(sidecarErr)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	pty := newFakePTY()
	cfg.PTY = pty
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	waitFor(t, "the recovered session", func() bool {
		s2.mu.Lock()
		defer s2.mu.Unlock()
		return s2.runs[run.ID] != nil
	})
	inject(s2)
	if typed := append(e.pty.injected(), pty.injected()...); len(typed) != 0 {
		t.Fatalf("terminal injects = %+v, want nothing typed", typed)
	}
}

// A restarted server takes a Codex terminal for one on its app-server only
// where its record or its last start command says so, not for one an older
// server started without it.
func TestARecoveredCodexTerminalStartedWithoutItsAppServerIsNotManaged(t *testing.T) {
	t.Parallel()
	e, _, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	entry.appServer = false
	sidecarErr := e.sched.writeSidecar(entry.sidecar())
	e.sched.mu.Unlock()
	if sidecarErr != nil {
		t.Fatal(sidecarErr)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	waitFor(t, "the recovered session", func() bool {
		s2.mu.Lock()
		defer s2.mu.Unlock()
		return s2.runs[run.ID] != nil
	})
	s2.mu.Lock()
	managed := s2.runs[run.ID].appServer
	s2.mu.Unlock()
	if managed {
		t.Fatal("a terminal no start ran on its app-server was taken for a managed one")
	}
}

// Only a Codex terminal is managed after a restart, whatever another
// agent's start command holds.
func TestARecoveredTerminalOfAnotherAgentIsNotManaged(t *testing.T) {
	t.Parallel()
	e, _, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "claude")
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	sc := entry.sidecar()
	e.sched.mu.Unlock()
	if sc.CoordDir == "" {
		t.Fatal("the session records no session directory")
	}
	if err := os.WriteFile(filepath.Join(sc.CoordDir, coordtransport.NextCommandName), []byte("# n\nclaude codex-app-server\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	waitFor(t, "the recovered session", func() bool {
		s2.mu.Lock()
		defer s2.mu.Unlock()
		return s2.runs[run.ID] != nil
	})
	s2.mu.Lock()
	managed := s2.runs[run.ID].appServer
	s2.mu.Unlock()
	if managed {
		t.Fatal("a Claude Code terminal was taken for a managed Codex one")
	}
}

// A Codex agent started over a shell with no connection connects although
// the start's answer is lost, and takes messages through it.
func TestAStandardCodexStartWithALostAnswerConnects(t *testing.T) {
	t.Parallel()
	for _, fault := range []string{"lost", "lost unread"} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			startWithALostAnswer(t, fault)
		})
	}
}

func startWithALostAnswer(t *testing.T, fault string) {
	e, rt, coord := newCodexEnv(t)
	sup := &fakeSupervisor{coord: coord, faults: []string{fault}}
	e.rt.execHandler = sup.exec
	run, _ := e.launchOn(t, "codex")
	sup.run = run.ID
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "idle")
	waitFor(t, "the recorded session", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.HarnessSessionID == "thread-1"
	})
	sup.setState("exited 0\n")
	if err := e.sched.TerminalChanged(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	e.waitNotRunning(t, e.sched, run.ID, "the agent exited with code 0")
	// As a terminal that booted a shell, with no connection.
	e.sched.appServer.disconnect(run.ID)
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err == nil {
		t.Fatal("Resume whose start lost its answer succeeded")
	}
	sup.mu.Lock()
	sup.unread = false
	sup.mu.Unlock()
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); err != nil {
		t.Fatalf("Inject after the start lost its answer: %v", err)
	}
	if fault == "lost unread" {
		// The record still says the agent is not running, so the message
		// waits until a person starts the agent again.
		_ = e.sched.Resume(t.Context(), run.ID, e.member.ID)
	}
	waitFor(t, "the message through the app-server", func() bool {
		return slices.Equal(promptTexts(t, srv.Requests("turn/start")), []string{"hello"})
	})
}

// Messages held while a Standard Codex agent was not running stay held,
// and can be taken back, until the agent's restart connects to its
// app-server, which then takes them in order; nothing is typed. The
// restart attaches to the app-server also where the terminal last booted a
// shell.
func TestAStartedStandardCodexAgentTakesItsHeldMessagesThroughItsAppServer(t *testing.T) {
	t.Parallel()
	e, rt, coord := newCodexEnv(t)
	sup := &fakeSupervisor{coord: coord}
	e.rt.execHandler = sup.exec
	run, _ := e.launchOn(t, "codex")
	sup.run = run.ID
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "idle")
	waitFor(t, "the recorded session", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.HarnessSessionID == "thread-1"
	})
	sup.setState("exited 0\n")
	if err := e.sched.TerminalChanged(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	e.waitNotRunning(t, e.sched, run.ID, "the agent exited with code 0")
	entry := e.entryOf(run.ID)
	e.sched.mu.Lock()
	entry.appServer = false
	e.sched.mu.Unlock()
	var d delivery
	ids := map[string]string{}
	for _, text := range []string{"first", "taken back", "second"} {
		ids[text] = e.sending(t, run.ID, text)
		outcome, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: text, MessageID: ids[text]}, false, d.of(text))
		if err != nil || outcome != acphost.OutcomeQueued {
			t.Fatalf("Inject(%q) = %q, %v; want it queued", text, outcome, err)
		}
	}
	hold := make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(release)
	rt.mu.Lock()
	rt.hold = hold
	rt.mu.Unlock()
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	time.Sleep(2 * appServerReconnectDelay)
	if _, settled := d.got("first"); settled || !e.sched.TakeBackHeld(run.ID, ids["taken back"]) {
		t.Fatal("the messages left the hold before the app-server connected")
	}
	rt.mu.Lock()
	rt.hold = nil
	rt.mu.Unlock()
	release()
	waitFor(t, "the held messages settled", func() bool {
		_, one := d.got("first")
		_, two := d.got("second")
		return one && two
	})
	for _, text := range []string{"first", "second"} {
		if err, _ := d.got(text); err != nil {
			t.Fatalf("the held message %q: %v", text, err)
		}
	}
	if got := promptTexts(t, append(srv.Requests("turn/start"), srv.Requests("turn/steer")...)); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("turns and steers = %q, want the held messages in order", got)
	}
	if typed := e.pty.injected(); len(typed) != 0 {
		t.Fatalf("terminal injects = %+v, want nothing typed", typed)
	}
}

// heldAcrossARestart holds texts for a Standard Codex session whose agent
// exited, and starts the agent again, with every bridge held from starting
// until the test ends where held is set. before runs on its app-server
// first. It returns each text's room message.
func heldAcrossARestart(t *testing.T, held bool, before func(*codexmock.Server), texts ...string) (*testEnv, domain.RunID, *delivery, map[string]string) {
	t.Helper()
	e, rt, coord := newCodexEnv(t)
	sup := &fakeSupervisor{coord: coord}
	e.rt.execHandler = sup.exec
	run, _ := e.launchOn(t, "codex")
	sup.run = run.ID
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	srv.SetStatus("thread-1", "idle")
	waitFor(t, "the recorded session", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.HarnessSessionID == "thread-1"
	})
	sup.setState("exited 0\n")
	if err := e.sched.TerminalChanged(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	e.waitNotRunning(t, e.sched, run.ID, "the agent exited with code 0")
	d, ids := &delivery{}, map[string]string{}
	for _, text := range texts {
		ids[text] = e.sending(t, run.ID, text)
		if outcome, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: text, MessageID: ids[text]}, false, d.of(text)); err != nil || outcome != acphost.OutcomeQueued {
			t.Fatalf("Inject(%q) = %q, %v; want it queued", text, outcome, err)
		}
	}
	if held {
		hold := make(chan struct{})
		t.Cleanup(func() { close(hold) })
		rt.mu.Lock()
		rt.hold = hold
		rt.mu.Unlock()
	}
	if before != nil {
		before(srv)
	}
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	return e, run.ID, d, ids
}

// Messages still held when the wait for Codex's connection ends are not
// sent, even where a frozen app-server answered just before, and each is
// settled with the wait, not after a read of its own.
func TestNoHeldCodexMessageIsSentAfterTheWaitEnds(t *testing.T) {
	wait := heldCodexWait
	heldCodexWait = 3 * time.Second
	t.Cleanup(func() { heldCodexWait = wait })
	var srv *codexmock.Server
	// The new connection's dial and the wait each list once.
	_, _, d, _ := heldAcrossARestart(t, false, func(s *codexmock.Server) { srv = s; s.SilentLists(2) }, "one", "two", "three")
	deadline := time.Now().Add(heldCodexWait + 2*time.Second)
	for _, text := range []string{"one", "two", "three"} {
		for {
			if _, settled := d.got(text); settled {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the held message %q was not settled with the wait", text)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err, _ := d.got(text); !errors.Is(err, domain.ErrPromptNotSent) {
			t.Fatalf("the held message %q: %v, want it not sent", text, err)
		}
	}
	if starts := srv.Requests("turn/start"); len(starts) != 0 {
		t.Fatalf("turn/start = %s, want none after the wait", starts)
	}
}

// Once the wait for Codex's connection ends, every message still held is
// settled at once, not after a further wait each.
func TestHeldCodexMessagesSettleTogetherWhenTheWaitEnds(t *testing.T) {
	wait := heldCodexWait
	heldCodexWait = time.Second
	t.Cleanup(func() { heldCodexWait = wait })
	_, _, d, _ := heldAcrossARestart(t, true, nil, "one", "two", "three")
	waitFor(t, "the held messages settled", func() bool {
		_, settled := d.got("three")
		return settled
	})
	for _, text := range []string{"one", "two", "three"} {
		if err, _ := d.got(text); !errors.Is(err, codexapp.ErrNoConversation) {
			t.Fatalf("the held message %q: %v, want codexapp.ErrNoConversation", text, err)
		}
	}
}

// While a held message waits for Codex's connection it still waits for the
// sandbox, and so does one sent behind it.
func TestAHeldCodexMessageWaitsForTheSandboxUntilTheConnection(t *testing.T) {
	t.Parallel()
	e, run, d, ids := heldAcrossARestart(t, true, nil, "first")
	time.Sleep(2 * appServerReconnectDelay)
	behind := e.sending(t, run, "behind")
	if outcome, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "behind", MessageID: behind}, false, d.of("behind")); err != nil || outcome != acphost.OutcomeQueued {
		t.Fatalf("Inject behind the held message = %q, %v; want it queued", outcome, err)
	}
	if got := e.sched.Awaiting(run, ids["first"]); got != store.CauseSandbox {
		t.Fatalf("the held message waits for %q, want the sandbox", got)
	}
	if got := e.sched.Awaiting(run, behind); got != store.CauseSandbox {
		t.Fatalf("the message behind it waits for %q, want the sandbox", got)
	}
}

// A message the record took for one to a shell finds the agent started and
// nothing held: it is not held, where nothing would hand it over, but sent.
func TestAMessageToAStartedCodexAgentStartsNoHold(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	held, err := e.sched.holdPrompt(t.Context(), e.entryOf(run.ID), e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil)
	if err != nil || held {
		t.Fatalf("holdPrompt for a started agent = %v, %v; want it not held", held, err)
	}
}

// A server that stops does not wait for a held message's connection.
func TestTheServerStopsWhileAHeldCodexMessageWaits(t *testing.T) {
	t.Parallel()
	e, _, _, _ := heldAcrossARestart(t, true, nil, "waiting")
	time.Sleep(2 * appServerReconnectDelay)
	closed := make(chan error, 1)
	go func() { closed <- e.sched.Close() }()
	select {
	case <-closed:
	case <-time.After(20 * time.Second):
		t.Fatal("the server waited for the held message's connection to stop")
	}
}

func TestInterruptStopsAStandardCodexTurnAndTypesNoKeyElsewhere(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	run, _ := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	waitFor(t, "the connected client", func() bool { return e.sched.Wakeable(run.ID) })
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "add a test"}, false, nil); err != nil {
		t.Fatalf("Inject: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	sub := e.subscribe(t)
	if err := e.interrupt(t, run); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	if ev := waitTimelineEvent(t, sub, run.ID, events.TimelineNote); ev.ActorID != e.member.ID || ev.Payload.(events.TimelinePayload).Message != "sent an interrupt" {
		t.Fatalf("timeline note = %+v, want the interrupt recorded with who sent it", ev)
	}
	interrupts := srv.Requests("turn/interrupt")
	if len(interrupts) != 1 || string(interrupts[0]) != `{"threadId":"thread-1","turnId":"turn-1"}` {
		t.Fatalf("turn/interrupt = %s, want one for turn-1 of thread-1", interrupts)
	}
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)

	other, _ := e.launchOn(t, "claude")
	err := e.interrupt(t, other)
	if !errors.Is(err, ErrNoInterrupt) || !strings.Contains(err.Error(), "cloudfield attach "+string(other.ID)) {
		t.Fatalf("Interrupt of a Standard Claude Code session = %v, want ErrNoInterrupt naming cloudfield attach", err)
	}
	e.pty.mu.Lock()
	defer e.pty.mu.Unlock()
	if len(e.pty.injects) != 0 {
		t.Fatalf("terminal injects = %+v, want no key typed into a terminal", e.pty.injects)
	}
}

func TestInterruptOfAStandardCodexSessionItCannotReachGivesTheRealReason(t *testing.T) {
	t.Parallel()
	e, rt, _ := newCodexEnv(t)
	rt.startErr = errors.New("no such container")
	run, _ := e.launchOn(t, "codex")
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	sub := e.subscribe(t)
	if err := e.interrupt(t, run); !errors.Is(err, ErrAppServerUnavailable) {
		t.Fatalf("Interrupt with no app-server client = %v, want ErrAppServerUnavailable", err)
	}
	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.interrupt(t, run); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "the session is paused") {
		t.Fatalf("Interrupt of a paused session = %v, want it refused as paused", err)
	}
	e.sched.mu.Lock()
	e.sched.runs[run.ID].asleepSince = time.Now().UTC()
	e.sched.mu.Unlock()
	if err := e.interrupt(t, run); err != nil {
		t.Fatalf("Interrupt of a sleeping session = %v, want no turn to stop", err)
	}
	e.sched.mu.Lock()
	e.sched.runs[run.ID].memorySaved = 1
	e.sched.mu.Unlock()
	if err := e.interrupt(t, run); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "cloudfield resume "+string(run.ID)) {
		t.Fatalf("Interrupt of a session saved while it worked = %v, want it refused naming cloudfield resume", err)
	}
	e.sched.mu.Lock()
	e.sched.runs[run.ID].memorySaved, e.sched.runs[run.ID].activity = 0, domain.ActivityWorking
	e.sched.mu.Unlock()
	if err := e.interrupt(t, run); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "cloudfield resume "+string(run.ID)) {
		t.Fatalf("Interrupt of a working session whose failed wake dropped the guard's mark = %v, want it refused naming cloudfield resume", err)
	}
	for _, status := range []domain.RunStatus{domain.RunProvisioning, domain.RunCompleted} {
		gone := *run
		gone.Status = status
		if err := e.interrupt(t, &gone); !errors.Is(err, ErrNoLiveEnvironment) || !strings.Contains(err.Error(), "the session is "+string(status)) {
			t.Fatalf("Interrupt of a %s session = %v, want ErrNoLiveEnvironment naming its status", status, err)
		}
	}
	marker, err := e.bus.Publish(t.Context(), events.Event{
		WorkspaceID: e.ws.ID, RunID: run.ID,
		Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: "end of interrupts"},
	})
	if err != nil {
		t.Fatal(err)
	}
	recorded := 0
	for ev := waitTimelineEvent(t, sub, run.ID, events.TimelineNote); ev.ID != marker.ID; ev = waitTimelineEvent(t, sub, run.ID, events.TimelineNote) {
		if ev.Payload.(events.TimelinePayload).Message == "sent an interrupt" {
			recorded++
		}
	}
	if recorded != 1 {
		t.Fatalf("interrupts on the timeline = %d, want only the one that was not refused", recorded)
	}
}

func TestInterruptOfAStandardCodexVMTheMemoryBrakeFrozeIsRefusedUnasked(t *testing.T) {
	t.Parallel()
	fr := &frozenVMs{}
	e, rt, _ := newCodexEnv(t, func(cfg *Config) {
		cfg.Runtime = struct {
			*codexRuntime
			*frozenVMs
		}{cfg.Runtime.(*codexRuntime), fr}
		cfg.hostMemory = func() (total, available uint64, err error) { return 32 << 30, 24 << 30, nil }
	})
	run, c := e.launchOn(t, "codex")
	srv, _ := rt.bridge(t, 1)
	dialed(t, srv, 1)
	srv.StartThread("thread-1", false, "")
	waitFor(t, "the connected client", func() bool { return e.sched.Wakeable(run.ID) })
	fr.mu.Lock()
	fr.frozen = []runtime.ID{c.id}
	fr.mu.Unlock()
	if err := e.interrupt(t, run); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "froze the session's VM") {
		t.Fatalf("Interrupt of a session whose VM the memory brake froze = %v, want it refused as frozen", err)
	}
	if asked := srv.Requests("thread/turns/list"); len(asked) != 0 {
		t.Fatalf("requests to the frozen app-server = %s, want none", asked)
	}
}

func (e *testEnv) interrupt(t *testing.T, run *domain.Run) error {
	t.Helper()
	stopped, err := e.sched.Interrupt(t.Context(), run, e.member.ID)
	if err != nil {
		return err
	}
	return stopped()
}

func promptTexts(t *testing.T, params []json.RawMessage) []string {
	t.Helper()
	var out []string
	for _, raw := range params {
		var p struct {
			Input []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || len(p.Input) != 1 {
			t.Fatalf("params = %s", raw)
		}
		out = append(out, p.Input[0].Text)
	}
	return out
}
