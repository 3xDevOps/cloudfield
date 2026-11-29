package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/store"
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
		if !isNote || ev.RunID != run.ID || !strings.Contains(note.Message, "allowed automatically") ||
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
