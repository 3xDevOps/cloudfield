package scheduler

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

func (g *fakeGit) setTree(tree string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tree = tree
}

func (g *fakeGit) answer(restore func(from, to string, check bool) error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.restoreErr = restore
}

func (g *fakeGit) refuse(when func(from, to string, check bool) bool) {
	g.answer(func(from, to string, check bool) error {
		if when(from, to, check) {
			return &gitengine.RestoreRefused{Reason: "the test says no"}
		}
		return nil
	})
}

// filesEnv is an unwindEnv of two turns whose files were "one" at the first
// message, "two" at the second and are "now".
func filesEnv(t *testing.T) (*testEnv, *acpRuntime, domain.RunID) {
	t.Helper()
	e, rt := newACPEnv(t)
	installInHome(t, e, "claude-agent-acp")
	e.git.setTree("one")
	var prompts atomic.Int32
	rt.fixture.OnRequest = func(method string, _ json.RawMessage) {
		if method != acp.AgentMethodSessionPrompt {
			return
		}
		// The agent is slower than the record of the files.
		n := int(prompts.Add(1))
		for range 500 {
			for _, r := range e.sched.runIDs() {
				page, _ := e.sched.ACPHistory(r, 0, 0)
				found := 0
				for _, it := range page.Items {
					if it.Kind == acphost.KindFiles {
						found++
					}
				}
				if found >= n {
					e.git.setTree("two")
					return
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Error("the files of the turn were not recorded")
	}
	run := e.converse(t, "claude", "say pong", "second")
	e.git.setTree("now")
	return e, rt, run
}

func (s *Scheduler) runIDs() (ids []domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.runs {
		ids = append(ids, id)
	}
	return ids
}

func (e *testEnv) wantFiles(t *testing.T, want string) {
	t.Helper()
	if got, _ := e.git.CheckoutTree(t.Context(), ""); got != want {
		t.Fatalf("the files are %q, want %q", got, want)
	}
}

func TestUnwindRestoresFilesAndUndoes(t *testing.T) {
	t.Parallel()
	e, rt, run := filesEnv(t)
	agent := lastExec(rt)
	// An agent writes until it stops.
	e.git.refuse(func(from, _ string, check bool) bool {
		if check {
			e.git.tree = "later"
		}
		return !check && !agent.exited()
	})
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("second")), false, true, admitNow); err != nil {
		t.Fatal(err)
	}
	e.wantFiles(t, "planned two")
	e.git.refuse(func(string, string, bool) bool { return false })
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, isUnwind), true, false, admitNow); err != nil {
		t.Fatal(err)
	}
	e.wantFiles(t, "planned later")
}

// A conversation that can only go back further, past a reply the agent was
// interrupted in, still takes the files to the message that was picked.
func TestUnwindRestoresTheFilesOfThePickedMessage(t *testing.T) {
	t.Parallel()
	e, _, run := filesEnv(t)
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptGoQuiet}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "the unfinished reply", func(items []acphost.Item) bool {
		return slices.ContainsFunc(items, func(it acphost.Item) bool { return it.Kind == acphost.KindThought })
	})
	if err := e.sched.ACPCancel(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "the interrupted turn", turnEnded("cancelled", 1))
	e.git.setTree("edited")
	e.say(t, run, "third", 3)
	e.git.setTree("now")
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("third")), false, true, admitNow); err != nil {
		t.Fatal(err)
	}
	e.wantFiles(t, "planned edited")
	waitItems(t, e.sched, run, "an unwind of both messages", func(items []acphost.Item) bool {
		return slices.ContainsFunc(items, func(it acphost.Item) bool { return isUnwind(it) && it.Unwind.Messages == 2 })
	})
}

func TestUnwindKeepsFilesUnlessAsked(t *testing.T) {
	t.Parallel()
	e, _, run := filesEnv(t)
	for _, undo := range []bool{false, true} {
		at := prompted("second")
		if undo {
			at = isUnwind
		}
		if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, at), undo, false, admitNow); err != nil {
			t.Fatal(err)
		}
		e.wantFiles(t, "now")
	}
}

// Files that cannot be restored leave the agent and its conversation alone.
func TestUnwindRefusesFilesBeforeItStopsTheAgent(t *testing.T) {
	t.Parallel()
	e, rt, run := filesEnv(t)
	agent := lastExec(rt)
	e.git.refuse(func(_, _ string, check bool) bool { return check })
	refused := new(*gitengine.RestoreRefused)
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("second")), false, true, admitNow); !errors.As(err, refused) {
		t.Fatalf("unwind = %v, want the refusal", err)
	}
	if agent.exited() {
		t.Fatal("the refused unwind stopped the agent")
	}
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("second")), false, false, admitNow); err != nil {
		t.Fatalf("unwind that keeps the files: %v", err)
	}
	e.wantFiles(t, "now")
}

// An unwind that fails once the agent stopped takes the conversation and the
// files back.
func TestAFailedUnwindPutsFilesBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, err, files string
		fail             func(e *testEnv, rt *acpRuntime)
	}{
		{"the files change as they are restored", "restore the files", "now", func(e *testEnv, _ *acpRuntime) {
			e.git.refuse(func(_, _ string, check bool) bool { return !check })
		}},
		{"the answer of a restore is lost", "connection lost", "planned now", func(e *testEnv, _ *acpRuntime) {
			e.git.answer(func(_, to string, check bool) error {
				if !check && to == "planned two" {
					return errors.New("connection lost")
				}
				return nil
			})
		}},
		{"the conversation does not open", "Session not found", "planned now", func(_ *testEnv, rt *acpRuntime) {
			rt.fixture.LoseSessions = new(atomic.Bool)
			var opens atomic.Int32
			rt.fixture.OnRequest = func(method string, _ json.RawMessage) {
				if method == acp.AgentMethodInitialize {
					rt.fixture.LoseSessions.Store(opens.Add(1) == 1)
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, rt, run := filesEnv(t)
			original := e.sched.acp.session(run).SessionID()
			tc.fail(e, rt)
			err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("second")), false, true, admitNow)
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("unwind = %v, want %q", err, tc.err)
			}
			e.wantFiles(t, tc.files)
			if got := e.sched.acp.session(run).SessionID(); got != original {
				t.Fatalf("the session is on %q, want %s back", got, original)
			}
		})
	}
}

// Files that cannot be put back keep the unwind, whose undo tries again, also
// while its conversation does not open.
func TestAnUnwindWhoseFilesAreStuckCanBeUndone(t *testing.T) {
	t.Parallel()
	for _, opens := range []bool{true, false} {
		t.Run(fmt.Sprintf("opens %v", opens), func(t *testing.T) {
			t.Parallel()
			e, rt, run := filesEnv(t)
			original := e.sched.acp.session(run).SessionID()
			if !opens {
				rt.fixture.LoseSessions = new(atomic.Bool)
				rt.fixture.OnRequest = func(_ string, params json.RawMessage) {
					rt.fixture.LoseSessions.Store(strings.Contains(string(params), `"sessionId":"fork-`))
				}
			}
			e.git.answer(func(_, to string, check bool) error {
				switch {
				case check:
					return nil
				case to == "planned two":
					return errors.New("connection lost")
				}
				return guest.ErrVMNotRunning
			})
			if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("second")), false, true, admitNow); err == nil {
				t.Fatal("the unwind succeeded")
			}
			e.wantFiles(t, "planned two")
			e.git.answer(nil)
			if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, isUnwind), true, false, admitNow); err != nil {
				t.Fatal(err)
			}
			e.wantFiles(t, "planned now")
			if got := e.sched.acp.session(run).SessionID(); got != original {
				t.Fatalf("the session is on %q, want %s back", got, original)
			}
		})
	}
}
