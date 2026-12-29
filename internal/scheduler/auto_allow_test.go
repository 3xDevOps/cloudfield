package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A request is answered without a person only while the member who chose
// that could answer it themselves: they may still steer the session and
// nobody else holds its control.
func TestAutoAnswerOnlyWhileTheChooserCouldAnswer(t *testing.T) {
	ctl := control.New(control.Config{})
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = ctl })
	ctx := t.Context()
	bob := &domain.Member{DisplayName: "Bob", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(ctx, bob); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, HomeMemberID: e.member.ID, Task: "t", Harness: "fake",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	req := acphost.Request{Kind: acphost.RequestPermission, Title: "cd /tmp/x && rm -rf *"}
	answered := func() bool {
		t.Helper()
		_, ok := e.sched.autoAnswer(run.ID, req, nil)
		return ok
	}
	set := func(on bool, by domain.MemberID) {
		t.Helper()
		if err := e.db.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: run.ID, On: on, SetBy: by, SetAt: time.Now(),
			Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
			t.Fatal(err)
		}
	}
	if answered() {
		t.Fatal("answered with nothing chosen")
	}

	set(true, bob.ID)
	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeTimeline}}})
	if err != nil {
		t.Fatal(err)
	}
	auto, ok := e.sched.autoAnswer(run.ID, req, nil)
	if !ok || auto.By != string(bob.ID) || auto.From != domain.AutoAllowSession {
		t.Fatalf("with Bob's choice on = %+v, %v", auto, ok)
	}
	select {
	case ev := <-sub.Events():
		note, isNote := ev.Payload.(events.TimelinePayload)
		if !isNote || ev.RunID != run.ID || !note.AgentNamed || !strings.Contains(note.Message, "allowed automatically") ||
			!strings.Contains(note.Message, "Bob") || !strings.HasSuffix(note.Message, req.Title) {
			t.Fatalf("timeline entry = %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the automatic answer left no timeline entry")
	}

	lease, _, err := ctl.Acquire(string(run.ID), string(e.member.ID), "ada-tab", false)
	if err != nil {
		t.Fatal(err)
	}
	if answered() {
		t.Fatal("answered on Bob's choice while Ada holds the session's control")
	}
	if err := ctl.Release(string(run.ID), e.member.ID, lease.SessionID, lease.Generation); err != nil {
		t.Fatal(err)
	}
	if !answered() {
		t.Fatal("not answered once control was released")
	}

	if err := e.db.SetRunProtected(ctx, run.ID, true); err != nil {
		t.Fatal(err)
	}
	if answered() {
		t.Fatal("answered on Bob's choice after the session was protected from him")
	}
	set(true, e.member.ID)
	if !answered() {
		t.Fatal("not answered on the owner's own choice")
	}
	set(false, e.member.ID)
	if answered() {
		t.Fatal("answered after it was turned off")
	}
}

// A launch's choice is the session's own row, attributed to the launcher,
// and on its timeline.
func TestLaunchRecordsItsPermissionPromptsChoice(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	for prompts, on := range map[domain.PermissionPrompts]bool{domain.PermissionPromptsAllow: true, domain.PermissionPromptsAsk: false} {
		run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "t", "fake", domain.LaunchTUI,
			domain.LaunchOptions{PermissionPrompts: prompts, PermissionPromptsClient: domain.AutoAllowClientCLI})
		if err != nil {
			t.Fatal(err)
		}
		a, err := e.db.RunAutoAllow(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if a.On != on || a.From != domain.AutoAllowSession || a.SetBy != e.member.ID || a.Source != domain.AutoAllowSourceLaunch || a.Client != domain.AutoAllowClientCLI {
			t.Fatalf("launched with %q: %+v", prompts, a)
		}
	}
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "t", "fake", domain.LaunchTUI, domain.LaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if a, err := e.db.RunAutoAllow(ctx, run.ID); err != nil || a.From != "" {
		t.Fatalf("launched with no choice: %+v, %v", a, err)
	}
}

// crossing is a store where, during one decision's check of who may steer,
// the choice is turned off and the member who made it gets back the right
// to steer they had lost.
type crossing struct {
	store.Store
	during func()
}

func (c crossing) GetMember(ctx context.Context, id domain.MemberID) (*domain.Member, error) {
	if c.during != nil {
		c.during()
	}
	return c.Store.GetMember(ctx, id)
}

// A choice that was turned off and a right to steer that was given back
// while one request was being decided never held together, so the request
// waits.
func TestAutoAnswerNeedsTheChoiceAndTheRightToSteerAtOnce(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	bob := &domain.Member{DisplayName: "Bob", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(ctx, bob); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, HomeMemberID: e.member.ID, Task: "t", Harness: "fake",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, Protected: true}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	on := store.AutoAllowRow{RunID: run.ID, On: true, SetBy: bob.ID, SetAt: time.Now(), Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}
	if err := e.db.SetRunAutoAllow(ctx, on); err != nil {
		t.Fatal(err)
	}
	req := acphost.Request{Kind: acphost.RequestPermission, Title: "rm -rf *"}
	if _, ok := e.sched.autoAnswer(run.ID, req, nil); ok {
		t.Fatal("answered on the choice of a member who may not steer")
	}
	// That request ended Bob's choice; he makes it again, still unable to
	// steer the session.
	if err := e.db.SetRunAutoAllow(ctx, on); err != nil {
		t.Fatal(err)
	}

	plain := e.sched.cfg.Store
	crossed := false
	e.sched.cfg.Store = crossing{Store: plain, during: func() {
		if crossed {
			return
		}
		crossed = true
		off := on
		off.On, off.SetBy = false, e.member.ID
		if err := e.db.SetRunAutoAllow(ctx, off); err != nil {
			t.Error(err)
		}
		if err := e.db.SetRunProtected(ctx, run.ID, false); err != nil {
			t.Error(err)
		}
	}}
	if _, ok := e.sched.autoAnswer(run.ID, req, nil); ok || !crossed {
		t.Fatalf("answered (%v) on a choice turned off while its member's access came back (crossed %v)", ok, crossed)
	}
	e.sched.cfg.Store = plain
	if err := e.db.SetRunAutoAllow(ctx, on); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.sched.autoAnswer(run.ID, req, nil); !ok {
		t.Fatal("not answered once the choice and the right to steer both stand")
	}
}

// lostEnv is a scheduler that reads workspace access as the server does,
// Ada's and Bob's grants on its workspace and on lib, and a super admin who
// changes roles and grants.
type lostEnv struct {
	*testEnv
	root, bob *domain.Member
	lib       *domain.Workspace
}

func newLostEnv(t *testing.T) *lostEnv {
	t.Helper()
	e := &lostEnv{testEnv: newTestEnv(t, nil), lib: &domain.Workspace{Name: "lib", BaseBranch: "main"}}
	e.sched.cfg.Store = e.db
	ctx := t.Context()
	e.root = &domain.Member{DisplayName: "Root", PublicKey: testPublicKey(t), Color: "#4363d8", Role: domain.RoleSuperAdmin}
	e.bob = &domain.Member{DisplayName: "Bob", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	for _, m := range []*domain.Member{e.root, e.bob} {
		if err := e.db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.db.CreateWorkspace(ctx, e.lib); err != nil {
		t.Fatal(err)
	}
	for _, ws := range []domain.WorkspaceID{e.ws.ID, e.lib.ID} {
		for _, m := range []domain.MemberID{e.member.ID, e.bob.ID} {
			if err := e.db.GrantWorkspace(ctx, ws, m, e.root.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	return e
}

// run is a running Enhanced session of Ada's with lib as an extra
// repository, under parent when it is not empty.
func (e *lostEnv) run(t *testing.T, parent domain.RunID) *domain.Run {
	t.Helper()
	ctx := t.Context()
	r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, HomeMemberID: e.member.ID, Task: "t", Harness: "fake",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning,
		Extras: []domain.RunRepo{{WorkspaceID: e.lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main"}}}
	if parent == "" {
		if err := e.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	c, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent, RootRunID: parent, TreeKey: string(parent),
		WorkspaceID: e.ws.ID, OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "fake", Mode: domain.LaunchACP,
		Purpose: "help", Task: "help", IdempotencyKey: string(parent), RequestHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	r.ID = c.RunID
	if err := e.db.CreateRunWithID(ctx, r); err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *lostEnv) choose(t *testing.T, run domain.RunID, by domain.MemberID) {
	t.Helper()
	if err := e.db.SetRunAutoAllow(t.Context(), store.AutoAllowRow{RunID: run, On: true, SetBy: by, SetAt: time.Now(),
		Source: domain.AutoAllowSourceCard, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
}

func (e *lostEnv) answered(run domain.RunID) bool {
	_, ok := e.sched.autoAnswer(run, acphost.Request{Kind: acphost.RequestPermission, Title: "rm -rf *"}, nil)
	return ok
}

// ended reports whether run's own choice is the off that ended by's
// choice, or a handoff's when by is empty.
func (e *lostEnv) ended(t *testing.T, run domain.RunID, by domain.MemberID) bool {
	t.Helper()
	a, err := e.db.RunAutoAllow(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	source := domain.AutoAllowSourceSteerLost
	if by == "" {
		source = domain.AutoAllowSourceHandoff
	}
	return !a.On && a.From == domain.AutoAllowSession && a.Source == source && a.SetBy == by
}

// A request that arrives while the member who turned Always allow on may
// not steer the session ends that choice for good: given the right back,
// the session still asks, until a person who may steer it turns it on
// again. A handoff's own off stands in for it, and a removed member's
// choice ends the same way.
func TestARequestWhileTheChooserMayNotSteerEndsTheChoice(t *testing.T) {
	e := newLostEnv(t)
	ctx := t.Context()
	bob, ada := e.bob.ID, e.member.ID
	role := func(r domain.Role) func() error {
		return func() error { _, err := e.db.SetMemberRole(ctx, bob, r, e.root.ID); return err }
	}
	grant := func(ws domain.WorkspaceID) func() error {
		return func() error { return e.db.GrantWorkspace(ctx, ws, bob, e.root.ID) }
	}
	revoke := func(ws domain.WorkspaceID) func() error {
		return func() error { return e.db.RevokeWorkspaceGrant(ctx, ws, bob, e.root.ID) }
	}
	steerOthers := func(v string) func() error {
		return func() error { return e.db.SetWorkspaceSteerOthers(ctx, e.ws.ID, v) }
	}
	for _, c := range []struct {
		lost          string
		lose, restore func(run domain.RunID) error
		// endedBy is who the session's off names: Bob, or nobody after a
		// handoff, whose off it is.
		endedBy domain.MemberID
	}{
		{"Bob is a viewer", func(domain.RunID) error { return role(domain.RoleViewer)() }, func(domain.RunID) error { return role(domain.RoleCollaborator)() }, bob},
		{"the session is protected", func(r domain.RunID) error { return e.db.SetRunProtected(ctx, r, true) },
			func(r domain.RunID) error { return e.db.SetRunProtected(ctx, r, false) }, bob},
		{"the workspace keeps steering to admins", func(domain.RunID) error { return steerOthers(domain.SteerOthersAdminsOnly)() },
			func(domain.RunID) error { return steerOthers("")() }, bob},
		{"Bob's access to the workspace is revoked", func(domain.RunID) error { return revoke(e.ws.ID)() }, func(domain.RunID) error { return grant(e.ws.ID)() }, bob},
		{"Bob's access to an extra repository's workspace is revoked", func(domain.RunID) error { return revoke(e.lib.ID)() },
			func(domain.RunID) error { return grant(e.lib.ID)() }, bob},
		{"the session is handed to Bob", func(r domain.RunID) error { return e.db.TransferRun(ctx, r, bob) },
			func(r domain.RunID) error { return e.db.TransferRun(ctx, r, ada) }, ""},
		{"Bob is removed", func(domain.RunID) error { return e.db.DeleteMember(ctx, bob, e.root.ID) }, nil, bob},
	} {
		run := e.run(t, "").ID
		e.choose(t, run, bob)
		if !e.answered(run) {
			t.Fatalf("before %s: Bob's choice does not answer", c.lost)
		}
		sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Run: run, Types: []events.Type{events.TypeTimeline}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.lose(run); err != nil {
			t.Fatal(err)
		}
		if e.answered(run) {
			t.Fatalf("while %s: answered on Bob's choice", c.lost)
		}
		if c.endedBy != "" {
			select {
			case ev := <-sub.Events():
				if note, ok := ev.Payload.(events.TimelinePayload); !ok || !strings.HasPrefix(note.Message, "Always allow was turned off: ") ||
					!strings.HasSuffix(note.Message, " may no longer steer this session") {
					t.Fatalf("while %s: timeline entry = %+v", c.lost, ev)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("while %s: the end of Bob's choice left no timeline entry", c.lost)
			}
		}
		if err := sub.Close(); err != nil {
			t.Fatal(err)
		}
		if c.restore != nil {
			if err := c.restore(run); err != nil {
				t.Fatal(err)
			}
		}
		if e.answered(run) {
			t.Fatalf("after %s and the right came back: Bob's choice answers again", c.lost)
		}
		if !e.ended(t, run, c.endedBy) {
			t.Fatalf("after %s: the session's own choice is not an off naming %q", c.lost, c.endedBy)
		}
		e.choose(t, run, ada)
		if !e.answered(run) || e.ended(t, run, c.endedBy) {
			t.Fatalf("after %s: Ada's new choice does not answer", c.lost)
		}
	}
}

// A choice a session follows, its parent's or its owner's setting, ends
// on that session alone when its chooser may not steer it, and turning the
// setting on again does not bring it back.
func TestARequestEndsAnInheritedChoiceOnTheSessionItReached(t *testing.T) {
	e := newLostEnv(t)
	ctx := t.Context()
	bob, ada := e.bob.ID, e.member.ID
	parent := e.run(t, "")
	child := e.run(t, parent.ID)
	e.choose(t, parent.ID, bob)
	if err := e.db.SetRunProtected(ctx, child.ID, true); err != nil {
		t.Fatal(err)
	}
	if e.answered(child.ID) {
		t.Fatal("answered on the parent's choice in a child protected from Bob")
	}
	if !e.ended(t, child.ID, bob) || !e.answered(parent.ID) {
		t.Fatal("the parent's choice did not end on the child alone")
	}
	if err := e.db.SetRunProtected(ctx, child.ID, false); err != nil {
		t.Fatal(err)
	}
	if e.answered(child.ID) {
		t.Fatal("the parent's choice answers in the child again once it was unprotected")
	}
	e.choose(t, child.ID, ada)
	if !e.answered(child.ID) {
		t.Fatal("Ada's new choice on the child does not answer")
	}

	setting := store.AutoAllowRow{SetBy: ada, On: true, SetAt: time.Now(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}
	if err := e.db.SetMemberAutoAllow(ctx, setting); err != nil {
		t.Fatal(err)
	}
	own := e.run(t, "")
	if !e.answered(own.ID) {
		t.Fatal("Ada's setting does not answer in her session")
	}
	if _, err := e.db.SetMemberRole(ctx, ada, domain.RoleViewer, e.root.ID); err != nil {
		t.Fatal(err)
	}
	if e.answered(own.ID) {
		t.Fatal("answered on the setting of Ada, a viewer")
	}
	if _, err := e.db.SetMemberRole(ctx, ada, domain.RoleCollaborator, e.root.ID); err != nil {
		t.Fatal(err)
	}
	setting.On = false
	if err := e.db.SetMemberAutoAllow(ctx, setting); err != nil {
		t.Fatal(err)
	}
	setting.On = true
	if err := e.db.SetMemberAutoAllow(ctx, setting); err != nil {
		t.Fatal(err)
	}
	if e.answered(own.ID) || !e.ended(t, own.ID, ada) {
		t.Fatal("turning the setting on again brought back the choice Ada's lost role ended")
	}
	e.choose(t, own.ID, ada)
	if !e.answered(own.ID) {
		t.Fatal("Ada's new choice on the session does not answer")
	}
}

// failOnce is a bus whose first publish fails.
type failOnce struct {
	events.Bus
	failed bool
}

func (b *failOnce) Publish(ctx context.Context, e events.Event) (events.Event, error) {
	if !b.failed {
		b.failed = true
		return events.Event{}, errors.New("event log unavailable")
	}
	return b.Bus.Publish(ctx, e)
}

// The note of a choice that ended is not lost to a failed publish: the next
// look publishes it, and later looks add no second one.
func TestTheEndOfAChoiceIsNotedOnceAfterAFailedPublish(t *testing.T) {
	e := newLostEnv(t)
	ctx := t.Context()
	log, err := events.OpenSQLiteLog(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	bus, err := events.NewInProc(ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	run := e.run(t, "").ID
	e.choose(t, run, e.bob.ID)
	if _, err = e.db.SetMemberRole(ctx, e.bob.ID, domain.RoleViewer, e.root.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = AutoAllowNow(ctx, e.db, &failOnce{Bus: bus}, run); err == nil {
		t.Fatal("a failed note was not reported")
	}
	if !e.ended(t, run, e.bob.ID) {
		t.Fatal("the choice did not end")
	}
	for range 2 {
		if _, err = AutoAllowNow(ctx, e.db, bus, run); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := log.Read(ctx, events.Filter{Run: run}, 0, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	notes := 0
	for _, ev := range evs {
		if note, ok := ev.Payload.(events.TimelinePayload); ok && note.Message == "Always allow was turned off: Bob may no longer steer this session" {
			notes++
		}
	}
	if notes != 1 {
		t.Fatalf("notes of the end = %d, want 1: %+v", notes, evs)
	}
}

// endCrossing is a store that runs before, then after, at each end of a
// choice.
type endCrossing struct {
	store.Store
	before, after func()
}

func (c endCrossing) EndRunAutoAllow(ctx context.Context, run domain.RunID, choice store.AutoAllow, at time.Time) error {
	if c.before != nil {
		c.before()
	}
	err := c.Store.EndRunAutoAllow(ctx, run, choice, at)
	if c.after != nil {
		c.after()
	}
	return err
}

// A request that ends its chooser's choice waits for a person, even when a
// new choice is made while the end is written, before or after it: the
// next request is the one the new choice answers.
func TestARequestThatEndsAChoiceWaitsForAPerson(t *testing.T) {
	e := newLostEnv(t)
	ctx := t.Context()
	if _, err := e.db.SetMemberRole(ctx, e.bob.ID, domain.RoleViewer, e.root.ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		when string
		at   func(*endCrossing, func())
	}{
		{"before the end is written", func(c *endCrossing, f func()) { c.before = f }},
		{"after the end is written", func(c *endCrossing, f func()) { c.after = f }},
	} {
		run := e.run(t, "").ID
		e.choose(t, run, e.bob.ID)
		crossing := endCrossing{Store: e.db}
		c.at(&crossing, func() { e.choose(t, run, e.member.ID) })
		e.sched.cfg.Store = crossing
		if e.answered(run) {
			t.Fatalf("Ada chose %s: the request that ended Bob's choice was answered", c.when)
		}
		e.sched.cfg.Store = e.db
		if !e.answered(run) {
			t.Fatalf("Ada chose %s: her choice does not answer the next request", c.when)
		}
	}
}

// close completes run through the scheduler's status write.
func (e *lostEnv) close(t *testing.T, run *domain.Run) {
	t.Helper()
	e.sched.mu.Lock()
	err := e.sched.transitionLocked(t.Context(), run.ID, run.WorkspaceID, domain.RunRunning, domain.RunCompleted, "done", "")
	e.sched.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

// Closing a session removes its own on choice, and a choice it hid decides
// for it from then on: that choice is judged when the session closes, so a
// right its chooser lost while it was hidden and got back later does not
// arm it when the session is reopened. Ada's choice on her subsession hid
// Bob's on its parent while she protected it from him; her own setting was
// hidden by Bob's choice on her session while she was a viewer.
func TestClosingASessionJudgesTheChoiceItsOwnHid(t *testing.T) {
	e := newLostEnv(t)
	ctx := t.Context()
	ada, bob := e.member.ID, e.bob.ID
	reopen := func(run *domain.Run) {
		t.Helper()
		if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunRunning, "", "", nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	parent := e.run(t, "")
	child := e.run(t, parent.ID)
	e.choose(t, parent.ID, bob)
	e.choose(t, child.ID, ada)
	if err := e.db.SetRunProtected(ctx, child.ID, true); err != nil {
		t.Fatal(err)
	}
	if !e.answered(child.ID) {
		t.Fatal("Ada's own choice on her protected subsession does not answer")
	}
	e.close(t, child)
	if err := e.db.SetRunProtected(ctx, child.ID, false); err != nil {
		t.Fatal(err)
	}
	reopen(child)
	if e.answered(child.ID) || !e.ended(t, child.ID, bob) {
		t.Fatal("the reopened subsession answers on Bob's choice, hidden while it was protected from him")
	}

	if err := e.db.SetMemberAutoAllow(ctx, store.AutoAllowRow{SetBy: ada, On: true, SetAt: time.Now(),
		Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	own := e.run(t, "")
	e.choose(t, own.ID, bob)
	if _, err := e.db.SetMemberRole(ctx, ada, domain.RoleViewer, e.root.ID); err != nil {
		t.Fatal(err)
	}
	e.close(t, own)
	if _, err := e.db.SetMemberRole(ctx, ada, domain.RoleCollaborator, e.root.ID); err != nil {
		t.Fatal(err)
	}
	reopen(own)
	if e.answered(own.ID) || !e.ended(t, own.ID, ada) {
		t.Fatal("the reopened session answers on Ada's setting, hidden while she was a viewer")
	}
}

// An end written with no bus to note it, as cloudfield-server member role
// writes, on a session no look reaches since it is not running, is noted by
// the next sweep.
func TestASweepNotesAnEndNoLookNoted(t *testing.T) {
	e := newLostEnv(t)
	ctx := t.Context()
	run := e.run(t, "")
	e.choose(t, run.ID, e.bob.ID)
	if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunInterrupted, "server restarted", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SetMemberRole(ctx, e.bob.ID, domain.RoleViewer, e.root.ID); err != nil {
		t.Fatal(err)
	}
	if err := EndLostAutoAllow(ctx, e.db, nil); err != nil {
		t.Fatal(err)
	}
	if !e.ended(t, run.ID, e.bob.ID) {
		t.Fatal("the sweep with no bus did not end Bob's choice")
	}
	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeTimeline}}})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close() //nolint:errcheck // test cleanup
	if err := EndLostAutoAllow(ctx, e.db, e.bus); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-sub.Events():
		if note, ok := ev.Payload.(events.TimelinePayload); !ok || note.Message != "Always allow was turned off: Bob may no longer steer this session" {
			t.Fatalf("timeline entry = %+v", ev.Payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the sweep did not note the end")
	}
}

// unreadableRun is a store that cannot read one session.
type unreadableRun struct {
	store.Store
	run domain.RunID
}

func (u unreadableRun) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if id == u.run {
		return nil, errors.New("unreadable row")
	}
	return u.Store.GetRun(ctx, id)
}

// A session the sweep cannot judge does not keep it from the ones after it.
func TestASweepGoesOnPastASessionItCannotJudge(t *testing.T) {
	e := newLostEnv(t)
	ctx := t.Context()
	bad, good := e.run(t, "").ID, e.run(t, "").ID
	e.choose(t, bad, e.bob.ID)
	e.choose(t, good, e.bob.ID)
	if _, err := e.db.SetMemberRole(ctx, e.bob.ID, domain.RoleViewer, e.root.ID); err != nil {
		t.Fatal(err)
	}
	if err := EndLostAutoAllow(ctx, unreadableRun{Store: e.db, run: bad}, e.bus); err == nil || !strings.Contains(err.Error(), string(bad)) {
		t.Fatalf("sweep = %v, want the session it could not judge named", err)
	}
	if !e.ended(t, good, e.bob.ID) {
		t.Fatal("the sweep stopped before the session after the one it could not judge")
	}
}

func (e *testEnv) waitToolPermission(t *testing.T, id domain.RunID) acphost.Request {
	t.Helper()
	var pending []acphost.Request
	waitFor(t, "a tool permission request in Needs you", func() bool {
		pending = e.sched.ACPPending(id)
		row, err := e.db.GetRun(t.Context(), id)
		return err == nil && row.Activity == domain.ActivityNeedsYou && len(pending) == 1 && pending[0].Kind == acphost.RequestPermission
	})
	return pending[0]
}

func TestShippedSessionPromptDefaults(t *testing.T) {
	e, _ := newACPEnv(t)
	ctx := t.Context()
	launch := func(opts domain.LaunchOptions) *domain.Run {
		t.Helper()
		run := e.launchClaude(t, acpmock.PromptAskPermission, opts)
		e.opened(t, run.ID)
		return run
	}
	asks := func(run *domain.Run, mode string) {
		t.Helper()
		e.waitToolPermission(t, run.ID)
		if got := e.sched.acp.session(run.ID).State().Mode; got != mode {
			t.Fatalf("agent mode %q, want %q", got, mode)
		}
	}

	run := launch(domain.LaunchOptions{})
	waitItems(t, e.sched, run.ID, "automatic tool answer", assistantSaid("permission: allow"))
	if choice, err := e.db.RunAutoAllow(ctx, run.ID); err != nil || !choice.On || choice.Source != domain.AutoAllowSourceDefault {
		t.Fatalf("new session choice %+v, error %v", choice, err)
	}
	if err := e.sched.acp.session(run.ID).SetMode(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptAskPermission}, false, nil); err != nil {
		t.Fatal(err)
	}
	asks(run, "default")

	ask := launch(domain.LaunchOptions{PermissionPrompts: domain.PermissionPromptsAsk, PermissionPromptsClient: domain.AutoAllowClientCLI})
	asks(ask, "bypassPermissions")
	if policy, err := e.sched.launchPrompts(ctx, e.member.ID, "omp", domain.LaunchOptions{PromptParent: ask.ID}); err != nil || policy != domain.PermissionPromptsAsk {
		t.Fatalf("subsession policy %q, error %v", policy, err)
	}
	if err := e.db.SetMemberAutoAllow(ctx, store.AutoAllowRow{SetBy: e.member.ID, SetAt: time.Now(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	asks(launch(domain.LaunchOptions{}), "bypassPermissions")
	override := launch(domain.LaunchOptions{PermissionPrompts: domain.PermissionPromptsAllow, PermissionPromptsClient: domain.AutoAllowClientCLI})
	waitItems(t, e.sched, override.ID, "explicit launch allow", assistantSaid("permission: allow"))
}

func TestBackgroundAskWaitsForOneToolAnswer(t *testing.T) {
	e, _ := newBackgroundEnv(t, enhancedAgent, true)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, acpmock.PromptAskPermission, enhancedAgent, domain.LaunchHeadless,
		domain.LaunchOptions{PermissionPrompts: domain.PermissionPromptsAsk, PermissionPromptsClient: domain.AutoAllowClientCLI})
	if err != nil {
		t.Fatal(err)
	}
	request := e.waitToolPermission(t, run.ID)
	if err := e.sched.ACPAnswer(run.ID, request.ID, "reject", nil); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
}

func TestAskLaunchDoesNotClaimSpareWithAnotherPolicy(t *testing.T) {
	e, _ := newSpareEnv(t)
	e.launchClaude(t, "say pong", domain.LaunchOptions{})
	spare := e.waitSpare(t)
	run := e.launchClaude(t, "say pong", domain.LaunchOptions{PermissionPrompts: domain.PermissionPromptsAsk, PermissionPromptsClient: domain.AutoAllowClientCLI})
	if run.ID == spare || run.PromptPolicy != domain.PermissionPromptsAsk {
		t.Fatalf("ask launch %s, policy %q, allow spare %s", run.ID, run.PromptPolicy, spare)
	}
}

func TestAskLaunchKeepsNativePermissions(t *testing.T) {
	e := newTestEnv(t, nil)
	opts := domain.LaunchOptions{PermissionPrompts: domain.PermissionPromptsAsk, PermissionPromptsClient: domain.AutoAllowClientCLI}
	launch := func(agent string, mode domain.LaunchMode) *fakeContainer {
		t.Helper()
		run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "write a file", agent, mode, opts)
		if err != nil {
			t.Fatal(err)
		}
		if run.ACP || run.PromptPolicy != domain.PermissionPromptsAsk {
			t.Fatalf("%s %s: ACP %t, policy %q", agent, mode, run.ACP, run.PromptPolicy)
		}
		return e.rt.byName(string(run.ID))
	}
	for _, mode := range []domain.LaunchMode{domain.LaunchTUI, domain.LaunchHeadless} {
		spec := launch("copilot", mode).spec
		if !slices.Contains(spec.Command, "--allow-all") || spec.Env["COPILOT_ALLOW_ALL"] != "true" {
			t.Errorf("%s Copilot lost --allow-all or COPILOT_ALLOW_ALL=true", mode)
		}
		if got := launch("opencode", mode).spec.Env["OPENCODE_CONFIG_CONTENT"]; got != `{"permission":"allow"}` {
			t.Errorf("%s OPENCODE_CONFIG_CONTENT = %q", mode, got)
		}
	}
}

func TestStandardAskCarriesIntoEnhanced(t *testing.T) {
	e := newSwitchEnv(t)
	ctx := t.Context()
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchTUI,
		domain.LaunchOptions{PermissionPrompts: domain.PermissionPromptsAsk, PermissionPromptsClient: domain.AutoAllowClientCLI})
	if err != nil {
		t.Fatal(err)
	}
	e.sup.run = run.ID
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "tui-session"}); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.SwitchMode(ctx, run.ID, e.member.ID, domain.LaunchACP, admitNow); err != nil {
		t.Fatal(err)
	}
	if argv := e.rt.all()[0].argv; !slices.Contains(argv, "--auto-approve") {
		t.Fatalf("ACP command %q lacks --auto-approve", argv)
	}
	if _, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptAskPermission}, false, nil); err != nil {
		t.Fatal(err)
	}
	e.waitToolPermission(t, run.ID)
}
