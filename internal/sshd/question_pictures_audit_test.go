package sshd

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type picturesAuditWorld struct {
	e          *testEnv
	wsA, wsB   *domain.Workspace
	ada, petra *domain.Member
	uma        *domain.Member
}

// newPicturesAuditWorld has admin Ada owning workspace a, admin Bo owning
// b, Petra granted both and Uma granted a only.
func newPicturesAuditWorld(t *testing.T) *picturesAuditWorld {
	t.Helper()
	e := newScopedTestEnv(t, nil)
	ctx := t.Context()
	w := &picturesAuditWorld{e: e}
	_, w.ada = addMember(t, e, "Ada", domain.RoleAdmin, false)
	_, bo := addMember(t, e, "Bo", domain.RoleAdmin, false)
	_, w.petra = addMember(t, e, "Petra", domain.RoleCollaborator, false)
	_, w.uma = addMember(t, e, "Uma", domain.RoleCollaborator, false)
	workspace := func(name string, owner domain.MemberID) *domain.Workspace {
		ws := &domain.Workspace{Name: name, BaseBranch: "main", OwnerID: owner}
		if err := e.db.CreateWorkspace(ctx, ws); err != nil {
			t.Fatal(err)
		}
		if err := e.db.SetWorkspaceQuestions(ctx, ws.ID, true, ""); err != nil {
			t.Fatal(err)
		}
		return ws
	}
	w.wsA, w.wsB = workspace("a", w.ada.ID), workspace("b", bo.ID)
	for _, g := range []struct {
		ws    *domain.Workspace
		to    domain.MemberID
		owner domain.MemberID
	}{{w.wsA, w.petra.ID, w.ada.ID}, {w.wsB, w.petra.ID, bo.ID}, {w.wsA, w.uma.ID, w.ada.ID}} {
		if err := e.db.GrantWorkspace(ctx, g.ws.ID, g.to, g.owner); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func (w *picturesAuditWorld) run(t *testing.T, ws *domain.Workspace, owner domain.MemberID, extras ...*domain.Workspace) *domain.Run {
	t.Helper()
	r := &domain.Run{WorkspaceID: ws.ID, MemberID: owner, Task: "task", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	for _, x := range extras {
		r.Extras = append(r.Extras, domain.RunRepo{WorkspaceID: x.ID, Name: x.Name, Path: "/repos/" + x.Name, BaseBranch: "main"})
	}
	if err := w.e.db.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	return r
}

func (w *picturesAuditWorld) auditRows(t *testing.T, reader domain.MemberID, mine bool) []protocol.AuditEntry {
	t.Helper()
	raw, _ := json.Marshal(protocol.AuditListParams{Mine: mine, Method: protocol.MethodQuestionPicturesRequest})
	out, perr := w.e.srv.Local(reader).Call(t.Context(), protocol.MethodAuditList, raw)
	if perr != nil {
		t.Fatalf("audit.list: %v", perr)
	}
	var res protocol.AuditListResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	return res.Entries
}

func requestPicturesRaw(t *testing.T, caller *Local, params string) *protocol.Error {
	t.Helper()
	_, perr := caller.Call(t.Context(), protocol.MethodQuestionPicturesRequest, json.RawMessage(params))
	return perr
}

// A not-found request's audit row holds the question id it named and no
// workspace, whether the question exists or not, and whatever other ids
// its params carry.
func TestPicturesRequestNotFoundAuditRowsAreAlike(t *testing.T) {
	w := newPicturesAuditWorld(t)
	svc := questionService(t, w.e)
	mounting := w.run(t, w.wsA, w.petra.ID, w.wsB)
	inB := w.run(t, w.wsB, w.petra.ID)
	reachable := w.run(t, w.wsA, w.uma.ID)
	real := []string{askOwner(t, svc, mounting.ID, "k-mounting", protocol.CoordQuestionChoice{}), askOwner(t, svc, inB.ID, "k-b", protocol.CoordQuestionChoice{})}
	uma := w.e.srv.Local(w.uma.ID)
	for _, id := range append(real, "q-missing") {
		for _, params := range []string{
			`{"question_id":"` + id + `","version":1,"idempotency_key":"u1"}`,
			`{"question_id":"` + id + `","version":1,"idempotency_key":"u2","run_id":"` + string(reachable.ID) + `","id":"` + string(reachable.ID) + `"}`,
		} {
			if perr := requestPicturesRaw(t, uma, params); perr == nil || perr.Code != protocol.CodeNotFound {
				t.Fatalf("%s = %v, want not found", params, perr)
			}
		}
	}
	rows := w.auditRows(t, w.uma.ID, true)
	if len(rows) != 6 {
		t.Fatalf("audit rows %+v, want 6", rows)
	}
	for _, r := range rows {
		if r.WorkspaceID != "" || r.Code != protocol.CodeNotFound || r.Outcome != "error" || r.MemberID != string(w.uma.ID) {
			t.Fatalf("audit row %+v; want no workspace and the not-found code", r)
		}
		if r.Target != real[0] && r.Target != real[1] && r.Target != "q-missing" {
			t.Fatalf("audit row target %q, want the question id named", r.Target)
		}
	}
}

// Another member's request is listed only to a reader who reaches every
// workspace of the asking session, with the question id as its target.
func TestPicturesRequestAuditRowNeedsTheSessionsReach(t *testing.T) {
	w := newPicturesAuditWorld(t)
	svc := questionService(t, w.e)
	mounting := w.run(t, w.wsA, w.petra.ID, w.wsB)
	id := askPictures(t, w.e, svc, mounting, "k1", false)
	if state, perr := requestPictures(t, w.e.srv.Local(w.petra.ID), id, 2, "p1"); perr != nil || state != protocol.PicturesRequested {
		t.Fatalf("request = %q, %v", state, perr)
	}
	if rows := w.auditRows(t, w.ada.ID, false); len(rows) != 0 {
		t.Fatalf("audit rows for an admin who does not reach b: %+v, want none", rows)
	}
	if err := w.e.db.GrantWorkspace(t.Context(), w.wsB.ID, w.ada.ID, w.e.member.ID); err != nil {
		t.Fatal(err)
	}
	rows := w.auditRows(t, w.ada.ID, false)
	if len(rows) != 1 || rows[0].Target != id || rows[0].MemberID != string(w.petra.ID) || rows[0].Outcome != "ok" || rows[0].WorkspaceID != string(w.wsA.ID) {
		t.Fatalf("audit rows for an admin who reaches a and b: %+v, want Petra's request of %s", rows, id)
	}
}
