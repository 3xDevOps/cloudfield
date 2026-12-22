package carry_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type unreadableMarks struct{ store.CarryStore }

func (unreadableMarks) WroteCarried(context.Context, domain.RunID) (domain.MemberID, error) {
	return "", errors.New("disk I/O error")
}

func TestReadableByKind(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root, outside := f.run(t, f.owner.ID), f.run(t, f.owner.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		reader carry.Viewer
		run    domain.RunID
		want   bool
	}{
		{"the owner's Assistant", carry.Viewer{Member: f.owner.ID}, root.ID, true},
		{"another member's Assistant", carry.Viewer{Member: f.other.ID}, root.ID, false},
		{"another member as a person", carry.Person(f.other.ID), root.ID, true},
		{"a session of the tree", carry.Viewer{Member: f.owner.ID, Run: root.ID}, root.ID, true},
		{"the owner's session outside the tree", carry.Viewer{Member: f.owner.ID, Run: outside.ID}, root.ID, false},
		{"another member, of a tree nobody carries", carry.Viewer{Member: f.other.ID}, outside.ID, true},
	} {
		if got := f.svc.Readable(ctx, c.reader, c.run); got != c.want {
			t.Errorf("%s reads = %v, want %v", c.name, got, c.want)
		}
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	if got, hidden := f.svc.Reads(carry.Viewer{Member: f.other.ID}).Text(ctx, root.ID, "a summary"); got != line || !hidden {
		t.Errorf("another member's Assistant reads %q (hidden %v), want %q", got, hidden, line)
	}
	if got, hidden := f.svc.Reads(carry.Person(f.other.ID)).Text(ctx, root.ID, "a summary"); got != "a summary" || hidden {
		t.Errorf("another member reads %q (hidden %v), want the summary", got, hidden)
	}
	unread := carry.NewService(unreadableMarks{f.db}, &carrytest.Marks{}, nil)
	if unread.Readable(ctx, carry.Viewer{Member: f.owner.ID}, outside.ID) {
		t.Error("a failed read of the mark lets an agent read the text")
	}
	if !unread.Readable(ctx, carry.Person(f.other.ID), outside.ID) {
		t.Error("a failed read of the mark keeps the text from a person")
	}

	// Handed off, what the root wrote while carried stays its first
	// owner's: the new owner reads it as a person, not through an agent.
	if err := f.db.SetRunTitle(ctx, root.ID, "a title while carried"); err != nil {
		t.Fatal(err)
	}
	if err := f.db.TransferRun(ctx, root.ID, f.other.ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		reader carry.Viewer
		want   bool
	}{
		{"the owner it was written for, through their Assistant", carry.Viewer{Member: f.owner.ID}, true},
		{"the new owner's Assistant", carry.Viewer{Member: f.other.ID}, false},
		{"the new owner as a person", carry.Person(f.other.ID), true},
	} {
		if got := f.svc.Readable(ctx, c.reader, root.ID); got != c.want {
			t.Errorf("after a handoff %s reads = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestAnOutsideAgentReadsACarriedSessionsWaitAsTheLine: in a carried
// session's run.status event and its run an agent outside its tree reads
// the line in place of its wait's detail, and no source error; people and
// the owner's own agents read the wait as judged.
func TestAnOutsideAgentReadsACarriedSessionsWaitAsTheLine(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root := f.run(t, f.owner.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	judged := domain.RunWait{Kind: domain.WaitFault, Detail: "pr:acme/ibex#7 errored", Error: "ibex error"}
	hidden := domain.RunWait{Kind: domain.WaitFault, Detail: fmt.Sprintf(carry.HiddenLine, "Ada")}
	for _, c := range []struct {
		who   string
		reads *carry.Reads
		want  domain.RunWait
	}{
		{"another member's Assistant", f.svc.Reads(carry.Viewer{Member: f.other.ID}), hidden},
		{"the owner's Assistant", f.svc.Reads(carry.Viewer{Member: f.owner.ID}), judged},
		{"another member", f.svc.Reads(carry.Person(f.other.ID)), judged},
	} {
		wait := judged
		ev := c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: events.RunStatusPayload{To: domain.RunRunning, Wait: &wait}})
		if got := ev.Payload.(events.RunStatusPayload).Wait; *got != c.want {
			t.Errorf("%s reads run.status's wait as %+v, want %+v", c.who, *got, c.want)
		}
		run := protocol.Run{ID: string(root.ID), Wait: &wait}
		c.reads.WireRefusals(ctx, &run)
		if *run.Wait != c.want {
			t.Errorf("%s reads the run's wait as %+v, want %+v", c.who, *run.Wait, c.want)
		}
		if wait != judged {
			t.Errorf("%s's read changed the judged wait to %+v", c.who, wait)
		}
	}
}

// TestAnOutsideAgentReadsACarriedSessionsConversationErrorAsTheLine: in a
// carried session's run.sleep event and its run an agent outside its tree
// reads the line in place of why no conversation is open, and the server's
// own words for it as written; people and the owner's own agents, and
// every reader of an ordinary session, read each as written.
func TestAnOutsideAgentReadsACarriedSessionsConversationErrorAsTheLine(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root, ordinary := f.run(t, f.owner.ID), f.run(t, f.owner.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	const lost = "the conversation was kept in this Isolated session's own copy of the home, which went with its sandbox"
	for _, why := range []struct {
		text  string
		fixed bool
	}{
		{"", true},
		{"no conversation was recorded", true},
		{lost, true},
		{"Cloudfield has no resume command for gemini", true},
		{"the recorded conversation id is not one a command takes", true},
		{"a new conversation was asked for", true},
		{"the terminal runs a shell", true},
		{"the terminal runs a shell; no conversation was recorded", true},
		{"the agent exited with code 0", true},
		{"the agent exited with code -1; " + lost, true},
		{"the agent exited with code 1; Cloudfield has no resume command for gemini", true},
		{"open the agent conversation: restore conversation ibex-1: acphost: session/load: ibex", false},
		{"the agent exited with code 1: ibex", false},
		{"the agent exited with code 1; ibex", false},
		{"the terminal runs a shell\nibex", false},
		{"no conversation was recorded; ibex", false},
		{"Cloudfield has no resume command for gemini ibex", false},
		{"ibex: no conversation was recorded", false},
	} {
		for _, c := range []struct {
			who    string
			reads  *carry.Reads
			run    domain.RunID
			hidden bool
		}{
			{"another member's Assistant", f.svc.Reads(carry.Viewer{Member: f.other.ID}), root.ID, !why.fixed},
			{"another member's Assistant, of an ordinary session,", f.svc.Reads(carry.Viewer{Member: f.other.ID}), ordinary.ID, false},
			{"the owner's Assistant", f.svc.Reads(carry.Viewer{Member: f.owner.ID}), root.ID, false},
			{"another member", f.svc.Reads(carry.Person(f.other.ID)), root.ID, false},
		} {
			want := why.text
			if c.hidden {
				want = line
			}
			run := protocol.Run{ID: string(c.run), ConversationError: why.text}
			c.reads.WireRefusals(ctx, &run)
			if run.ConversationError != want {
				t.Errorf("%s reads the run's conversation error %q as %q, want %q", c.who, why.text, run.ConversationError, want)
			}
			ev := c.reads.Event(ctx, events.Event{RunID: c.run, Payload: events.RunSleepPayload{ConversationError: why.text, Agent: events.AgentStopped}})
			if got, sent := ev.Payload.(events.RunSleepPayload), (events.RunSleepPayload{ConversationError: want, Agent: events.AgentStopped}); got != sent {
				t.Errorf("%s reads run.sleep as %+v, want %+v", c.who, got, sent)
			}
		}
	}
}

// TestAnOutsideAgentReadsNoHoldTimeOfACarriedSession: in a carried
// session's run.status event an agent outside its tree reads no hold time,
// as it reads no wait; people and the owner's own agents read it.
func TestAnOutsideAgentReadsNoHoldTimeOfACarriedSession(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root := f.run(t, f.owner.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	held := f.now.Add(-time.Hour)
	elsewhere := f.run(t, f.other.ID)
	for _, c := range []struct {
		who   string
		reads *carry.Reads
		shown bool
	}{
		{"the owner", f.svc.Reads(carry.Person(f.owner.ID)), true},
		{"another member", f.svc.Reads(carry.Person(f.other.ID)), true},
		{"the owner's Assistant", f.svc.Reads(carry.Viewer{Member: f.owner.ID}), true},
		{"another member's Assistant", f.svc.Reads(carry.Viewer{Member: f.other.ID}), false},
		{"an agent in another tree", f.svc.Reads(carry.Viewer{Member: f.other.ID, Run: elsewhere.ID}), false},
	} {
		ev := c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: events.RunStatusPayload{To: domain.RunNeedsAttention, HeldSince: &held}})
		if got := ev.Payload.(events.RunStatusPayload).HeldSince; (got != nil) != c.shown {
			t.Errorf("%s reads the hold time as %v, want shown %v", c.who, got, c.shown)
		}
		changed := held.Add(time.Minute)
		run := *root
		run.Status, run.HeldForOwnerAt, run.StatusChangedAt, run.StartedAt = domain.RunNeedsAttention, &held, &changed, nil
		c.reads.DomainRun(ctx, &run)
		if got := run.StatusSince(); got == nil || got.Equal(held) != c.shown {
			t.Errorf("%s reads the held session's status time as %v, want the hold time %v: %v", c.who, got, held, c.shown)
		}
	}
}

// TestAnOutsideAgentReadsANoteNamingWhatACarriedAgentChoseAsTheLine: an
// agent outside a carried session's tree reads the line in place of a
// timeline note that names a host or a branch its agent chose, and any
// other note as written; people and the owner's own agents read every
// note as written.
func TestAnOutsideAgentReadsANoteNamingWhatACarriedAgentChoseAsTheLine(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root := f.run(t, f.owner.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	named := []string{"cloudfield: egress to ibex.example denied", "cloudfield: run-1 pushed ibex-branch through Cloudfield"}
	for _, c := range []struct {
		who    string
		reads  *carry.Reads
		hidden bool
	}{
		{"another member's Assistant", f.svc.Reads(carry.Viewer{Member: f.other.ID}), true},
		{"the owner's Assistant", f.svc.Reads(carry.Viewer{Member: f.owner.ID}), false},
		{"another member", f.svc.Reads(carry.Person(f.other.ID)), false},
	} {
		for _, text := range named {
			want := text
			if c.hidden {
				want = line
			}
			ev := c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: text, AgentNamed: true}})
			if got := ev.Payload.(events.TimelinePayload).Message; got != want {
				t.Errorf("%s reads the note %q as %q, want %q", c.who, text, got, want)
			}
		}
		ev := c.reads.Event(ctx, events.Event{RunID: root.ID, Time: time.Now(), Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: "outcome seen by owner"}})
		if got := ev.Payload.(events.TimelinePayload).Message; got != "outcome seen by owner" {
			t.Errorf("%s reads the server's note as %q", c.who, got)
		}
	}
}

// TestAnUntaggedNoteReadsAsOneNamingWhatTheAgentChoseWhenItWasOne: an
// untagged note on a carried tree reads as the line to an outside agent
// when it starts as a note naming what the agent chose did before such
// notes were tagged, whenever it was written, or when it was written
// before the server carried sessions; any other untagged note written
// since reads as written.
func TestAnUntaggedNoteReadsAsOneNamingWhatTheAgentChoseWhenItWasOne(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root := f.run(t, f.owner.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	since := f.db.CarriedSince()
	before, after := since.Add(-time.Hour), since.Add(time.Hour)
	outside := f.svc.Reads(carry.Viewer{Member: f.other.ID})
	for _, c := range []struct {
		message string
		at      time.Time
		hidden  bool
	}{
		{"allowed sudo apt-get install ibex", after, true},
		{"denied sudo rm -rf /srv/ibex", after, true},
		{"allowed automatically (Always allow, turned on by Ada): Run ibex --check", after, true},
		{"allowed automatically (Always allow, on by default): Run ibex --check", after, true},
		{"Allowed sudo apt-get install ibex", after, false},
		{"allowed sudoers edit", after, false},
		{"sudo allowed apt-get install ibex", after, false},
		{"allowed automatically: Run ibex --check", after, false},
		{"allowed automatically (Always ask, on by default): Run ibex --check", after, false},
		{"outcome seen by owner", before, true},
		{"outcome seen by owner", after, false},
	} {
		ev := outside.Event(ctx, events.Event{RunID: root.ID, Time: c.at, Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: c.message}})
		want := c.message
		if c.hidden {
			want = line
		}
		if got := ev.Payload.(events.TimelinePayload).Message; got != want {
			t.Errorf("another member's Assistant reads the untagged note %q of %s as %q, want %q", c.message, c.at, got, want)
		}
	}
}

func TestSessionReasonIsTextTheSessionWrote(t *testing.T) {
	for _, c := range []struct {
		reason   string
		activity domain.RunActivity
		want     bool
	}{
		{"blocked: the tests need a database", "", true},
		{"needs input: which branch?", domain.ActivityNeedsYou, true},
		{"agent: reading the logs", "", true},
		{"You've hit your limit", "", true},
		{"no update for 15m: waiting for the deploy", "", true},
		{domain.SandboxNotStartedReasonPrefix + "gitengine: " + domain.ResetFailed + " of session run-1: compare 'chosen' with its base commit: denied", "", true},
		{"a summary", domain.ActivityAnswered, true},
		{"no update for 15m", "", false},
		{domain.ReportedSuccessReason, "", false},
		{"Usage limit reached on Ada's account; ", "", false},
		{"turn ended without a report", domain.ActivityWaiting, false},
	} {
		if got := carry.SessionReason(c.reason, c.activity); got != c.want {
			t.Errorf("SessionReason(%q, %q) = %v, want %v", c.reason, c.activity, got, c.want)
		}
	}
}

func TestEveryCopyOfWhatACarriedSessionWroteReadsAsTheLine(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root := f.run(t, f.owner.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	if err := f.db.SetRunTitle(ctx, root.ID, "ibex title"); err != nil {
		t.Fatal(err)
	}
	root.Title = "ibex title"
	if _, err := f.db.SetCarriedTree(ctx, store.CarryWrite{Member: f.owner.ID, Run: root.ID, To: store.CarriedTakenOver,
		Source: store.CarrySourcePerson, Device: "dev-test", Version: 1, At: f.now}); err != nil {
		t.Fatal(err)
	}
	line, name := fmt.Sprintf(carry.HiddenLine, "Ada"), fmt.Sprintf(carry.HiddenTitle, "Ada")
	watching := f.run(t, f.other.ID)
	for _, c := range []struct {
		who    string
		reads  *carry.Reads
		hidden bool
	}{
		{"another member's Assistant", f.svc.Reads(carry.Viewer{Member: f.other.ID}), true},
		{"the owner's Assistant", f.svc.Reads(carry.Viewer{Member: f.owner.ID}), false},
		{"another member", f.svc.Reads(carry.Person(f.other.ID)), false},
	} {
		want := func(got, text, hidden string) {
			t.Helper()
			if c.hidden && got != hidden || !c.hidden && got != text {
				t.Errorf("%s reads %q, want %q", c.who, got, map[bool]string{true: hidden, false: text}[c.hidden])
			}
		}
		notice := protocol.RunMessage{FromRunID: string(root.ID), Kind: "message", Body: "ibex notice"}
		c.reads.WireMessage(ctx, &notice)
		want(notice.Body, "ibex notice", line)
		packet := protocol.EvidencePacket{RunID: string(root.ID), Objective: "a task a person typed", NextAction: "ibex next",
			UnresolvedFacts: []string{"ibex fact"}}
		c.reads.WirePacket(ctx, &packet, "")
		want(packet.Objective, "a task a person typed", "a task a person typed")
		want(packet.NextAction, "ibex next", line)
		want(packet.UnresolvedFacts[0], "ibex fact", line)
		inputs := c.reads.Inputs(ctx, root.ID, []domain.RunInputRequest{{ID: "carry-1", SessionID: domain.CarrySessionID, Title: "Start ibex title?"},
			{ID: "sudo-1", SessionID: domain.SudoSessionID, Kind: "permission", Title: "Run as 'root' in /work: ibexcmd"}})
		want(inputs[0].Title, "Start ibex title?", name)
		want(inputs[1].Title, "Run as 'root' in /work: ibexcmd", line)
		ev := c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: events.RunInputPayload{PendingInputs: []domain.RunInputRequest{
			{ID: "carry-1", SessionID: domain.CarrySessionID, Title: "Start ibex title?"}}}})
		want(ev.Payload.(events.RunInputPayload).PendingInputs[0].Title, "Start ibex title?", name)
		agents := []domain.RunInputRequest{{ID: "sudo-ibex", SessionID: "ibex-session", Kind: "permission"}, {ID: "ibex-ask", SessionID: "ibex-session", Kind: "question"}}
		ev = c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: events.RunInputPayload{PendingInputs: agents}})
		hid, again := ev.Payload.(events.RunInputPayload).PendingInputs, c.reads.Inputs(ctx, root.ID, slices.Clone(agents))
		for i, in := range hid {
			own := in == agents[i]
			if c.hidden && (own || strings.Contains(in.ID+in.SessionID, "ibex") || strings.HasPrefix(in.ID, domain.SudoRequestPrefix) ||
				in != again[i] || in.ID != c.reads.RequestID(root.ID, agents[i].ID) || in.ID == hid[1-i].ID) || !c.hidden && !own {
				t.Errorf("%s reads the agent's request %+v as %+v, then %+v", c.who, agents[i], in, again[i])
			}
		}
		if inputs[1].ID != "sudo-1" || inputs[1].SessionID != domain.SudoSessionID {
			t.Errorf("%s reads the server's sudo request as %+v", c.who, inputs[1])
		}
		ev = c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: events.AgentEventPayload{Kind: events.AgentToolCall, Detail: "ibex detail"}})
		want(ev.Payload.(events.AgentEventPayload).Detail, "ibex detail", line)
		ev = c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: events.AssistantNoticePayload{MemberID: f.other.ID, RunID: root.ID,
			Kind: events.AssistantNoticeFinished, Title: `Session "ibex title": ibex reason`, Body: "ibex reason"}})
		toast := ev.Payload.(events.AssistantNoticePayload)
		want(toast.Title, `Session "ibex title": ibex reason`, name)
		want(toast.Body, "ibex reason", line)
		ev = c.reads.Event(ctx, events.Event{RunID: watching.ID, Payload: events.AssistantNoticePayload{MemberID: f.other.ID, RunID: watching.ID,
			SourceRunID: root.ID, Kind: events.AssistantNoticeFinished, Title: "ibex pull request", Body: "ibex checks failed"}})
		toast = ev.Payload.(events.AssistantNoticePayload)
		want(toast.Title, "ibex pull request", name)
		want(toast.Body, "ibex checks failed", line)
		read := *root
		read.Model, read.RefusedModel, read.ModelError, read.Effort = "ibex-model", "ibex-asked", "ibex refused", "ibex-effort"
		read.WorkingBranch, read.Extras = "ibex-switch", []domain.RunRepo{{WorkingBranch: "ibex-extra"}}
		c.reads.DomainRun(ctx, &read)
		want(read.Title, root.Title, name)
		want(read.Model+read.RefusedModel+read.ModelError+read.Effort, "ibex-modelibex-askedibex refusedibex-effort", "")
		want(read.WorkingBranch+read.Extras[0].WorkingBranch, "ibex-switchibex-extra", "")
		wire := protocol.Run{ID: string(root.ID), Model: "ibex-model", RefusedModel: "ibex-asked", ModelError: "ibex refused", Effort: "ibex-effort",
			WorkingBranch: "ibex-switch", Repos: []protocol.RunRepo{{WorkingBranch: "ibex-extra"}}}
		c.reads.WireRun(ctx, &wire)
		want(wire.Model+wire.RefusedModel+wire.ModelError+wire.Effort, "ibex-modelibex-askedibex refusedibex-effort", "")
		want(wire.WorkingBranch+wire.Repos[0].WorkingBranch, "ibex-switchibex-extra", "")
		ev = c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: events.RunDiffPayload{WorkingBranch: "ibex-switch"}})
		want(ev.Payload.(events.RunDiffPayload).WorkingBranch, "ibex-switch", "")
		child := protocol.Child{RunID: string(root.ID), Model: "ibex-model"}
		c.reads.WireChild(ctx, &child, root)
		want(child.Model, "ibex-model", "")
		ev = c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: events.RunModelPayload{Model: "ibex-model"}})
		want(ev.Payload.(events.RunModelPayload).Model, "ibex-model", "")
		ev = c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: events.RunEffortPayload{Effort: "ibex-effort"}})
		want(ev.Payload.(events.RunEffortPayload).Effort, "ibex-effort", "")
	}
}
