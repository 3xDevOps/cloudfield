package sshd

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// TestAConversationItemReadsAsItsSessionRecordDoes: the conversation item
// of a carried session gives, to an Assistant that does not read the
// session, the server's lead and then why no conversation is open as
// run.get gives it: the line, or the server's own words as written. The
// session's owner reads both as written, and so does their Assistant for
// an ordinary session.
func TestAConversationItemReadsAsItsSessionRecordDoes(t *testing.T) {
	c := newLiftEnv(t)
	f := keptFamily{testEnv: c.testEnv, t: t}
	ada := c.member.ID
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	const restore, shell = "open the agent conversation: restore conversation quokka-1: quokka words", "the agent exited with code 0; no conversation was recorded"
	for _, tc := range []struct {
		name        string
		mode        domain.LaunchMode
		ordinary    bool
		written     string
		lead, agent string
	}{
		{"restore", domain.LaunchACP, false, restore, "Conversation not restored: ", line},
		{"standard", domain.LaunchTUI, false, restore, "Agent not running: ", line},
		{"shell", domain.LaunchTUI, false, shell, "Agent not running: ", shell},
		{"ordinary", domain.LaunchACP, true, restore, "Conversation not restored: ", restore},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := f.session(tc.name)
			run.Mode, run.ACP = tc.mode, tc.mode == domain.LaunchACP
			if err := c.store.CreateRun(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			if !tc.ordinary {
				if _, err := c.db.AdoptCarriedTrees(t.Context(), ada, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
					t.Fatalf("carry the tree: %v", err)
				}
			}
			if err := c.db.TransferRun(t.Context(), run.ID, bob.ID); err != nil {
				t.Fatal(err)
			}
			c.runs.mu.Lock()
			c.runs.conversationErrs = map[domain.RunID]string{run.ID: tc.written}
			c.runs.mu.Unlock()
			if it := attentionItems(t, c.testEnv, bob.ID, protocol.AttentionListParams{})[run.ID]; it.Kind != protocol.AttentionKindConversation || it.Reason != tc.lead+tc.written {
				t.Errorf("Bob reads %+v, want %q", it, tc.lead+tc.written)
			}
			items, _ := assistantItems(t, c.testEnv, bob.ID)
			if it := items[run.ID]; it.Kind != protocol.AttentionKindConversation || it.Reason != tc.lead+tc.agent {
				t.Errorf("Bob's Assistant reads %+v, want %q", it, tc.lead+tc.agent)
			}
			if got := assistantRun(t, c.testEnv, bob.ID, run.ID).ConversationError; got != tc.agent {
				t.Errorf("Bob's Assistant reads the record's conversation error %q, want %q", got, tc.agent)
			}
		})
	}
}

// TestARefusedRetryReadsAsItsSessionRecordDoes: a refused run.conversation
// gives, to an Assistant that does not read the carried session, why no
// conversation opened as run.get gives it, with the error's code: the line,
// or the server's own words as written. The session's owner and their
// Assistant, its new owner, and every reader of an ordinary session read
// the error as written.
func TestARefusedRetryReadsAsItsSessionRecordDoes(t *testing.T) {
	c := newLiftEnv(t)
	f := keptFamily{testEnv: c.testEnv, t: t}
	ada := c.member.ID
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	const restore, shell = "open the agent conversation: restore conversation quokka-1: quokka words", "the agent exited with code 0; no conversation was recorded"
	const disk = ": the session started from its disk on the conversation it records: "
	fromDisk := scheduler.ErrInvalidTransition.Error() + disk
	refused := func(why string) error { return fmt.Errorf("%w%s", scheduler.ErrInvalidTransition, disk+why) }
	for _, tc := range []struct {
		name            string
		mode            domain.LaunchMode
		ordinary        bool
		record          string
		err             error
		code            int
		lead, why, want string
	}{
		{"restore", domain.LaunchACP, false, restore, errors.New(restore), protocol.CodeInternal, "", restore, line},
		{"started from disk", domain.LaunchTUI, false, shell, refused(shell), protocol.CodeInvalidState, fromDisk, shell, shell},
		{"started from disk, kept error", domain.LaunchTUI, false, restore, refused(restore), protocol.CodeInvalidState, fromDisk, restore, line},
		{"ordinary", domain.LaunchACP, true, restore, errors.New(restore), protocol.CodeInternal, "", restore, restore},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := f.session(tc.name)
			run.Mode, run.ACP = tc.mode, tc.mode == domain.LaunchACP
			if err := c.store.CreateRun(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			if !tc.ordinary {
				if _, err := c.db.AdoptCarriedTrees(t.Context(), ada, []domain.RunID{run.ID}, "dev-test", time.Now()); err != nil {
					t.Fatalf("carry the tree: %v", err)
				}
			}
			c.runs.mu.Lock()
			c.runs.conversationErrs = map[domain.RunID]string{run.ID: tc.record}
			c.runs.mu.Unlock()
			params, _ := json.Marshal(protocol.RunConversationParams{RunID: string(run.ID), Action: protocol.RunConversationRetry})
			retry := func(who string, local *Local, want string) {
				t.Helper()
				c.runs.setErr(tc.err)
				defer c.runs.setErr(nil)
				if _, perr := local.Call(t.Context(), protocol.MethodRunConversation, params); perr == nil || perr.Code != tc.code || perr.Message != want {
					t.Errorf("%s reads the refused retry %+v, want code %d with %q", who, perr, tc.code, want)
				}
			}
			retry("Ada", c.srv.Local(ada), tc.lead+tc.why)
			retry("Ada's Assistant", c.srv.AssistantLocal(ada), tc.lead+tc.why)
			if err := c.db.TransferRun(t.Context(), run.ID, bob.ID); err != nil {
				t.Fatal(err)
			}
			retry("Bob", c.srv.Local(bob.ID), tc.lead+tc.why)
			retry("Bob's Assistant", c.srv.AssistantLocal(bob.ID), tc.lead+tc.want)
			if got := assistantRun(t, c.testEnv, bob.ID, run.ID).ConversationError; got != tc.want {
				t.Errorf("Bob's Assistant reads the record's conversation error %q, want %q", got, tc.want)
			}
		})
	}
}

// TestARetrysServerRefusalReadsAsWritten: a run.conversation the server
// itself refuses gives an Assistant that does not read the carried session
// the refusal as the session's owner reads it; a refusal that names what the
// session runs, and a failed open, give it the line.
func TestARetrysServerRefusalReadsAsWritten(t *testing.T) {
	c := newLiftEnv(t)
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{c.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	const restore = "open the agent conversation: restore conversation quokka-1: quokka words"
	c.runs.mu.Lock()
	c.runs.conversationErrs = map[domain.RunID]string{c.run.ID: restore}
	c.runs.mu.Unlock()
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	params, _ := json.Marshal(protocol.RunConversationParams{RunID: string(c.run.ID), Action: protocol.RunConversationRetry})
	invalid := func(why string) error { return fmt.Errorf("%w: %s", scheduler.ErrInvalidTransition, why) }
	for _, tc := range []struct {
		name   string
		err    error
		code   int
		hidden bool
	}{
		{"paused", invalid("session is paused; resume it first"), protocol.CodeInvalidState, false},
		{"agent running", invalid("the agent is running"), protocol.CodeInvalidState, false},
		{"conversation open", invalid("the session's conversation is open"), protocol.CodeInvalidState, false},
		{"switching", scheduler.ErrSwitching, protocol.CodeInternal, false},
		{"moving", scheduler.ErrMoving, protocol.CodeInternal, false},
		{"awake limit", fmt.Errorf("wake the session: %w", &scheduler.AwakeRefusal{Awake: 2, Limit: 2}), protocol.CodeUnavailable, false},
		{"memory", fmt.Errorf("wake the session: %w", scheduler.ErrMemoryPressure), protocol.CodeUnavailable, false},
		{"disk", fmt.Errorf("wake the session: %w", scheduler.ErrDiskFull), protocol.CodeUnavailable, false},
		{"signed out", fmt.Errorf("scheduler: Ada's Claude Code %w: no sign-in", scheduler.ErrSignedOut), protocol.CodeInvalidState, false},
		{"no added logins", scheduler.ErrNoAddedLogins, protocol.CodeInvalidState, false},
		{"environment pays", scheduler.EnvironmentPays("work", "ANTHROPIC_API_KEY"), protocol.CodeInvalidState, false},
		{"terminal program", invalid("quokka" + domain.TerminalProgramRuns), protocol.CodeInvalidState, true},
		{"restore", errors.New(restore), protocol.CodeInternal, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.runs.setErr(tc.err)
			defer c.runs.setErr(nil)
			want := tc.err.Error()
			if tc.hidden {
				want = line
			}
			for _, reader := range []struct {
				who   string
				local *Local
				want  string
			}{{"Ada", c.srv.Local(c.member.ID), tc.err.Error()}, {"Bob's Assistant", c.srv.AssistantLocal(bob.ID), want}} {
				if _, perr := reader.local.Call(t.Context(), protocol.MethodRunConversation, params); perr == nil || perr.Code != tc.code || perr.Message != reader.want {
					t.Errorf("%s reads the refused retry %+v, want code %d with %q", reader.who, perr, tc.code, reader.want)
				}
			}
		})
	}
}

// TestARetryReadsAsTheTreeIsWhenItReturns: a refused run.conversation of a
// session whose tree is carried while the conversation opens gives, to an
// Assistant outside the tree, the line.
func TestARetryReadsAsTheTreeIsWhenItReturns(t *testing.T) {
	c := newLiftEnv(t)
	c.srv.cfg.CarryAnswersOn = carryOn
	ada := c.member.ID
	setUp(t, c.testEnv, ada, time.Now())
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	run := string(c.run.ID)
	c.runs.setErr(errors.New("open the agent conversation: restore conversation quokka-1: quokka words"))
	c.runs.onOpen = func() {
		if _, perr := carryCall(t, c.testEnv, fromDevice(t, ada), ada, protocol.MethodAssistantCarryAdopt, protocol.CarryAdoptParams{RunIDs: []string{run}}); perr != nil {
			t.Errorf("carry the tree: %v", perr)
		}
	}
	params, _ := json.Marshal(protocol.RunConversationParams{RunID: run, Action: protocol.RunConversationRetry})
	_, perr := c.srv.AssistantLocal(bob.ID).Call(t.Context(), protocol.MethodRunConversation, params)
	if want := fmt.Sprintf(carry.HiddenLine, "Ada"); perr == nil || perr.Code != protocol.CodeInternal || perr.Message != want {
		t.Errorf("Bob's Assistant reads the refused retry %+v, want code %d with %q", perr, protocol.CodeInternal, want)
	}
}

// TestRunGetReadsACarriedSessionsRefusalsByKind: run.get gives another
// member's Assistant the line in place of git's error and the note of a
// carried session's unpublished branch, no branch its agent named, and the
// line in place of its refused checkout's error and what its VM reported;
// the member reads them as written.
func TestRunGetReadsACarriedSessionsRefusalsByKind(t *testing.T) {
	c := newLiftEnv(t)
	ctx := t.Context()
	run := c.run.ID
	const branch = "cloudfield/quokka-login"
	if err := c.db.SetRunBranch(ctx, run, branch, domain.BranchByAgent); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.UpdateRunStatus(ctx, run, domain.RunRunning, "", domain.ActivityWorking, nil, nil); err != nil {
		t.Fatal(err)
	}
	written := protocol.PublishRefusal{Branch: branch, Outcome: string(domain.PublishCommitFailed), Error: "quokka hook", Note: "quokka note"}
	c.runs.mu.Lock()
	c.runs.refusals = map[domain.RunID][]protocol.PublishRefusal{run: {written}}
	c.runs.mu.Unlock()
	if err := c.db.SetCheckoutRefused(ctx, run, run, time.Now(), "quokka error", "quokka reported"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{run}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	params := json.RawMessage(`{"run_id":"` + string(run) + `"}`)
	get := func(who string, local *Local) protocol.Run {
		t.Helper()
		raw, perr := local.Call(ctx, protocol.MethodRunGet, params)
		if perr != nil {
			t.Fatalf("%s: run.get: %v", who, perr)
		}
		var out protocol.RunResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Run.PublishRefusals) != 1 || out.Run.CheckoutRefused == nil {
			t.Fatalf("%s reads refusals %+v and refused checkout %+v, want one of each", who, out.Run.PublishRefusals, out.Run.CheckoutRefused)
		}
		return out.Run
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	agent := get("Bob's Assistant", c.srv.AssistantLocal(bob.ID))
	if p := agent.PublishRefusals[0]; p.Branch != "" || p.Error != line || p.Note != line {
		t.Errorf("Bob's Assistant reads the unpublished branch %+v, want no branch and the line as its error and note", p)
	}
	if r := agent.CheckoutRefused; r.Error != line || r.Reported != line {
		t.Errorf("Bob's Assistant reads the refused checkout %+v, want the line as its error and report", r)
	}
	person := get("Bob", c.srv.Local(bob.ID))
	if p := person.PublishRefusals[0]; p != written {
		t.Errorf("Bob reads the unpublished branch %+v, want %+v", p, written)
	}
	if r := person.CheckoutRefused; r.Error != "quokka error" || r.Reported != "quokka reported" {
		t.Errorf("Bob reads the refused checkout %+v, want it as written", r)
	}
}
