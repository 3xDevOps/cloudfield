package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// endedBackground launches a Background session of omp, which runs over ACP
// and records its conversation, and waits for it to end with its task.
func endedBackground(t *testing.T, configure ...func(*Config)) (*switchEnv, *domain.Run) {
	t.Helper()
	e := newSwitchEnv(t, configure...)
	run := e.launch(t, "say pong", domain.LaunchHeadless)
	ended := e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
	})
	if !ended.ACP || !domain.ValidAgentSessionID(ended.HarnessSessionID) {
		t.Fatalf("ended Background session = %+v; want it run over ACP with its conversation recorded", ended)
	}
	return e, ended
}

func TestAnEndedBackgroundSessionResumesInATerminal(t *testing.T) {
	t.Parallel()
	e, ended := endedBackground(t)
	ctx := t.Context()
	sub := e.subscribe(t)
	reopened, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{})
	if err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if reopened.Mode != domain.LaunchTUI || reopened.ACP || reopened.Status != domain.RunNeedsAttention {
		t.Fatalf("resumed row = %+v; want it open as a Standard session", reopened)
	}
	waitAwake(t, e.sched, ended.ID)
	if row, err := e.db.GetRun(ctx, ended.ID); err != nil || row.Mode != domain.LaunchTUI || row.ACP {
		t.Fatalf("stored row = %+v, %v; want it Standard, not run over ACP", row, err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[ended.ID]
	mode, overACP := entry.launchMode, entry.acp
	e.sched.mu.Unlock()
	if mode != domain.LaunchTUI || overACP {
		t.Fatalf("the reopened session is supervised as %q over ACP %v; want a terminal", mode, overACP)
	}
	command := e.rt.byName(string(ended.ID)).spec.Command
	agent := command[slices.Index(command, "cloudfield-run-supervisor")+1:]
	if len(agent) < 3 || agent[0] != "omp" || agent[2] != "--resume="+ended.HarnessSessionID || slices.ContainsFunc(agent, func(a string) bool { return strings.Contains(a, ended.Task) }) {
		t.Fatalf("the new sandbox's agent runs %q; want omp on the recorded conversation and never the task", agent)
	}
	waitFor(t, "the mode change published", func() bool {
		for {
			select {
			case ev := <-sub.Events():
				if p, ok := ev.Payload.(events.RunModePayload); ok && ev.RunID == ended.ID && p.Mode == domain.LaunchTUI && p.Previous == domain.LaunchHeadless {
					return true
				}
			default:
				return false
			}
		}
	})
}

func TestARefusedResumeLeavesABackgroundSessionAsItWas(t *testing.T) {
	t.Parallel()
	refusal := errors.New("not allowed")
	for name, refuse := range map[string]func(*Config, *ResumeOptions){
		"the caller's checks": func(_ *Config, opts *ResumeOptions) {
			opts.Allowed = func(*domain.Run) error { return refusal }
		},
		"the claim": func(cfg *Config, _ *ResumeOptions) {
			cfg.Store = &claimHookStore{Store: cfg.Store, claim: func(*domain.Run) error { return refusal }}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var opts ResumeOptions
			e, ended := endedBackground(t, func(cfg *Config) { refuse(cfg, &opts) })
			if _, err := e.sched.ResumeSession(t.Context(), ended.ID, e.member.ID, opts); !errors.Is(err, refusal) {
				t.Fatalf("ResumeSession = %v, want the refusal", err)
			}
			row, err := e.db.GetRun(t.Context(), ended.ID)
			if err != nil || row.Status != domain.RunCompleted || row.Mode != domain.LaunchHeadless || !row.ACP {
				t.Fatalf("row after the refusal = %+v, %v; want the Background session as it ended", row, err)
			}
			if e.rt.byName(string(ended.ID)) != nil {
				t.Fatal("the refused resume made a sandbox")
			}
		})
	}
}

// A resume of an ended Background session that does not go through puts the
// session back as it ended, its agent over ACP: closed after its sandbox did
// not start, or ended by a first step that could not save the sandbox it kept.
func TestAResumeThatDidNotGoThroughLeavesABackgroundSessionAsItEnded(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(t *testing.T, e *switchEnv, run domain.RunID){
		"closed": func(t *testing.T, e *switchEnv, run domain.RunID) {
			if err := e.sched.CloseRun(t.Context(), run, e.member.ID, domain.RunAbandoned); err != nil {
				t.Fatalf("CloseRun: %v", err)
			}
		},
		"its first step failed": func(t *testing.T, e *switchEnv, run domain.RunID) {
			e.sched.mu.Lock()
			entry := e.sched.runs[run]
			e.sched.mu.Unlock()
			e.sched.endResumeAsBefore(t.Context(), entry, errors.New("test: the kept sandbox would not go"))
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			if entry.launchMode != domain.LaunchHeadless || !entry.acp {
				t.Fatalf("the session is supervised as %q over ACP %v; want it Background over ACP as it ended", entry.launchMode, entry.acp)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, ended := endedBackground(t)
			failedStart(t, e.testEnv, ended.ID)
			end(t, e, ended.ID)
			row, err := e.db.GetRun(t.Context(), ended.ID)
			if err != nil || row.Status != domain.RunCompleted || row.Mode != domain.LaunchHeadless || !row.ACP {
				t.Fatalf("row = %+v, %v; want the Background session as it ended, over ACP", row, err)
			}
		})
	}
}

func TestResumeOfAnOpenBackgroundSessionKeepsItsMode(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, acpmock.PromptWait, domain.LaunchHeadless)
	_, _ = e.sched.ResumeSession(t.Context(), run.ID, e.member.ID, ResumeOptions{})
	if row, err := e.db.GetRun(t.Context(), run.ID); err != nil || row.Mode != domain.LaunchHeadless || row.Status.Terminal() {
		t.Fatalf("row after the resume of an open Background session = %+v, %v; want it open and Background", row, err)
	}
	closeEnded(t, e.testEnv, run)
}

// A Claude Code Background session runs in print mode, whose agent names its
// conversation only in its output. A resume reopens it in a terminal on the
// conversation its adapter handed over.
func TestAnEndedPrintModeBackgroundSessionResumesOnTheConversationItNamed(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	installInHome(t, e.testEnv, "claude")
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchHeadless)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.sup.run = run.ID
	if running := e.waitStoreStatus(t, run.ID, domain.RunRunning); running.ACP {
		t.Fatal("the Background session runs over ACP; want Claude Code in print mode")
	}
	e.sched.AgentSession(run.ID, run.Account(), "sess-1")
	e.rt.byName(string(run.ID)).exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
	})
	if _, err := e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	waitAwake(t, e.sched, run.ID)
	command := e.rt.byName(string(run.ID)).spec.Command
	agent := command[slices.Index(command, "cloudfield-run-supervisor")+1:]
	if !slices.Equal(agent[:min(len(agent), 4)], []string{"claude", "--dangerously-skip-permissions", "--resume", "sess-1"}) || slices.Contains(agent, run.Task) {
		t.Fatalf("the new sandbox's agent runs %q; want Claude Code on the conversation it named and never the task", agent)
	}
}
