package scheduler

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// withoutSandbox launches a Standard session that records conversation
// sess-1, whose record says it has no sandbox until the test ends.
func withoutSandbox(t *testing.T, e *switchEnv) (*supervised, *domain.Run) {
	t.Helper()
	run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	if err := e.db.SetRunAgentSession(t.Context(), run.ID, "sess-1"); err != nil {
		t.Fatal(err)
	}
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.agentSessionID = "sess-1"
	e.sched.mu.Unlock()
	setGone(e.sched, entry, true)
	t.Cleanup(func() { setGone(e.sched, entry, false) })
	return entry, row
}

func setGone(s *Scheduler, entry *supervised, gone bool) {
	s.mu.Lock()
	entry.gone = gone
	s.mu.Unlock()
}

// An Isolated session's agent wrote its conversation into a copy of the
// home that went with the sandbox, so the sandbox built next boots a shell
// and the record lets go of an id no command can open. One whose sandbox
// is still there, or that shares the member's home, boots its agent.
func TestAnIsolatedTerminalRebuildIsAShellWithTheOldIdOnTheTimeline(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	entry, row := withoutSandbox(t, e)
	profile, _ := harness.Lookup("omp")
	resume := profile.ResumeCommand("sess-1", "", row.Model, row.Effort)
	boots := func(what string, run *domain.Run) {
		t.Helper()
		argv, open, shell, err := e.sched.terminalBoot(t.Context(), entry, run, profile, nil)
		e.sched.finishStandard(t.Context(), entry, open, nil)
		if err != nil || shell != "" || !slices.Equal(argv, resume) {
			t.Fatalf("%s boots %q under %q, %v; want the agent on sess-1", what, argv, shell, err)
		}
	}
	boots("a rebuilt session on the member's home", row)
	isolated := *row
	isolated.Permission = domain.PermissionIsolated
	setGone(e.sched, entry, false)
	boots("an Isolated session whose sandbox is still there", &isolated)
	setGone(e.sched, entry, true)

	sub := e.subscribe(t)
	const why = "the conversation was kept in this Isolated session's own copy of the home, which went with its sandbox"
	argv, open, shell, err := e.sched.terminalBoot(t.Context(), entry, &isolated, profile, nil)
	if err != nil || argv != nil || open != nil {
		t.Fatalf("the rebuilt Isolated session boots %q, %v; want no agent", argv, err)
	}
	if want := "no agent was started: " + why + ". omp's own resume command opens earlier conversations."; shell != want {
		t.Fatalf("the shell's line is %q, want %q", shell, want)
	}
	if note := agentNote(t, sub, row.ID, "sess-1"); !strings.Contains(note, "went with its sandbox") {
		t.Fatalf("the timeline says %q, want the conversation that went with the sandbox", note)
	}
	e.sched.mu.Lock()
	recorded := entry.agentSessionID
	e.sched.mu.Unlock()
	if got, err := e.db.GetRun(t.Context(), row.ID); err != nil || got.HarnessSessionID != "" || recorded != "" {
		t.Fatalf("the session still records %q and %q, %v; want none", got.HarnessSessionID, recorded, err)
	}
	if state := e.sched.Sleep(row.ID); state.ConversationError != why || state.ConversationResumable {
		t.Fatalf("the session's record = %+v, want the agent not running and no Resume", state)
	}
}

// Docker's setup gate starts a sandbox's command up to a poll after Start
// returns, so the login shell a new sandbox boots may not have written its
// state when the build first reads the terminal. That is not the agent
// running: the session still says why no agent runs.
func TestAShellNotYetStartedIsNotReadAsTheAgent(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	failedStart(t, e, ended.ID)
	var reads atomic.Int32
	e.rt.mu.Lock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, supervisorStateFile) && reads.Add(1) > 1 {
			return 0, "shell\n", nil
		}
		return 0, "", nil
	}
	e.rt.mu.Unlock()
	if err := e.sched.Resume(t.Context(), ended.ID, e.member.ID); err != nil {
		t.Fatalf("Resume after the failed start: %v", err)
	}
	if got, want := e.sched.Sleep(ended.ID).ConversationError, "no conversation was recorded"; got != want {
		t.Fatalf("the rebuilt session says %q, want %q", got, want)
	}
}

// The first message held for a terminal session rides in the command its
// rebuilt sandbox boots, where the agent's resume command takes one.
func TestAQueuedMessageIsTheBootPromptOfATerminalResume(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	entry, row := withoutSandbox(t, e)
	const message = "run the tests again"
	for agent, takes := range map[string]bool{"claude": true, "codex": true, "omp": true, "opencode": false} {
		profile, ok := harness.Lookup(agent)
		if !ok {
			t.Fatalf("no profile for %s", agent)
		}
		argv, open, shell, err := e.sched.terminalBoot(t.Context(), entry, row, profile, func() string { return message })
		e.sched.finishStandard(t.Context(), entry, open, nil)
		if err != nil || shell != "" {
			t.Fatalf("%s boots a shell under %q, %v; want its resume command", agent, shell, err)
		}
		carried := len(argv) - len(slices.DeleteFunc(slices.Clone(argv), func(a string) bool { return a == message }))
		if want := map[bool]int{true: 1}[takes]; carried != want || !slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, "sess-1") }) {
			t.Fatalf("%s boots %q, want sess-1 resumed with the message %d times", agent, argv, want)
		}
	}
}

// No command can carry a NUL byte, so a held message with one waits for the
// agent's terminal instead of failing every start of the session.
// takesAll is a store whose take lets every message through.
type takesAll struct{ store.Store }

func (takesAll) TakeRoomMessage(context.Context, string) (bool, error) { return true, nil }

func TestAHeldMessageWithANULByteDoesNotRideTheBootCommand(t *testing.T) {
	t.Parallel()
	const run = domain.RunID("run-1")
	held := []parkedPrompt{{prompt: domain.AgentPrompt{Text: "a\x00b", MessageID: "m1"}}, {prompt: domain.AgentPrompt{Text: "next", MessageID: "m2"}}}
	s := &Scheduler{parked: map[domain.RunID]*parked{run: {prompts: slices.Clone(held)}}, cfg: Config{Store: takesAll{}}}
	if message, text, _ := s.bootPrompt(run); message != "" || text != "" {
		t.Fatalf("the boot command carries %q (%q), want nothing", message, text)
	}
	if got := s.parked[run].prompts; len(got) != 2 || got[0].prompt.MessageID != "m1" {
		t.Fatalf("held = %+v, want both messages still held in order", got)
	}
	s.parked[run].prompts = held[1:]
	if message, text, _ := s.bootPrompt(run); message != "m2" || text != "next" {
		t.Fatalf("the boot command carries %q (%q), want m2", message, text)
	}
}

func TestTheNewSandboxLineSaysWhereEachCheckoutStands(t *testing.T) {
	t.Parallel()
	run := &domain.Run{ID: "run-1", Branch: "cloudfield/run-1", Extras: []domain.RunRepo{{Key: "run-1-1", Branch: "cloudfield/run-1", Path: "/repos/docs"}}}
	const tip, published = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	for _, tc := range []struct {
		name     string
		reopened gitengine.Reopened
		restored bool
		want     []string
		never    string
	}{
		{"reused", gitengine.Reopened{{Key: "run-1", How: gitengine.ReopenReused}}, true,
			[]string{"/workspace is the checkout of cloudfield/run-1 the session had", "The conversation was restored."}, "new checkout of"},
		{"at the tip", gitengine.Reopened{{Key: "run-1", How: gitengine.ReopenAtTip, At: tip, Published: tip}}, false,
			[]string{"/workspace is a new checkout of cloudfield/run-1 at aaaaaaaaaaaa."}, "restored"},
		{"moved", gitengine.Reopened{{Key: "run-1", How: gitengine.ReopenAtTip, At: tip, Published: published}}, false,
			[]string{"at aaaaaaaaaaaa.", "The branch moved since the session last published bbbbbbbbbbbb."}, "was gone"},
		{"made again", gitengine.Reopened{{Key: "run-1", How: gitengine.ReopenReused}, {Key: "run-1-1", How: gitengine.ReopenRecreated, At: published, Published: published}}, false,
			[]string{"/repos/docs is a new checkout", "made again at bbbbbbbbbbbb, the last commit the session published"}, "moved"},
		{"at the fork point", gitengine.Reopened{{Key: "run-1", How: gitengine.ReopenAtForkPoint, At: tip}}, false,
			[]string{"made again at its fork point aaaaaaaaaaaa: none of the earlier work was found"}, "moved"},
	} {
		line := (&Scheduler{}).newSandboxLine(run, tc.reopened, tc.restored)
		for _, want := range append(tc.want, "new sandbox", "running processes") {
			if !strings.Contains(line, want) {
				t.Errorf("%s: the line lacks %q:\n%s", tc.name, want, line)
			}
		}
		if strings.Contains(line, tc.never) {
			t.Errorf("%s: the line says %q:\n%s", tc.name, tc.never, line)
		}
	}
}
