package coord

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/memory"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// outcomeSecret is the gitleaks generic-api-key sample internal/secretscan
// tests with.
const outcomeSecret = "QmFzZTY0c2VjcmV0LWFldGhlci10ZXN0LTQy"

// Requirement R7 of the knowledge layer plan, end to end over the
// sessions' own sockets: knowledge.search with sessions returns exactly
// the reports that would have written an outcome note under today's rule,
// across the cutover from K1, where reports still write notes, to K3,
// which the workspace's knowledge switch turns on. Members reach only the
// workspaces they are granted.
func TestSessionSearchReturnsTodaysOutcomeReports(t *testing.T) {
	h := newHarness(t, 1, func(c *Config) { c.Evidence = &coordReportEvidenceCapture{id: "ev_outcomes"} })
	log, err := events.OpenSQLiteLog(filepath.Join(h.dir, "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	mem, err := memory.New(memory.Config{Store: h.db, Bus: h.bus, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	h.svc.cfg.Memory = mem
	h.start()
	ctx := t.Context()
	if _, err = h.svc.Provision(ctx, h.run(0), nil); err != nil {
		t.Fatal(err)
	}
	lib := &domain.Workspace{Name: "lib", BaseBranch: domain.DefaultBaseBranch}
	if err = h.db.CreateWorkspace(ctx, lib); err != nil {
		t.Fatal(err)
	}
	ada := h.runs[0].MemberID
	cole, ola, vic := h.member(domain.RoleCollaborator), h.member(domain.RoleCollaborator), h.member(domain.RoleCollaborator)
	root := h.member(domain.RoleSuperAdmin)
	for _, g := range []struct {
		ws domain.WorkspaceID
		m  domain.MemberID
	}{{h.workspace, ada}, {h.workspace, cole.ID}, {h.workspace, ola.ID}, {lib.ID, ola.ID}, {h.workspace, vic.ID}} {
		if err = h.db.GrantWorkspace(ctx, g.ws, g.m, ""); err != nil {
			t.Fatal(err)
		}
	}
	session := func(owner domain.MemberID, permission domain.Permission, extra *domain.Workspace) domain.RunID {
		t.Helper()
		r := *h.runs[0]
		r.ID, r.MemberID, r.Permission = "", owner, permission
		if createErr := h.db.CreateRun(ctx, &r); createErr != nil {
			t.Fatal(createErr)
		}
		if extra != nil {
			if reposErr := h.db.SetRunRepos(ctx, r.ID, []domain.RunRepo{{WorkspaceID: extra.ID, Name: extra.Name, Path: "/repos/" + extra.Name,
				BaseBranch: "main", BaseCommit: "abc"}}); reposErr != nil {
				t.Fatal(reposErr)
			}
		}
		if _, provisionErr := h.svc.Provision(ctx, r.ID, nil); provisionErr != nil {
			t.Fatal(provisionErr)
		}
		return r.ID
	}
	report := func(run domain.RunID, outcome, summary, key string) {
		t.Helper()
		if callErr := h.dial(t, run).Call(protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: outcome, Summary: summary,
			IdempotencyKey: key}, nil); callErr != nil {
			t.Fatalf("report %s from %s: %v", key, run, callErr)
		}
	}
	setRole := func(m domain.MemberID, role domain.Role) {
		t.Helper()
		if _, roleErr := h.db.SetMemberRole(ctx, m, role, root.ID); roleErr != nil {
			t.Fatal(roleErr)
		}
	}

	shipped, rewritten := session(cole.ID, "", nil), session(ada, "", nil)
	hidden := session(ola.ID, "", lib)
	report(shipped, protocol.CoordOutcomeSuccess, "Walrus parser shipped", "s1")
	report(rewritten, protocol.CoordOutcomeSuccess, "Walrus first draft", "r1")
	report(rewritten, protocol.CoordOutcomeFailure, "Walrus final summary", "r2")
	report(hidden, protocol.CoordOutcomeSuccess, "Walrus change in lib", "h1")

	if err = h.db.SetWorkspaceKnowledge(ctx, h.workspace, true); err != nil {
		t.Fatal(err)
	}
	blocked, isolated, viewed := session(ada, "", nil), session(ada, domain.PermissionIsolated, nil), session(vic.ID, "", nil)
	leaky, later := session(ada, "", nil), session(ada, "", nil)
	report(blocked, protocol.CoordOutcomeBlocked, "Walrus blocked on a key", "b1")
	report(isolated, protocol.CoordOutcomeSuccess, "Walrus isolated work", "i1")
	setRole(vic.ID, domain.RoleViewer)
	report(viewed, protocol.CoordOutcomeSuccess, "Walrus viewer work", "v1")
	report(leaky, protocol.CoordOutcomeSuccess, "Walrus deploy with token="+outcomeSecret, "x1")
	report(later, protocol.CoordOutcomeSuccess, "Walrus after the cutover", "a1")
	report(shipped, protocol.CoordOutcomeSuccess, "Walrus parser shipped again", "s2")
	setRole(vic.ID, domain.RoleCollaborator)
	setRole(cole.ID, domain.RoleViewer)

	search := func(reader domain.RunID, sessions bool) map[domain.RunID]protocol.KnowledgeItem {
		t.Helper()
		var found protocol.KnowledgeListResult
		if callErr := h.dial(t, reader).Call(protocol.MethodKnowledgeSearch, protocol.KnowledgeSearchParams{Words: "walrus withheld",
			Sessions: sessions}, &found); callErr != nil {
			t.Fatalf("knowledge.search from %s: %v", reader, callErr)
		}
		byRun := map[domain.RunID]protocol.KnowledgeItem{}
		for _, item := range found.Items {
			byRun[domain.RunID(item.RunID)] = item
		}
		return byRun
	}
	got := search(h.run(0), true)
	want := []domain.RunID{shipped, rewritten, leaky, later}
	if len(got) != len(want) {
		t.Errorf("session search found %d sessions' outcomes %v; want %v", len(got), got, want)
	}
	for run, text := range map[domain.RunID]string{
		shipped:   "success: Walrus parser shipped again",
		rewritten: "failure: Walrus final summary",
		later:     "success: Walrus after the cutover",
		leaky:     "success: (withheld: gitleaks rule ",
	} {
		if item, ok := got[run]; !ok || !strings.HasPrefix(item.Title, text) || item.NoteKind != "outcome" || strings.Contains(item.Body, outcomeSecret) {
			t.Errorf("outcome of %s = %+v, found %v; want titled %q, withheld", run, item, ok, text)
		}
	}
	for _, run := range []domain.RunID{hidden, blocked, isolated, viewed} {
		if _, ok := got[run]; ok {
			t.Errorf("session search returned the outcome of %s; want it left out", run)
		}
	}
	if _, ok := search(session(ola.ID, "", nil), true)[hidden]; !ok {
		t.Error("Ola's session search left out her own session's outcome in lib; want it, as she reaches lib")
	}
	if found := search(h.run(0), false); len(found) != 0 {
		t.Errorf("default search found outcomes %v; want none", found)
	}

	var notes protocol.MemorySearchResult
	if err = h.dial(t, h.run(0)).Call(protocol.MethodMemorySearch, protocol.MemorySearchParams{Source: protocol.MemorySourceReport}, &notes); err != nil {
		t.Fatal(err)
	}
	var noted []domain.RunID
	for _, n := range notes.Items {
		noted = append(noted, domain.RunID(n.RunID))
	}
	slices.Sort(noted)
	wantNoted := []domain.RunID{shipped, rewritten}
	slices.Sort(wantNoted)
	if !slices.Equal(noted, wantNoted) {
		t.Errorf("outcome notes in team memory are of %v; want only the two written before the switch, %v", noted, wantNoted)
	}
}
