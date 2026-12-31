package sshd

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func endRun(t *testing.T, e *testEnv) {
	t.Helper()
	if _, err := e.store.UpdateRunStatus(t.Context(), e.run.ID, domain.RunMerged, "closed", "", nil, nil); err != nil {
		t.Fatalf("end the session: %v", err)
	}
}

func call(t *testing.T, e *testEnv, member domain.MemberID, method string, params, out any) *protocol.Error {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	value, perr := e.srv.dispatch(t.Context(), member, method, raw)
	if perr != nil || out == nil {
		return perr
	}
	if err = json.Unmarshal(value, out); err != nil {
		t.Fatalf("%s result: %v", method, err)
	}
	return nil
}

// resumeChildren answers ChildService.Resume, and records the detach it
// was asked with.
type resumeChildren struct {
	ChildService
	err      error
	detached []bool
}

func (c *resumeChildren) Resume(_ context.Context, _ *domain.Run, detach bool, _ *domain.Account) error {
	c.detached = append(c.detached, detach)
	return c.err
}

// run.resume of an ended session reopens it, so it passes what run.relaunch
// passes and a launch needs: steering alone, which resumes an open session,
// is not enough.
func TestResumeOfAnEndedSessionNeedsTheLaunchCapability(t *testing.T) {
	t.Parallel()
	children := &resumeChildren{}
	e := newTestEnv(t, func(c *Config) { c.Services.Children = children })
	_, grace := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	if err := e.store.TransferRun(t.Context(), e.run.ID, grace.ID); err != nil {
		t.Fatal(err)
	}
	params := protocol.RunResumeParams{RunID: string(e.run.ID)}

	// Open, the session is hers to resume without reopening a sandbox.
	if perr := call(t, e, grace.ID, protocol.MethodRunResume, params, nil); perr != nil {
		t.Fatalf("run.resume of her open session: %+v", perr)
	}
	if calls := e.runs.Calls(); !slices.Equal(calls, []string{fmt.Sprintf("resume:%s:%s", e.run.ID, grace.ID)}) {
		t.Fatalf("scheduler calls for an open session = %v; want one resume", calls)
	}

	endRun(t, e)
	perr := call(t, e, grace.ID, protocol.MethodRunResume, params, nil)
	if perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("run.resume of the ended session without its account = %+v; want it denied as a launch on that account is", perr)
	}
	if calls := e.runs.Calls(); len(calls) != 1 || len(children.detached) != 0 {
		t.Fatalf("after the denied resume: scheduler calls %v, subsession ties settled %v; want nothing more", calls, children.detached)
	}

	if err := e.store.TransferRun(t.Context(), e.run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	children.err = fmt.Errorf("%w: its parent has ended", store.ErrConflict)
	if perr = call(t, e, e.member.ID, protocol.MethodRunResume, params, nil); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "its parent has ended") {
		t.Fatalf("run.resume of a subsession whose parent ended = %+v; want the refusal that names both ways", perr)
	}
	if calls := e.runs.Calls(); len(calls) != 1 {
		t.Fatalf("scheduler calls after the refused subsession = %v; want nothing more", calls)
	}

	children.err = nil
	params.Detach = true
	var reopened protocol.RunResult
	if perr = call(t, e, e.member.ID, protocol.MethodRunResume, params, &reopened); perr != nil {
		t.Fatalf("run.resume by the launcher: %+v", perr)
	}
	if calls := e.runs.Calls(); len(calls) != 2 || calls[1] != fmt.Sprintf("relaunch:%s:%s", e.run.ID, e.member.ID) {
		t.Fatalf("scheduler calls = %v; want the ended session reopened", calls)
	}
	e.runs.mu.Lock()
	detach := e.runs.resumed.Detach
	e.runs.mu.Unlock()
	if reopened.Run.ID != string(e.run.ID) || reopened.Run.Sandbox == nil || !slices.Equal(children.detached, []bool{false, true}) || !detach {
		t.Fatalf("reopened = %+v, detach asked %v, passed to the reopening %v; want the session with its sandbox, resumed on its own", reopened.Run, children.detached, detach)
	}

	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)
	if perr = call(t, e, viewer.ID, protocol.MethodRunResume, params, nil); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("run.resume by a viewer = %+v; want denied", perr)
	}
}

func TestResumeFinishesLeavingARemovedMachine(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) {
		c.RunLeaving = func(context.Context, domain.RunID) (bool, error) { return true, nil }
	})
	params := protocol.RunResumeParams{RunID: string(e.run.ID)}
	if perr := call(t, e, e.member.ID, protocol.MethodRunResume, params, nil); perr != nil {
		t.Fatal(perr)
	}
	if calls := e.runs.Calls(); !slices.Equal(calls, []string{fmt.Sprintf("relaunch:%s:%s", e.run.ID, e.member.ID)}) {
		t.Fatalf("scheduler calls = %v; want the interrupted move resumed", calls)
	}
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	if !e.runs.resumed.Elsewhere || e.runs.resumed.Allowed == nil {
		t.Fatal("the move must pass the checks for reopening a session")
	}
}

// reopenedOnRead reopens the session once a call armed it has read the
// row ended, as a resume that took the lock first does.
type reopenedOnRead struct {
	store.Store
	armed  atomic.Bool
	reopen func()
}

func (s *reopenedOnRead) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	run, err := s.Store.GetRun(ctx, id)
	if s.armed.CompareAndSwap(true, false) {
		s.reopen()
	}
	return run, err
}

// A second resume that read the session ended before the first reopened it
// resumes it open: it never holds the server's lock on the build the first
// one started.
func TestASecondResumeNeverWaitsOnTheBuildOfTheFirst(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	endRun(t, e)
	gate := &reopenedOnRead{Store: e.store}
	e.srv.cfg.Store = gate
	gate.reopen = func() {
		row, err := e.db.GetRun(t.Context(), e.run.ID)
		if err != nil {
			t.Error(err)
			return
		}
		row.Status, row.Reason, row.FinishedAt = domain.RunNeedsAttention, "", nil
		if err = e.db.UpdateRun(t.Context(), row); err != nil {
			t.Error(err)
		}
		e.runs.noSandbox(e.run.ID, scheduler.SandboxState{State: protocol.SandboxStarting})
	}
	raw, err := json.Marshal(protocol.RunResumeParams{RunID: string(e.run.ID)})
	if err != nil {
		t.Fatal(err)
	}
	gate.armed.Store(true)
	out, perr := e.srv.runResume(t.Context(), e.member.ID, raw)
	if perr != nil {
		t.Fatalf("run.resume of the session another resume reopened: %+v", perr)
	}
	if calls := e.runs.Calls(); len(calls) != 0 {
		t.Fatalf("scheduler calls = %v; want none while the first resume's build runs", calls)
	}
	if run := out.(protocol.RunResult).Run; run.Status != string(domain.RunNeedsAttention) {
		t.Fatalf("answered status %q; want the open session", run.Status)
	}
}

// A launch still provisioning may be paused, and its resume is the
// scheduler's to do, not a build's to finish.
func TestAResumeOfALaunchUnderWayReachesTheScheduler(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	row, err := e.db.GetRun(t.Context(), e.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.Status = domain.RunProvisioning
	if err = e.db.UpdateRun(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	e.runs.noSandbox(e.run.ID, scheduler.SandboxState{State: protocol.SandboxStarting, Step: protocol.SandboxStepSetup})
	if perr := call(t, e, e.member.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(e.run.ID)}, nil); perr != nil {
		t.Fatalf("run.resume of a launch under way: %+v", perr)
	}
	if calls, want := e.runs.Calls(), []string{fmt.Sprintf("resume:%s:%s", e.run.ID, e.member.ID)}; !slices.Equal(calls, want) {
		t.Fatalf("scheduler calls = %v, want %v", calls, want)
	}
}

// loginModes records the mode each login choice is asked for.
type loginModes struct {
	*fakeRuns
	modes []domain.LaunchMode
}

func (r *loginModes) StartLogin(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, harness string, mode domain.LaunchMode, permission domain.Permission) (domain.LoginID, error) {
	r.modes = append(r.modes, mode)
	return r.fakeRuns.StartLogin(ctx, workspace, member, account, harness, mode, permission)
}

// An ended Background session passes the checks any ended session does,
// and its login is chosen for the terminal session it reopens as.
func TestResumeOfAnEndedBackgroundSessionChoosesATerminalsLogin(t *testing.T) {
	t.Parallel()
	var runs *loginModes
	e := newTestEnv(t, func(c *Config) {
		runs = &loginModes{fakeRuns: c.Runs.(*fakeRuns)}
		c.Runs = runs
	})
	ctx := t.Context()
	if err := e.db.SetRunMode(ctx, e.run.ID, domain.LaunchHeadless, true); err != nil {
		t.Fatal(err)
	}
	endRun(t, e)
	if _, err := e.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: e.member.ID, Agent: "claude", ID: "lgn-work000000", Name: "work", CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	params := protocol.RunResumeParams{RunID: string(e.run.ID), AccountMemberID: string(e.member.ID)}
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)
	if perr := call(t, e, viewer.ID, protocol.MethodRunResume, params, nil); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("run.resume by a viewer = %+v; want denied", perr)
	}
	if perr := call(t, e, e.member.ID, protocol.MethodRunResume, params, nil); perr != nil {
		t.Fatalf("run.resume by its owner: %+v", perr)
	}
	if calls := e.runs.Calls(); !slices.Equal(calls, []string{fmt.Sprintf("relaunch:%s:%s", e.run.ID, e.member.ID)}) {
		t.Fatalf("scheduler calls = %v; want the owner's resume only", calls)
	}
	if len(runs.modes) == 0 || slices.ContainsFunc(runs.modes, func(m domain.LaunchMode) bool { return m != domain.LaunchTUI }) {
		t.Fatalf("logins chosen for modes %v; want each for a terminal session", runs.modes)
	}
	raw, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodServerInfo, nil)
	var info protocol.ServerInfoResult
	if perr != nil || json.Unmarshal(raw, &info) != nil || !slices.Contains(info.Features, protocol.FeatureResumeBackground) {
		t.Fatalf("server.info = %s, %v; want the %q feature", raw, perr, protocol.FeatureResumeBackground)
	}
}

func TestWakeAndInjectNeverReopenAnEndedSession(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	endRun(t, e)
	for method, params := range map[string]any{
		protocol.MethodRunWake:   protocol.RunIDParams{RunID: string(e.run.ID)},
		protocol.MethodRunInject: protocol.RunInjectParams{RunID: string(e.run.ID), Message: "go on", IdempotencyKey: "k1"},
	} {
		perr := call(t, e, e.member.ID, method, params, nil)
		if perr == nil || perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "has ended; resume it first") || !strings.Contains(perr.Message, "cloudfield resume "+string(e.run.ID)) {
			t.Errorf("%s of an ended session = %+v; want it refused, naming the resume", method, perr)
		}
	}
	page, err := e.db.ListRoomMessages(t.Context(), e.ws.ID, e.run.ID, "", 10)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("stored messages = %+v, %v; want none", page, err)
	}
	e.runs.mu.Lock()
	woken := e.runs.woken
	e.runs.mu.Unlock()
	if calls := e.runs.Calls(); len(calls) != 0 || len(woken) != 0 {
		t.Fatalf("scheduler calls = %v, wakes = %v; want none", calls, woken)
	}
}

func TestGitReadsOnASessionWithNoSandboxAnswerFromRecordedData(t *testing.T) {
	t.Parallel()
	fixture, _ := newNativeRepoFixture(t)
	e := newTestEnv(t, func(cfg *Config) { cfg.Services.RunRepo = goneRepoFixture{fixture} })
	e.runs.noSandbox(e.run.ID, scheduler.SandboxState{State: protocol.SandboxNone})
	if err := e.store.RecordRunPullRequest(t.Context(), &store.RunPullRequest{RunID: e.run.ID, Repository: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7", State: "open", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	params := map[string]string{"run_id": string(e.run.ID)}

	var status protocol.RunPRStatusResult
	if perr := call(t, e, e.member.ID, protocol.MethodRunPRStatus, params, &status); perr != nil || status.PullRequest == nil || status.PullRequest.Number != 7 {
		t.Fatalf("run.pr.status = %+v, %+v; want the recorded pull request", status, perr)
	}
	var feedback protocol.RunPRFeedbackResult
	if perr := call(t, e, e.member.ID, protocol.MethodRunPRFeedback, params, &feedback); perr != nil || feedback.PullRequest == nil || feedback.PullRequest.Number != 7 {
		t.Fatalf("run.pr.feedback = %+v, %+v; want the recorded pull request", feedback, perr)
	}
	var git protocol.RunGitStatusResult
	if perr := call(t, e, e.member.ID, protocol.MethodRunGitStatus, params, &git); perr != nil || git.Branch != e.run.Branch || git.Error == "" {
		t.Fatalf("run.git.status = %+v, %+v; want the recorded branch and why nothing more is known", git, perr)
	}
	e.runs.mu.Lock()
	woken := e.runs.woken
	e.runs.mu.Unlock()
	if calls := e.runs.Calls(); len(calls) != 0 || len(woken) != 0 {
		t.Fatalf("scheduler calls = %v, wakes = %v; want a read to start nothing", calls, woken)
	}
}

func TestACallThatNeedsASandboxAnswersStartingAtOnce(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	enhanced := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "t", Harness: "claude", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, Branch: "cloudfield/run-enhanced"}
	if err := e.db.CreateRun(t.Context(), enhanced); err != nil {
		t.Fatal(err)
	}
	// A build that never ends: a call that waited for it would hang.
	e.runs.building = make(chan struct{})
	t.Cleanup(func() { close(e.runs.building) })
	wakes := func() int {
		e.runs.mu.Lock()
		defer e.runs.mu.Unlock()
		return len(e.runs.woken)
	}
	id := protocol.RunIDParams{RunID: string(e.run.ID)}
	none := scheduler.SandboxState{State: protocol.SandboxNone}

	e.runs.noSandbox(e.run.ID, none)
	var resumed protocol.RunResult
	if perr := call(t, e, e.member.ID, protocol.MethodRunResume, id, &resumed); perr != nil || resumed.Run.Sandbox == nil {
		t.Fatalf("run.resume with no sandbox = %+v, %+v; want the session at once", resumed.Run, perr)
	}
	eventually(t, "the resume to start the build", func() bool {
		return slices.Contains(e.runs.Calls(), fmt.Sprintf("resume:%s:%s", e.run.ID, e.member.ID))
	})

	if perr := call(t, e, e.member.ID, protocol.MethodRunWake, id, nil); perr != nil {
		t.Fatalf("run.wake with no sandbox: %+v", perr)
	}
	eventually(t, "the wake to start the build", func() bool { return wakes() == 1 })

	var posted protocol.RunRoomPostResult
	inject := protocol.RunInjectParams{RunID: string(e.run.ID), Message: "go on", IdempotencyKey: "k1"}
	if perr := call(t, e, e.member.ID, protocol.MethodRunInject, inject, &posted); perr != nil || posted.Message.ID == "" {
		t.Fatalf("run.inject with no sandbox = %+v, %+v; want the message stored", posted, perr)
	}
	if _, err := e.db.GetRoomMessage(t.Context(), posted.Message.ID); err != nil {
		t.Fatalf("the injected message is not stored: %v", err)
	}
	eventually(t, "the message to start the build", func() bool { return wakes() == 2 })

	option := protocol.RunOptionSetParams{RunID: string(enhanced.ID), Model: "m"}
	e.runs.noSandbox(enhanced.ID, none)
	if perr := call(t, e, e.member.ID, protocol.MethodRunOptionSet, option, nil); perr == nil || perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, "sandbox is starting") {
		t.Fatalf("run.option.set with no sandbox = %+v; want it answered as starting", perr)
	}
	eventually(t, "the option call to start the build", func() bool { return wakes() == 3 })

	// A build under way is joined by no second one.
	e.runs.noSandbox(enhanced.ID, scheduler.SandboxState{State: protocol.SandboxStarting})
	if perr := call(t, e, e.member.ID, protocol.MethodRunOptionSet, option, nil); perr == nil || !strings.Contains(perr.Message, "sandbox is starting") {
		t.Fatalf("run.option.set while the sandbox starts = %+v; want it answered as starting", perr)
	}
	// Only a resume starts a sandbox after a failed start, or for a paused
	// session.
	e.runs.noSandbox(enhanced.ID, scheduler.SandboxState{State: protocol.SandboxNone, Error: "setup script exited 1"})
	if perr := call(t, e, e.member.ID, protocol.MethodRunOptionSet, option, nil); perr == nil || !strings.Contains(perr.Message, "did not start; resume the session to try again: setup script exited 1") {
		t.Fatalf("run.option.set after a failed start = %+v; want the start's error and the way on", perr)
	}
	e.runs.noSandbox(enhanced.ID, none)
	e.runs.setPaused(enhanced.ID, true)
	if perr := call(t, e, e.member.ID, protocol.MethodRunWake, protocol.RunIDParams{RunID: string(enhanced.ID)}, nil); perr == nil || !strings.Contains(perr.Message, "is paused; resume it") {
		t.Fatalf("run.wake of a paused session with no sandbox = %+v; want it refused", perr)
	}
	if got := wakes(); got != 3 {
		t.Fatalf("builds started = %d; want none by the calls since the option call", got)
	}
}

func TestRoomTakeBackAnswersTheHeldMessageOrWhyNot(t *testing.T) {
	t.Parallel()
	rooms := &handlerRoomService{}
	e := newTestEnv(t, func(c *Config) { c.Services.Rooms = rooms })
	held := handlerRoomMessage("", e.ws.ID, e.run.ID, e.member.ID)
	if err := e.db.CreateRoomMessage(t.Context(), held); err != nil {
		t.Fatal(err)
	}
	rooms.takeBackResult = held
	params := protocol.RunRoomTakeBackParams{MessageID: held.ID}
	var out protocol.RunRoomTakeBackResult
	if perr := call(t, e, e.member.ID, protocol.MethodRunRoomTakeBack, params, &out); perr != nil || out.Message.ID != held.ID || rooms.tookBack != held.ID+":"+string(e.member.ID) {
		t.Fatalf("run.room.take_back = %+v, %+v, asked %q; want the message, taken back by the caller", out, perr, rooms.tookBack)
	}
	rooms.takeBackErr = fmt.Errorf("take back message %s: only its author may: %w", held.ID, store.ErrConflict)
	if perr := call(t, e, e.member.ID, protocol.MethodRunRoomTakeBack, params, nil); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "only its author may") {
		t.Fatalf("run.room.take_back of another's message = %+v; want the conflict with its reason", perr)
	}
}

// The dashboard's terminal opens, for a member who may type, on a session
// whose sandbox was released, or is being released, and gets its last
// screen: the attach starts no sandbox, which a message or Resume does.
func TestAnAttachToASessionWithNoSandboxBuildsNothing(t *testing.T) {
	t.Parallel()
	for name, sandbox := range map[string]scheduler.SandboxState{
		"waiting for room": {State: protocol.SandboxNone, Error: "too little disk", WaitsForRoom: true},
		"released":         {State: protocol.SandboxNone},
		"releasing":        {State: protocol.SandboxReleasing, Step: protocol.SandboxStepSave},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			e.runs.noSandbox(e.run.ID, sandbox)
			e.pty.err = ptyhost.ErrNoSession
			e.pty.setTranscript(e.run.ID, []byte("last screen"))
			client, err := e.dialWith(e.signer, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = client.Close() })
			pipe := openSubsystem(t, client, protocol.SubsystemAttach, func(s *ssh.Session) error {
				return s.RequestPty("xterm", 24, 80, ssh.TerminalModes{})
			})
			t.Cleanup(func() { _ = pipe.Close() })
			if _, err = pipe.Write([]byte(`{"run_id":"` + string(e.run.ID) + `","framed":true}` + "\n")); err != nil {
				t.Fatal(err)
			}
			var ack protocol.AttachResponse
			readJSONLine(t, bufio.NewReader(pipe), &ack)
			if !ack.OK || ack.Replay != len("last screen") {
				t.Fatalf("attach = %+v; want the last screen", ack)
			}
			wakes := func() []domain.RunID {
				e.runs.mu.Lock()
				defer e.runs.mu.Unlock()
				return slices.Clone(e.runs.woken)
			}
			if calls, woken := e.runs.Calls(), wakes(); len(calls) != 0 || len(woken) != 0 {
				t.Fatalf("scheduler calls = %v, wakes = %v; want none", calls, woken)
			}
			// cloudfield attach is a person asking for the terminal, and
			// asks the scheduler for a sandbox.
			attachAs(t, e, e.signer, e.run.ID, true)
			if woken := wakes(); !slices.Equal(woken, []domain.RunID{e.run.ID}) {
				t.Fatalf("wakes after cloudfield attach = %v, want the session", woken)
			}
		})
	}
}

// A message, a wake and a resume during a release are answered at once:
// each asks the scheduler for a start, which it records and begins once the
// release is done, and the message is stored.
func TestACallDuringAReleaseAsksForAStartAndAnswersAtOnce(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.runs.noSandbox(e.run.ID, scheduler.SandboxState{State: protocol.SandboxReleasing, Step: protocol.SandboxStepSave})
	e.runs.setPaused(e.run.ID, true)
	wakes := func() int {
		e.runs.mu.Lock()
		defer e.runs.mu.Unlock()
		return len(e.runs.woken)
	}
	id := protocol.RunIDParams{RunID: string(e.run.ID)}
	var posted protocol.RunRoomPostResult
	inject := protocol.RunInjectParams{RunID: string(e.run.ID), Message: "go on", IdempotencyKey: "k1"}
	if perr := call(t, e, e.member.ID, protocol.MethodRunInject, inject, &posted); perr != nil || posted.Message.ID == "" {
		t.Fatalf("run.inject during a release = %+v, %+v; want the message stored", posted, perr)
	}
	eventually(t, "the message to ask for a start", func() bool { return wakes() == 1 })
	if perr := call(t, e, e.member.ID, protocol.MethodRunWake, id, nil); perr != nil {
		t.Fatalf("run.wake during a release: %+v", perr)
	}
	eventually(t, "the wake to ask for a start", func() bool { return wakes() == 2 })
	var resumed protocol.RunResult
	if perr := call(t, e, e.member.ID, protocol.MethodRunResume, id, &resumed); perr != nil || resumed.Run.Sandbox == nil || resumed.Run.Sandbox.State != protocol.SandboxReleasing {
		t.Fatalf("run.resume during a release = %+v, %+v; want the session at once, releasing", resumed.Run, perr)
	}
	eventually(t, "the resume to ask for a start", func() bool {
		return slices.Contains(e.runs.Calls(), fmt.Sprintf("resume:%s:%s", e.run.ID, e.member.ID))
	})
}
