package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
// other ids its params carry: the rows differ in nothing else.
func TestQuestionAuditNotFoundRowsAreAlike(t *testing.T) {
	w := newQuestionAuditWorld(t)
	svc := questionService(t, w.e)
	mounting := w.run(t, w.wsA, w.petra.ID, w.wsB)
	inB := w.run(t, w.wsB, w.petra.ID)
	reachable := w.run(t, w.wsA, w.uma.ID)
	real := []string{askOwner(t, svc, mounting.ID, "k-mounting", protocol.CoordQuestionChoice{}), askOwner(t, svc, inB.ID, "k-b", protocol.CoordQuestionChoice{})}
	uma := w.e.srv.Local(w.uma.ID)
	for _, method := range []string{protocol.MethodQuestionAnswer, protocol.MethodQuestionDismiss} {
		var named []string
		for _, id := range append(real, "q-missing") {
			for _, params := range []string{
				`{"question_id":"` + id + `","option_id":"wait"}`,
				`{"question_id":"` + id + `","option_id":"wait","run_id":"` + string(reachable.ID) + `","id":"` + string(reachable.ID) + `"}`,
			} {
				if method == protocol.MethodQuestionDismiss {
					params = strings.Replace(params, `,"option_id":"wait"`, "", 1)
				}
				perr := callRaw(t, uma, method, params)
				if perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != method+": unknown question "+id || perr.Data != nil {
					t.Fatalf("%s %s = %v, want the not-found of an unknown question", method, params, perr)
				}
				named = append(named, id)
			}
		}
		entries, err := w.e.db.ListAudit(t.Context(), store.AuditQuery{Member: w.uma.ID, Method: method, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != len(named) {
			t.Fatalf("%s audit entries %+v, want %d", method, entries, len(named))
		}
		first := *entries[0]
		for i, e := range entries {
			if want := named[len(named)-1-i]; e.Target != want {
				t.Fatalf("%s entry %d target %q, want %q", method, i, e.Target, want)
			}
			got := *e
			got.Seq, got.At, got.Target = first.Seq, first.At, first.Target
			if got != first {
				t.Fatalf("%s entries differ beyond time and question id:\n%+v\n%+v", method, *e, *entries[0])
			}
		}
		if first.WorkspaceID != "" || first.Code != protocol.CodeNotFound || first.Member != w.uma.ID {
			t.Fatalf("%s entry %+v; want no workspace and the not-found code", method, first)
		}
	}
}

// Another member's answer or dismissal is listed only to a reader who
// reaches every workspace of the asking session, with the question id as
// its target.
func TestQuestionAuditRowNeedsTheSessionsReach(t *testing.T) {
	w := newQuestionAuditWorld(t)
	svc := questionService(t, w.e)
	mounting := w.run(t, w.wsA, w.petra.ID, w.wsB)
	answered := askOwner(t, svc, mounting.ID, "k1", protocol.CoordQuestionChoice{})
	if perr := callRaw(t, w.e.srv.Local(w.petra.ID), protocol.MethodQuestionAnswer, `{"question_id":"`+answered+`","option_id":"merge"}`); perr != nil {
		t.Fatalf("answer: %v", perr)
	}
	ended := w.run(t, w.wsA, w.petra.ID, w.wsB)
	dismissed := askOwner(t, svc, ended.ID, "k2", protocol.CoordQuestionChoice{})
	ended.Status = domain.RunCompleted
	if err := w.e.db.UpdateRun(t.Context(), ended); err != nil {
		t.Fatal(err)
	}
	if perr := callRaw(t, w.e.srv.Local(w.petra.ID), protocol.MethodQuestionDismiss, `{"question_id":"`+dismissed+`"}`); perr != nil {
		t.Fatalf("dismiss: %v", perr)
	}
	for _, method := range []string{protocol.MethodQuestionAnswer, protocol.MethodQuestionDismiss} {
		if rows := w.auditRows(t, w.ada.ID, method, false); len(rows) != 0 {
			t.Fatalf("%s audit rows for an admin who does not reach b: %+v, want none", method, rows)
		}
	}
	if err := w.e.db.GrantWorkspace(t.Context(), w.wsB.ID, w.ada.ID, w.e.member.ID); err != nil {
		t.Fatal(err)
	}
	for method, id := range map[string]string{protocol.MethodQuestionAnswer: answered, protocol.MethodQuestionDismiss: dismissed} {
		rows := w.auditRows(t, w.ada.ID, method, false)
		if len(rows) != 1 || rows[0].Target != id || rows[0].MemberID != string(w.petra.ID) || rows[0].Outcome != "ok" || rows[0].WorkspaceID != string(w.wsA.ID) {
			t.Fatalf("%s audit rows for an admin who reaches a and b: %+v, want Petra's call on %s", method, rows, id)
		}
	}
}

// An unknown question's entry recorded with a workspace, as before entries
// named none, is listed without it.
func TestQuestionAuditNotFoundRowListsNoWorkspace(t *testing.T) {
	w := newQuestionAuditWorld(t)
	for _, method := range []string{protocol.MethodQuestionAnswer, protocol.MethodQuestionDismiss} {
		if err := w.e.db.AddAudit(t.Context(), &store.AuditEntry{At: time.Now(), Member: w.uma.ID, Via: ViaDashboard, Method: method,
			WorkspaceID: string(w.wsA.ID), Target: "q-old", Code: protocol.CodeNotFound}); err != nil {
			t.Fatal(err)
		}
		rows := w.auditRows(t, w.uma.ID, method, true)
		if len(rows) != 1 || rows[0].WorkspaceID != "" || rows[0].Target != "q-old" {
			t.Fatalf("%s rows %+v, want the old entry with no workspace", method, rows)
		}
	}
}

// A refusal of the call itself, once the steer check passed, reaches the
// caller unchanged, not-found or not.
func TestQuestionMethodKeepsTheHandlersRefusal(t *testing.T) {
	e := newScopedTestEnv(t, nil)
	svc := questionService(t, e)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	refusal := &protocol.Error{Code: protocol.CodeNotFound, Message: "question.answer: the prompt was not sent; question " + id + " is open again"}
	h := questionMethod(protocol.MethodQuestionAnswer, func(*Server, context.Context, domain.MemberID, json.RawMessage) (any, *protocol.Error) {
		return nil, refusal
	})
	if _, perr := h(e.srv, t.Context(), e.member.ID, json.RawMessage(`{"question_id":"`+id+`","option_id":"wait"}`)); perr != refusal {
		t.Fatalf("refusal = %v, want the handler's %v", perr, refusal)
	}
}
