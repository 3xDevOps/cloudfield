package grant

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func workspacePause() *store.ScopedPause {
	return &store.ScopedPause{Scope: store.WorkspaceScope("ws-1"), Workspace: "ws-1", PausedAt: now, PausedBy: "m-admin", Via: "dashboard"}
}

func serverPause() *store.ScopedPause {
	return &store.ScopedPause{Scope: store.ServerScope, PausedAt: now, PausedBy: "m-super", Via: "cli"}
}

// TestScopedPauseStopsEveryPass: under the member's, the workspace's or the
// server's Pause, a grant holding every capability under a ceiling of every
// capability passes none of them and observes nothing.
func TestScopedPauseStopsEveryPass(t *testing.T) {
	t.Parallel()
	full := func() *store.Authority {
		return &store.Authority{Grant: &store.Grant{ID: "grant-1", Version: 1, Capabilities: store.GrantCapabilities},
			Ceiling: &store.Ceiling{Capabilities: store.GrantCapabilities}}
	}
	if got := Holds(full(), "ws-1", store.CapAnswerQuestions, now); got.Kind != Pass {
		t.Fatalf("Holds with no Pause = %+v; want a pass", got)
	}
	for name, pause := range map[string]func(*store.Authority){
		"member":    func(a *store.Authority) { a.Pause = &store.Pause{PausedAt: now, Via: "dashboard"} },
		"workspace": func(a *store.Authority) { a.WorkspacePause = workspacePause() },
		"server":    func(a *store.Authority) { a.ServerPause = serverPause() },
	} {
		a := full()
		pause(a)
		for _, c := range store.GrantCapabilities {
			if got := Holds(a, "ws-1", c, now); got.Kind == Pass {
				t.Errorf("%s Pause: Holds(%s) = %+v; want no pass", name, c, got)
			}
		}
		if Observes(a, now) {
			t.Errorf("%s Pause: Observes = true", name)
		}
		if got := Holds(a, "ws-1", store.CapAnswerQuestions, now); got.Kind != CardOnly {
			t.Errorf("%s Pause: Holds(answer.questions) = %+v; want CardOnly", name, got)
		}
	}
	a := full()
	a.WorkspacePause, a.ServerPause = workspacePause(), serverPause()
	if got := Holds(a, "ws-1", store.CapAnswerQuestions, now); got.Reason[:len("server_paused")] != "server_paused" {
		t.Errorf("Holds under both Pauses = %+v; want the server's named first", got)
	}
}

// TestWorkspacePauseStopsAGrantedAnswer: an answer the grant alone passes
// is left to a card while its workspace is paused, and so is a call a rule
// could pass; with no running turn it is refused, and so is a relay.
func TestWorkspacePauseStopsAGrantedAnswer(t *testing.T) {
	t.Parallel()
	scopedPauseStops(t, func(a *store.Authority) { a.WorkspacePause = workspacePause() }, "workspace_paused")
}

// TestServerPauseStopsAGrantedAnswer is the same for the server's Pause.
func TestServerPauseStopsAGrantedAnswer(t *testing.T) {
	t.Parallel()
	scopedPauseStops(t, func(a *store.Authority) { a.ServerPause = serverPause() }, "server_paused")
}

func scopedPauseStops(t *testing.T, pause func(*store.Authority), code string) {
	t.Helper()
	person := Origin{Name: "dashboard", Running: true}
	f := covered()
	if got, err := decider(f).Decide(t.Context(), Call{Origin: person, Member: "m1", Method: protocol.MethodQuestionAnswer, Params: []byte(answer)}); err != nil ||
		got.Kind != Pass {
		t.Fatalf("Decide with no Pause = %+v, %v; want a pass", got, err)
	}
	pause(f.authority)
	got, err := decider(f).Decide(t.Context(), Call{Origin: person, Member: "m1", Method: protocol.MethodQuestionAnswer, Params: []byte(answer)})
	if err != nil || got.Kind != CardOnly || len(got.Reason) < len(code) || got.Reason[:len(code)] != code {
		t.Fatalf("Decide under the Pause = %+v, %v; want CardOnly %s", got, err, code)
	}

	f.engaged = true
	kill := []byte(`{"run_id":"run-1"}`)
	if got, err = decider(f).Decide(t.Context(), Call{Origin: person, Member: "m1", Method: protocol.MethodRunKill, Params: kill, Confirmed: true}); err != nil ||
		got.Kind != CardOnly {
		t.Fatalf("a rule's call under the Pause = %+v, %v; want CardOnly", got, err)
	}
	if got, err = decider(f).Decide(t.Context(), Call{Origin: Origin{Name: "wake"}, Member: "m1", Method: protocol.MethodQuestionAnswer,
		Params: []byte(answer)}); err != nil || got.Kind != Refuse {
		t.Fatalf("a call with no running turn under the Pause = %+v, %v; want Refuse", got, err)
	}
	if got, err = decider(f).Relay(t.Context(), "m1", &domain.Run{ID: "run-1", MemberID: "m1", WorkspaceID: "ws-1"}); err != nil || got.Kind != Refuse {
		t.Fatalf("a relay under the Pause = %+v, %v; want Refuse", got, err)
	}
}

// TestScopedPauseStopsEveryDoorInItsScope: on a real store, a workspace's
// Pause stops answers, rule calls, calls with no running turn and relays
// in that workspace, for a member with a grant there and one without,
// and leaves another workspace as it was; the server's Pause stops both.
func TestScopedPauseStopsEveryDoorInItsScope(t *testing.T) {
	t.Parallel()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	type place struct {
		ws  *domain.Workspace
		run map[domain.MemberID]*domain.Run
		q   map[domain.MemberID]*store.Question
	}
	var places []*place
	for _, name := range []string{"paused", "other"} {
		ws := &domain.Workspace{Name: name}
		if err = db.CreateWorkspace(ctx, ws); err != nil {
			t.Fatal(err)
		}
		places = append(places, &place{ws: ws, run: map[domain.MemberID]*domain.Run{}, q: map[domain.MemberID]*store.Question{}})
	}
	var members []domain.MemberID
	for _, name := range []string{"ada", "bob"} {
		m := &domain.Member{DisplayName: name, TailnetLogin: name + "@example.com", Color: "#e6194b", Role: domain.RoleCollaborator}
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		members = append(members, m.ID)
	}
	granted, plain := members[0], members[1]
	for _, p := range places {
		if _, err = db.SetGrant(ctx, store.GrantChange{Member: granted, Workspace: p.ws.ID,
			Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, Writer: store.GrantWriter{By: granted, Via: "dashboard"}}); err != nil {
			t.Fatal(err)
		}
		for _, m := range members {
			run := &domain.Run{WorkspaceID: p.ws.ID, MemberID: m, Task: "fix the auth bug", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
			if err = db.CreateRun(ctx, run); err != nil {
				t.Fatal(err)
			}
			q := &store.Question{RunID: run.ID, WorkspaceID: p.ws.ID, OwnerMemberID: m, IdempotencyKey: "q-" + string(run.ID), Source: store.QuestionFromAsk,
				Text: "Ship it?", Options: []store.QuestionOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}}}
			if _, err = db.CreateQuestion(ctx, q, 0); err != nil {
				t.Fatal(err)
			}
			p.run[m], p.q[m] = run, q
		}
	}
	d := &Decider{Store: db, QuestionScopes: questionScopes, Now: time.Now}
	type kinds struct{ answer, rule, unattended, relay Kind }
	check := func(step string, p *place, m domain.MemberID, want kinds) {
		t.Helper()
		running := Origin{Name: "person", Running: true}
		answer := []byte(`{"question_id":"` + p.q[m].ID + `","option_id":"yes"}`)
		kill := []byte(`{"run_id":"` + string(p.run[m].ID) + `"}`)
		for _, tc := range []struct {
			door string
			call Call
			want Kind
		}{
			{"answer", Call{Origin: running, Member: m, Method: protocol.MethodQuestionAnswer, Params: answer}, want.answer},
			{"rule", Call{Origin: running, Member: m, Method: protocol.MethodRunKill, Params: kill, Confirmed: true}, want.rule},
			{"unattended", Call{Origin: Origin{Name: "wake"}, Member: m, Method: protocol.MethodRunKill, Params: kill, Confirmed: true}, want.unattended},
		} {
			got, derr := d.Decide(ctx, tc.call)
			if derr != nil || got.Kind != tc.want {
				t.Errorf("%s, %s in %s, %s: %v (%s), %v; want %v", step, m, p.ws.Name, tc.door, got.Kind, got.Reason, derr, tc.want)
			}
		}
		got, derr := d.Relay(ctx, m, p.run[m])
		if derr != nil || got.Kind != want.relay {
			t.Errorf("%s, %s in %s, relay: %v (%s), %v; want %v", step, m, p.ws.Name, got.Kind, got.Reason, derr, want.relay)
		}
	}
	free := map[domain.MemberID]kinds{granted: {Pass, Rules, Park, Rules}, plain: {Rules, Rules, Rules, Rules}}
	stopped := kinds{CardOnly, CardOnly, Refuse, Refuse}
	for _, m := range members {
		check("no Pause", places[0], m, free[m])
		check("no Pause", places[1], m, free[m])
	}
	admin := store.GrantWriter{By: granted, Via: "cli"}
	if _, err = db.PauseScope(ctx, store.WorkspaceScope(places[0].ws.ID), admin); err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		check("workspace Pause", places[0], m, stopped)
		check("workspace Pause", places[1], m, free[m])
	}
	if _, err = db.ResumeScope(ctx, store.WorkspaceScope(places[0].ws.ID), admin); err != nil {
		t.Fatal(err)
	}
	if _, err = db.PauseScope(ctx, store.ServerScope, admin); err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		check("server Pause", places[0], m, stopped)
		check("server Pause", places[1], m, stopped)
		noWorkspace(t, d, m, CardOnly, Refuse)
	}
	if _, err = db.ResumeScope(ctx, store.ServerScope, admin); err != nil {
		t.Fatal(err)
	}
	noWorkspace(t, d, plain, Rules, Rules)
}

// noWorkspace checks env.save, which names no workspace, passed by a rule
// in a running turn, and a launch naming none with no running turn.
func noWorkspace(t *testing.T, d *Decider, m domain.MemberID, rule, unattended Kind) {
	t.Helper()
	got, err := d.Decide(t.Context(), Call{Origin: Origin{Name: "person", Running: true}, Member: m, Method: protocol.MethodEnvSave,
		Params: []byte(`{}`), Confirmed: true})
	if err != nil || got.Kind != rule {
		t.Errorf("env.save by a rule for %s = %v (%s), %v; want %v", m, got.Kind, got.Reason, err, rule)
	}
	got, err = d.Decide(t.Context(), Call{Origin: Origin{Name: "wake"}, Member: m, Method: protocol.MethodRunLaunch, Params: []byte(`{}`), Confirmed: true})
	if err != nil || got.Kind != unattended {
		t.Errorf("a launch naming no workspace with no running turn for %s = %v (%s), %v; want %v", m, got.Kind, got.Reason, err, unattended)
	}
}

// TestUnreadServerPauseStopsARuleCall: when the server's Pause cannot be
// read, a rule's call is left to a card and a call with no running turn is
// refused.
func TestUnreadServerPauseStopsARuleCall(t *testing.T) {
	t.Parallel()
	for _, engaged := range []bool{false, true} {
		f := covered()
		f.engaged, f.scopeErr = engaged, errors.New("database is locked")
		got, err := decider(f).Decide(t.Context(), Call{Origin: Origin{Name: "person", Running: true}, Member: "m1",
			Method: protocol.MethodEnvSave, Params: []byte(`{}`), Confirmed: true})
		if err == nil || got.Kind != CardOnly {
			t.Errorf("engaged %v: env.save by a rule = %+v, %v; want CardOnly with the error", engaged, got, err)
		}
		got, err = decider(f).Decide(t.Context(), Call{Origin: Origin{Name: "wake"}, Member: "m1", Method: protocol.MethodRunLaunch,
			Params: []byte(`{}`), Confirmed: true})
		if err == nil || got.Kind != Refuse {
			t.Errorf("engaged %v: a call with no running turn = %+v, %v; want Refuse with the error", engaged, got, err)
		}
	}
}
