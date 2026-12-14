package sshd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type questionAuditWorld struct {
	e          *testEnv
	wsA, wsB   *domain.Workspace
	ada, petra *domain.Member
	uma        *domain.Member
}

// newQuestionAuditWorld has admin Ada owning workspace a, admin Bo owning
// b, Petra granted both and Uma granted a only.
func newQuestionAuditWorld(t *testing.T) *questionAuditWorld {
	t.Helper()
	e := newScopedTestEnv(t, nil)
	ctx := t.Context()
	w := &questionAuditWorld{e: e}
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

func (w *questionAuditWorld) run(t *testing.T, ws *domain.Workspace, owner domain.MemberID, extras ...*domain.Workspace) *domain.Run {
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

func (w *questionAuditWorld) auditRows(t *testing.T, reader domain.MemberID, method string, mine bool) []protocol.AuditEntry {
	t.Helper()
	raw, _ := json.Marshal(protocol.AuditListParams{Mine: mine, Method: method})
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

func callRaw(t *testing.T, caller *Local, method, params string) *protocol.Error {
	t.Helper()
	_, perr := caller.Call(t.Context(), method, json.RawMessage(params))
	return perr
}

// A not-found answer's or dismissal's audit row holds the question id it
// named and no workspace, whether the question exists or not, and whatever
// other ids its params carry.
func TestQuestionAuditNotFoundRowsAreAlike(t *testing.T) {
	w := newQuestionAuditWorld(t)
	svc := questionService(t, w.e)
	mounting := w.run(t, w.wsA, w.petra.ID, w.wsB)
	inB := w.run(t, w.wsB, w.petra.ID)
	reachable := w.run(t, w.wsA, w.uma.ID)
	real := []string{askOwner(t, svc, mounting.ID, "k-mounting", protocol.CoordQuestionChoice{}), askOwner(t, svc, inB.ID, "k-b", protocol.CoordQuestionChoice{})}
	uma := w.e.srv.Local(w.uma.ID)
	for _, method := range []string{protocol.MethodQuestionAnswer, protocol.MethodQuestionDismiss} {
		for _, id := range append(real, "q-missing") {
			for _, params := range []string{
				`{"question_id":"` + id + `","option_id":"wait"}`,
				`{"question_id":"` + id + `","option_id":"wait","run_id":"` + string(reachable.ID) + `","id":"` + string(reachable.ID) + `"}`,
			} {
				if method == protocol.MethodQuestionDismiss {
					params = strings.Replace(params, `,"option_id":"wait"`, "", 1)
				}
				if perr := callRaw(t, uma, method, params); perr == nil || perr.Code != protocol.CodeNotFound {
					t.Fatalf("%s %s = %v, want not found", method, params, perr)
				}
			}
		}
		rows := w.auditRows(t, w.uma.ID, method, true)
		if len(rows) != 6 {
			t.Fatalf("%s audit rows %+v, want 6", method, rows)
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
}

// Another member's answer is listed only to a reader who reaches every
// workspace of the asking session, with the question id as its target.
func TestQuestionAuditRowNeedsTheSessionsReach(t *testing.T) {
	w := newQuestionAuditWorld(t)
	svc := questionService(t, w.e)
	mounting := w.run(t, w.wsA, w.petra.ID, w.wsB)
	id := askOwner(t, svc, mounting.ID, "k1", protocol.CoordQuestionChoice{})
	if perr := callRaw(t, w.e.srv.Local(w.petra.ID), protocol.MethodQuestionAnswer, `{"question_id":"`+id+`","option_id":"merge"}`); perr != nil {
		t.Fatalf("answer: %v", perr)
	}
	if rows := w.auditRows(t, w.ada.ID, protocol.MethodQuestionAnswer, false); len(rows) != 0 {
		t.Fatalf("audit rows for an admin who does not reach b: %+v, want none", rows)
	}
	if err := w.e.db.GrantWorkspace(t.Context(), w.wsB.ID, w.ada.ID, w.e.member.ID); err != nil {
		t.Fatal(err)
	}
	rows := w.auditRows(t, w.ada.ID, protocol.MethodQuestionAnswer, false)
	if len(rows) != 1 || rows[0].Target != id || rows[0].MemberID != string(w.petra.ID) || rows[0].Outcome != "ok" || rows[0].WorkspaceID != string(w.wsA.ID) {
		t.Fatalf("audit rows for an admin who reaches a and b: %+v, want Petra's answer of %s", rows, id)
	}
}
