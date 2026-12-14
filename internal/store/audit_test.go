package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Each member keeps their newest auditKeep call entries and, apart from
// them, their newest auditKeep security entries, so neither one member's
// calls nor a flood of calls that changed nothing, refused or not, evicts
// another member's entries or a security change.
func TestAuditKeepsEachMembersNewestEntries(t *testing.T) {
	keep := auditKeep
	auditKeep = 50
	t.Cleanup(func() { auditKeep = keep })
	db := openTestDB(t)
	ctx := context.Background()
	add := func(member, method string, code int, security bool) {
		t.Helper()
		if err := db.AddAudit(ctx, &AuditEntry{At: time.Now(), Member: domain.MemberID(member), Via: "connector", ConnectorID: "con-loud",
			Method: method, Code: code, Security: security}); err != nil {
			t.Fatal(err)
		}
	}
	add("mem-quiet", "run.launch", 0, false)
	add("mem-loud", "connector.create", 0, true)
	for i := range auditKeep + 5 {
		switch i % 3 {
		case 0:
			add("mem-loud", "run.launch", 0, false)
		case 1:
			add("mem-loud", "member.role", -32001, false)
		default:
			add("mem-loud", "account.revoke", 0, false)
		}
	}
	count := func(query string) int {
		t.Helper()
		var n int
		if err := db.db.QueryRowContext(ctx, query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := count(`SELECT COUNT(*) FROM audit WHERE member_id = 'mem-loud'`); got != auditKeep+1 {
		t.Fatalf("loud member keeps %d entries, want %d calls and its one security entry", got, auditKeep+1)
	}
	if got := count(`SELECT COUNT(*) FROM audit WHERE method = 'connector.create'`); got != 1 {
		t.Fatalf("connector.create entries = %d, want it kept through the flood", got)
	}
	if got, err := db.ListAudit(ctx, AuditQuery{Member: "mem-quiet", Limit: 10}); err != nil || len(got) != 1 {
		t.Fatalf("quiet member's entries = %v %v, want their one entry kept", got, err)
	}
}

// Another member's entry of a question method is listed to a reader with
// a reach only when the question's session still exists and every one of
// its workspaces is in that reach; the reader's own entries and entries
// of other methods are listed whatever the reach, and a nil reach lists
// them all.
func TestListAuditQuestionEntriesNeedTheSessionsReach(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	a := mustCreateWorkspace(t, db)
	b := &domain.Workspace{Name: "b"}
	if err := db.CreateWorkspace(ctx, b); err != nil {
		t.Fatal(err)
	}
	asker := mustCreateMember(t, db)
	reader := mustCreateTeammate(t, db)
	inA := mustCreateRun(t, db, a.ID, asker.ID, domain.RunRunning)
	mounting := mustCreateRun(t, db, a.ID, asker.ID, domain.RunRunning)
	if err := db.SetRunRepos(ctx, mounting.ID, []domain.RunRepo{{WorkspaceID: b.ID, Name: "b", Path: "/repos/b", BaseBranch: "main"}}); err != nil {
		t.Fatal(err)
	}
	deleted := mustCreateRun(t, db, a.ID, asker.ID, domain.RunRunning)
	qA, qMounting, qDeleted := mustAsk(t, db, inA.ID, "a?"), mustAsk(t, db, mounting.ID, "mounting?"), mustAsk(t, db, deleted.ID, "deleted?")
	if err := db.DeleteRun(ctx, deleted.ID); err != nil {
		t.Fatal(err)
	}
	add := func(member domain.MemberID, method, target string) {
		t.Helper()
		if err := db.AddAudit(ctx, &AuditEntry{At: time.Now(), Member: member, Via: "dashboard", Method: method, WorkspaceID: string(a.ID), Target: target}); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []*Question{qA, qMounting, qDeleted} {
		add(asker.ID, "question.answer", q.ID)
	}
	add(reader.ID, "question.answer", qMounting.ID)
	add(asker.ID, "run.launch", "")
	list := func(reach []domain.WorkspaceID, limit int) []string {
		t.Helper()
		entries, err := db.ListAudit(ctx, AuditQuery{Member: reader.ID, Workspaces: []domain.WorkspaceID{a.ID}, Limit: limit,
			QuestionMethods: []string{"question.answer", "question.dismiss"}, Reach: reach})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range entries {
			out = append(out, string(e.Member)+" "+e.Method+" "+e.Target)
		}
		return out
	}
	own, launch := string(reader.ID)+" question.answer "+qMounting.ID, string(asker.ID)+" run.launch "
	answered := func(q *Question) string { return string(asker.ID) + " question.answer " + q.ID }
	for _, tc := range []struct {
		name  string
		reach []domain.WorkspaceID
		limit int
		want  []string
	}{
		{"reach a", []domain.WorkspaceID{a.ID}, 50, []string{launch, own, answered(qA)}},
		{"reach a, a page of 3 past two hidden entries", []domain.WorkspaceID{a.ID}, 3, []string{launch, own, answered(qA)}},
		{"reach a and b", []domain.WorkspaceID{a.ID, b.ID}, 50, []string{launch, own, answered(qMounting), answered(qA)}},
		{"no reach limit", nil, 50, []string{launch, own, answered(qDeleted), answered(qMounting), answered(qA)}},
	} {
		if got := list(tc.reach, tc.limit); strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
			t.Errorf("%s: entries\n%s\nwant\n%s", tc.name, strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
		}
	}
}
