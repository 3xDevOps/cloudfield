package memberevent

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

type wakeFixture struct {
	t      *testing.T
	ctx    context.Context
	path   string
	db     *store.DB
	rec    *Recorder
	ws     *domain.Workspace
	member domain.MemberID
	run    *domain.Run
	now    time.Time
	held   bool
	levels map[string]string
}

// newWakeFixture is a member who has sent their Assistant a prompt, with
// no grant and no Pause, and a session of theirs, recorded with wakes on.
func newWakeFixture(t *testing.T) *wakeFixture {
	t.Helper()
	f := &wakeFixture{t: t, ctx: context.Background(), now: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC),
		levels: map[string]string{KindQuestion: "own", KindInput: "own", KindStall: "server", KindReport: "own"}}
	f.path = filepath.Join(t.TempDir(), "cloudfield.db")
	db, err := storetest.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f.db = db
	f.ws = &domain.Workspace{Name: "proj"}
	if err = db.CreateWorkspace(f.ctx, f.ws); err != nil {
		t.Fatal(err)
	}
	m := &domain.Member{DisplayName: "ada", TailnetLogin: "ada@example.com", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(f.ctx, m); err != nil {
		t.Fatal(err)
	}
	f.member = m.ID
	if err = db.GrantWorkspace(f.ctx, f.ws.ID, m.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err = db.MarkAssistantFirstPrompt(f.ctx, m.ID, f.now); err != nil {
		t.Fatal(err)
	}
	f.run = &domain.Run{WorkspaceID: f.ws.ID, MemberID: m.ID, Task: "fix the auth bug", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err = db.CreateRun(f.ctx, f.run); err != nil {
		t.Fatal(err)
	}
	f.rec = &Recorder{Store: db, Now: func() time.Time { return f.now }, Wake: true,
		Level: func(_ context.Context, _ domain.MemberID, kind string, _ *domain.Run) (string, error) {
			return f.levels[kind], nil
		},
		Held: func(context.Context, domain.MemberID) (bool, error) { return f.held, nil }}
	return f
}

func (f *wakeFixture) record(e Event) {
	f.t.Helper()
	if e.Member == "" {
		e.Member = f.member
	}
	if e.Run == nil && e.RunID == "" {
		e.RunID = f.run.ID
	}
	if err := f.rec.Record(f.ctx, e); err != nil {
		f.t.Fatal(err)
	}
}

func (f *wakeFixture) question(id string, p store.MemberEventPayload) {
	f.t.Helper()
	f.record(Event{NeedKey: domain.QuestionNeed(id), Kind: KindQuestion, Payload: p})
}

// event is the member's recorded event for need, nil for none.
func (f *wakeFixture) event(need string) *store.MemberEvent {
	f.t.Helper()
	e := &store.MemberEvent{MemberID: f.member, NeedKey: need, Kind: "probe", State: store.MemberEventDropped, CreatedAt: f.now}
	created, err := f.db.RecordMemberEvent(f.ctx, e)
	if err != nil {
		f.t.Fatal(err)
	}
	if created {
		return nil
	}
	return e
}

func TestEveryOwnSessionOfAnAssistantMemberIsRecorded(t *testing.T) {
	t.Parallel()
	f := newWakeFixture(t)
	f.question("q1", store.MemberEventPayload{Urgency: "blocking"})
	e := f.event(domain.QuestionNeed("q1"))
	if e == nil || e.State != store.MemberEventOpen || e.Payload.Route != "waits for a turn your Assistant starts on its own to prepare a pick" {
		t.Fatalf("event = %+v; want an open event for a member with no grant and no Pause", e)
	}
}

func TestWakeEligibilityIgnoresGrantCoverage(t *testing.T) {
	t.Parallel()
	for _, grant := range []bool{false, true} {
		f := newWakeFixture(t)
		if grant {
			if _, err := f.db.SetGrant(f.ctx, store.GrantChange{Member: f.member, Workspace: f.ws.ID,
				Capabilities: []store.GrantCapability{store.CapActMessage}, Writer: store.GrantWriter{By: f.member, Via: "cli"}}); err != nil {
				t.Fatal(err)
			}
		}
		f.question("q1", store.MemberEventPayload{Urgency: "blocking"})
		e := f.event(domain.QuestionNeed("q1"))
		if e == nil || e.State != store.MemberEventOpen || e.Payload.GrantID != "" {
			t.Fatalf("grant %v: event = %+v; want open, with no grant recorded as covering it", grant, e)
		}
	}
}

func TestIneligibleMemberEventsGoToInbox(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		setup func(f *wakeFixture)
		want  string
	}{
		{"off", func(f *wakeFixture) {
			if err := f.db.PutAssistantSettings(f.ctx, f.member, store.AssistantSettings{Off: true}); err != nil {
				t.Fatal(err)
			}
			// Off leaves the member out of AssistantWakeMembers; a grant keeps
			// them recorded.
			if _, err := f.db.SetGrant(f.ctx, store.GrantChange{Member: f.member, Workspace: f.ws.ID, Capabilities: []store.GrantCapability{store.CapActMessage}, Writer: store.GrantWriter{By: f.member, Via: "cli"}}); err != nil {
				t.Fatal(err)
			}
		}, "the Assistant is off: Settings → Assistant → Use the Assistant"},
		{"held", func(f *wakeFixture) { f.held = true },
			"held since you turned the Assistant off: review what resumes in Settings → Assistant, then choose Resume these"},
		{"never used", func(f *wakeFixture) {
			other := &domain.Member{DisplayName: "bob", TailnetLogin: "bob@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
			if err := f.db.CreateMember(f.ctx, other); err != nil {
				t.Fatal(err)
			}
			if err := f.db.GrantWorkspace(f.ctx, f.ws.ID, other.ID, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.SetGrant(f.ctx, store.GrantChange{Member: other.ID, Workspace: f.ws.ID, Capabilities: []store.GrantCapability{store.CapActMessage}, Writer: store.GrantWriter{By: other.ID, Via: "cli"}}); err != nil {
				t.Fatal(err)
			}
			run := &domain.Run{WorkspaceID: f.ws.ID, MemberID: other.ID, Task: "rotate keys", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
			if err := f.db.CreateRun(f.ctx, run); err != nil {
				t.Fatal(err)
			}
			f.member, f.run = other.ID, run
		}, "the member has not used the Assistant"},
		{"wake hold", func(f *wakeFixture) {
			if err := f.db.HoldWakes(f.ctx, store.WakeHold{Member: f.member, Reason: store.WakeHoldSignedOut, Agent: "claude",
				Error: "not signed in", Since: f.now}); err != nil {
				t.Fatal(err)
			}
		}, "your Assistant is signed out of claude: it prepares nothing until you sign it in again"},
		{"paused", func(f *wakeFixture) {
			if _, err := f.db.PauseDelegates(f.ctx, f.member, store.GrantWriter{By: f.member, Via: "cli"}); err != nil {
				t.Fatal(err)
			}
		}, "paused at "},
		{"revoked", func(f *wakeFixture) {
			w := store.GrantWriter{By: f.member, Via: "cli"}
			if _, err := f.db.SetGrant(f.ctx, store.GrantChange{Member: f.member, Workspace: f.ws.ID, Capabilities: []store.GrantCapability{store.CapActMessage}, Writer: w}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.RevokeGrant(f.ctx, f.member, f.ws.ID, w); err != nil {
				t.Fatal(err)
			}
		}, "the grant in workspace proj is revoked"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newWakeFixture(t)
			c.setup(f)
			f.question("q1", store.MemberEventPayload{Urgency: "blocking"})
			e := f.event(domain.QuestionNeed("q1"))
			if e == nil || e.State != store.MemberEventInbox || !strings.HasPrefix(e.Payload.Route, c.want) {
				t.Fatalf("event = %+v; want it in the inbox, routed %q", e, c.want)
			}
		})
	}
	f := newWakeFixture(t)
	f.rec.Wake = false
	if el, err := f.rec.Eligible(f.ctx, f.member, f.ws.ID); err != nil || el.Wake || el.Reason != "your Assistant does not start turns on its own on this server" {
		t.Fatalf("switch off: Eligible = %+v, %v; want no wake, with the reason", el, err)
	}
}

func TestEventCarriesTreeRootAndLevel(t *testing.T) {
	t.Parallel()
	f := newWakeFixture(t)
	f.levels[KindQuestion] = "team"
	child := &domain.Run{WorkspaceID: f.ws.ID, MemberID: f.member, Task: "write the tests", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := f.db.CreateRun(f.ctx, child); err != nil {
		t.Fatal(err)
	}
	child.RootRunID = f.run.ID
	f.record(Event{NeedKey: domain.QuestionNeed("q1"), Kind: KindQuestion, Run: child})
	f.record(Event{NeedKey: domain.InputNeed(f.run.ID, "p1"), Kind: KindInput})
	if e := f.event(domain.QuestionNeed("q1")); e == nil || e.TreeRoot != f.run.ID || e.Level != "team" {
		t.Fatalf("subsession's event = %+v; want its tree root %s and level team", e, f.run.ID)
	}
	if e := f.event(domain.InputNeed(f.run.ID, "p1")); e == nil || e.TreeRoot != f.run.ID || e.Level != "own" {
		t.Fatalf("root session's event = %+v; want its own id as tree root and level own", e)
	}
}

func TestUnknownEventKindIsOutside(t *testing.T) {
	t.Parallel()
	f := newWakeFixture(t)
	f.record(Event{NeedKey: "detector:x", Kind: "detector"})
	if e := f.event("detector:x"); e == nil || e.Level != "outside" {
		t.Fatalf("event of a kind with no level = %+v; want outside", e)
	}
	f.rec.Level = nil
	f.question("q1", store.MemberEventPayload{Urgency: "blocking"})
	if e := f.event(domain.QuestionNeed("q1")); e == nil || e.Level != "outside" {
		t.Fatalf("event with no level reader = %+v; want outside", e)
	}
}

func TestPersonOnlyQuestionIsWoken(t *testing.T) {
	t.Parallel()
	f := newWakeFixture(t)
	f.question("q1", store.MemberEventPayload{Urgency: "blocking", InPerson: true})
	if e := f.event(domain.QuestionNeed("q1")); e == nil || e.State != store.MemberEventOpen {
		t.Fatalf("question for a person = %+v; want open, so a wake records a pick for it", e)
	}
}

func TestSwitchOffRecordsAsBeforeWake(t *testing.T) {
	t.Parallel()
	f := newWakeFixture(t)
	f.rec.Wake = false
	f.question("q0", store.MemberEventPayload{Urgency: "blocking"})
	if e := f.event(domain.QuestionNeed("q0")); e != nil {
		t.Fatalf("event of a member with no grant, switch off = %+v; want none", e)
	}
	if _, err := f.db.SetGrant(f.ctx, store.GrantChange{Member: f.member, Workspace: f.ws.ID,
		Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, Writer: store.GrantWriter{By: f.member, Via: "cli"}}); err != nil {
		t.Fatal(err)
	}
	f.question("q1", store.MemberEventPayload{Urgency: "blocking"})
	f.question("q2", store.MemberEventPayload{Urgency: "blocking", InPerson: true})
	f.record(Event{NeedKey: domain.InputNeed(f.run.ID, "p1"), Kind: KindInput})
	for need, want := range map[string]Route{
		domain.QuestionNeed("q1"):        {store.MemberEventOpen, "inside a grant and needs judgement"},
		domain.QuestionNeed("q2"):        {store.MemberEventInbox, "for a person"},
		domain.InputNeed(f.run.ID, "p1"): {store.MemberEventInbox, "outside any grant"},
	} {
		e := f.event(need)
		if e == nil || e.State != want.State || e.Payload.Route != want.Reason || e.TreeRoot != "" || e.Level != "" {
			t.Fatalf("%s = %+v; want %+v with no tree root or level", need, e, want)
		}
	}
}

func TestSettlingAWokenEventHandlesIt(t *testing.T) {
	t.Parallel()
	f := newWakeFixture(t)
	need := domain.QuestionNeed("q1")
	f.question("q1", store.MemberEventPayload{Urgency: "blocking"})
	if moved, err := f.db.MoveMemberEvent(f.ctx, f.member, need, store.MemberEventOpen, store.MemberEventWoken, f.now); err != nil || !moved {
		t.Fatalf("move to woken = %v, %v", moved, err)
	}
	f.question("q1", store.MemberEventPayload{Settled: "answered"})
	if e := f.event(need); e == nil || e.State != store.MemberEventHandled {
		t.Fatalf("settled woken event = %+v; want handled", e)
	}
}

func TestSettingsAloneDoNotEnrolWakes(t *testing.T) {
	t.Parallel()
	f := newWakeFixture(t)
	other := &domain.Member{DisplayName: "bob", TailnetLogin: "bob@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := f.db.CreateMember(f.ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := f.db.GrantWorkspace(f.ctx, f.ws.ID, other.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.db.SetAssistantTemporary(f.ctx, other.ID, true); err != nil {
		t.Fatal(err)
	}
	// A conversation from before this release is no prompt sent since.
	if err := f.db.PutAssistantSession(f.ctx, &store.AssistantSession{MemberID: other.ID, Agent: "claude", HarnessSessionID: "older"}); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: f.ws.ID, MemberID: other.ID, Task: "rotate keys", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := f.db.CreateRun(f.ctx, run); err != nil {
		t.Fatal(err)
	}
	f.member = other.ID
	f.record(Event{NeedKey: domain.QuestionNeed("q1"), Kind: KindQuestion, RunID: run.ID})
	if e := f.event(domain.QuestionNeed("q1")); e != nil {
		t.Fatalf("event of a member who only set temporary mode and has an older conversation = %+v; want none", e)
	}
	if err := f.db.MarkAssistantFirstPrompt(f.ctx, other.ID, f.now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ResetAssistantSession(f.ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	f.record(Event{NeedKey: domain.QuestionNeed("q2"), Kind: KindQuestion, RunID: run.ID})
	if e := f.event(domain.QuestionNeed("q2")); e == nil || e.State != store.MemberEventOpen {
		t.Fatalf("event after a sent prompt and New conversation = %+v; want open", e)
	}
	members, err := f.db.AssistantWakeMembers(f.ctx)
	if err != nil || len(members) != 2 {
		t.Fatalf("AssistantWakeMembers = %v, %v; want both members", members, err)
	}
}

func TestANeedOfASessionHandedOffWhileRecordingIsNotTheFormerOwners(t *testing.T) {
	t.Parallel()
	f := newWakeFixture(t)
	bob := &domain.Member{DisplayName: "bob", TailnetLogin: "bob@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := f.db.CreateMember(f.ctx, bob); err != nil {
		t.Fatal(err)
	}
	f.rec.Level = func(_ context.Context, _ domain.MemberID, kind string, _ *domain.Run) (string, error) {
		if err := f.db.TransferRun(f.ctx, f.run.ID, bob.ID); err != nil {
			return "", err
		}
		return "own", nil
	}
	f.question("q-1", store.MemberEventPayload{Urgency: "blocking"})
	if _, err := f.db.GetMemberEvent(f.ctx, f.member, domain.QuestionNeed("q-1")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("former owner's event = %v; want none", err)
	}
	if batches, err := f.db.WakeBatches(f.ctx, f.member); err != nil || len(batches) != 0 {
		t.Fatalf("former owner's batches = %+v, %v; want none", batches, err)
	}
}

// A closed question settles its event, out of any batch, whether the
// member still uses the Assistant, the level of a new event can be read,
// or the event went over budget.
func TestAClosedQuestionSettlesItsEventWhateverItsRouting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		after func(f *wakeFixture, need string)
	}{
		{"assistant off", func(f *wakeFixture, _ string) {
			if err := f.db.PutAssistantSettings(f.ctx, f.member, store.AssistantSettings{Off: true}); err != nil {
				f.t.Fatal(err)
			}
		}},
		{"level unreadable", func(f *wakeFixture, _ string) {
			f.rec.Level = func(context.Context, domain.MemberID, string, *domain.Run) (string, error) {
				return "", errors.New("level read failed")
			}
		}},
		{"over budget", func(f *wakeFixture, need string) {
			if moved, err := f.db.MoveMemberEvent(f.ctx, f.member, need, store.MemberEventOpen, store.MemberEventOverBudget, f.now); err != nil || !moved {
				f.t.Fatalf("move over budget = %v, %v", moved, err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWakeFixture(t)
			f.question("q1", store.MemberEventPayload{Urgency: "blocking"})
			need := domain.QuestionNeed("q1")
			if e := f.event(need); e == nil || e.State != store.MemberEventOpen || e.BatchID == "" {
				t.Fatalf("event = %+v; want open in a batch", e)
			}
			tc.after(f, need)
			f.question("q1", store.MemberEventPayload{Settled: "answered"})
			if e := f.event(need); e == nil || e.State != store.MemberEventHandled || e.BatchID != "" {
				t.Fatalf("event once answered = %+v; want handled, out of any batch", e)
			}
		})
	}
}

// A need is recorded for the member only while they own its session and
// reach every workspace it touches: a revoked workspace, or a handoff while
// it is routed to the inbox or the digest, records nothing.
func TestANeedIsRecordedOnlyWhileTheMemberReachesItsSession(t *testing.T) {
	t.Parallel()
	for _, revoke := range []string{"primary", "extra"} {
		t.Run(revoke, func(t *testing.T) {
			t.Parallel()
			f := newWakeFixture(t)
			extra := &domain.Workspace{Name: "lib"}
			if err := f.db.CreateWorkspace(f.ctx, extra); err != nil {
				t.Fatal(err)
			}
			if err := f.db.GrantWorkspace(f.ctx, extra.ID, f.member, ""); err != nil {
				t.Fatal(err)
			}
			if err := f.db.SetRunRepos(f.ctx, f.run.ID, []domain.RunRepo{{WorkspaceID: extra.ID, Name: "lib", Path: "/work/lib", BaseBranch: "main"}}); err != nil {
				t.Fatal(err)
			}
			ws := f.ws.ID
			if revoke == "extra" {
				ws = extra.ID
			}
			if err := f.db.RevokeWorkspaceGrant(f.ctx, ws, f.member, ""); err != nil {
				t.Fatal(err)
			}
			f.question("q1", store.MemberEventPayload{Urgency: "blocking"})
			if e := f.event(domain.QuestionNeed("q1")); e != nil {
				t.Fatalf("event after the %s workspace was revoked = %+v; want none", revoke, e)
			}
		})
	}
	for _, route := range []string{store.MemberEventInbox, store.MemberEventDigest} {
		t.Run("handoff to "+route, func(t *testing.T) {
			t.Parallel()
			f := newWakeFixture(t)
			bob := &domain.Member{DisplayName: "bob", TailnetLogin: "bob@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
			if err := f.db.CreateMember(f.ctx, bob); err != nil {
				t.Fatal(err)
			}
			p := store.MemberEventPayload{Urgency: "blocking"}
			if route == store.MemberEventInbox {
				f.held = true
			} else {
				p.Urgency = "fyi"
			}
			f.rec.Level = func(context.Context, domain.MemberID, string, *domain.Run) (string, error) {
				return "own", f.db.TransferRun(f.ctx, f.run.ID, bob.ID)
			}
			f.question("q1", p)
			if e := f.event(domain.QuestionNeed("q1")); e != nil {
				t.Fatalf("former owner's event = %+v; want none", e)
			}
			if batches, err := f.db.WakeBatches(f.ctx, f.member); err != nil || len(batches) != 0 {
				t.Fatalf("former owner's batches = %+v, %v; want none", batches, err)
			}
		})
	}
}

// Only a usage limit's hold ends on its own; a sign-in or an agent change
// ends the others, whatever end they carry.
func TestOnlyAUsageLimitHoldEndsByTime(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)
	for reason, want := range map[string]bool{store.WakeHoldUsageLimit: false, store.WakeHoldSignedOut: true, store.WakeHoldUnsupported: true} {
		if got := Holds(&store.WakeHold{Reason: reason, Until: &past}, now); got != want {
			t.Errorf("%s hold that ended an hour ago holds = %v; want %v", reason, got, want)
		}
	}
}

// writeSignal is a store that signals at as each event write begins.
type writeSignal struct {
	*store.DB
	at chan<- struct{}
}

func (w writeSignal) RecordMemberEvent(ctx context.Context, e *store.MemberEvent) (bool, error) {
	w.at <- struct{}{}
	return w.DB.RecordMemberEvent(ctx, e)
}

// A report is moved past by the session's status sequence number, however
// its recording and the session's status change share the writer: the
// next reading settles it, and a turn starts nothing for it.
func TestAReportRecordedWhileTheStatusChangesIsMovedPast(t *testing.T) {
	t.Parallel()
	for name, reading := range map[string]bool{"turn": false, "reading, then turn": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newWakeFixture(t)
			f.rec.Now = time.Now
			if _, err := f.db.UpdateRunStatus(f.ctx, f.run.ID, domain.RunNeedsAttention, domain.BlockedReasonPrefix+"the tests need a database", "", nil, nil); err != nil {
				t.Fatal(err)
			}
			read, err := f.db.GetRun(f.ctx, f.run.ID)
			if err != nil {
				t.Fatal(err)
			}
			need := domain.ReportNeed(read.ID, read.StatusSeq)
			raw, err := sql.Open("sqlite", "file:"+f.path+"?_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = raw.Close() })
			writer, err := raw.Conn(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = writer.ExecContext(f.ctx, "BEGIN IMMEDIATE"); err != nil {
				t.Fatal(err)
			}
			at := make(chan struct{}, 1)
			f.rec.Store = writeSignal{DB: f.db, at: at}
			changed, recorded := make(chan error, 1), make(chan error, 1)
			go func() {
				_, uerr := f.db.UpdateRunStatus(f.ctx, f.run.ID, domain.RunRunning, "", "", nil, nil)
				changed <- uerr
			}()
			time.Sleep(50 * time.Millisecond)
			go func() {
				recorded <- f.rec.Record(f.ctx, Event{Member: f.member, NeedKey: need, Kind: KindReport, Run: read})
			}()
			select {
			case <-at:
			case err = <-recorded:
				t.Fatalf("recording while another writer holds the database = %v; want it writing the event", err)
			}
			time.Sleep(50 * time.Millisecond)
			select {
			case err = <-changed:
				t.Fatalf("status change while another writer holds the database = %v; want it waiting", err)
			case err = <-recorded:
				t.Fatalf("recording while another writer holds the database = %v; want it waiting", err)
			default:
			}
			if _, err = writer.ExecContext(f.ctx, "ROLLBACK"); err != nil {
				t.Fatal(err)
			}
			if err = <-changed; err != nil {
				t.Fatal(err)
			}
			if err = <-recorded; err != nil {
				t.Fatal(err)
			}
			_ = writer.Close()
			e, err := f.db.GetMemberEvent(f.ctx, f.member, need)
			if err != nil || e.BatchID == "" {
				t.Fatalf("report's event = %+v, %v; want recorded in a batch", e, err)
			}
			later := time.Now().Add(time.Hour)
			if reading {
				if err = f.db.SettleGoneRunNeeds(f.ctx, f.member, f.run.ID, nil, later); err != nil {
					t.Fatal(err)
				}
				if got := f.event(need); got == nil || got.State != store.MemberEventHandled {
					t.Fatalf("report after a reading of the session that moved past it = %+v; want handled", got)
				}
			}
			if _, err = f.db.CloseWakeBatches(f.ctx, later); err != nil {
				t.Fatal(err)
			}
			if _, err = f.db.ClaimWake(f.ctx, e.BatchID, later); err != nil {
				t.Fatal(err)
			}
			start, err := f.db.StartWake(f.ctx, e.BatchID, later, 100)
			if err != nil || start.Started || start.State != store.WakeSkipped {
				t.Fatalf("turn for a report the session moved past = %+v, %v; want skipped, nothing started", start, err)
			}
			if got := f.event(need); got == nil || got.State != store.MemberEventHandled {
				t.Fatalf("report the session moved past = %+v; want handled", got)
			}
		})
	}
}
