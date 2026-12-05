package memory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// A member who views another member's session never sees that member's
// own rules, pins, decisions or proposals in its pack; its owner does.
func TestContextKeepsMemberItemsToTheirMember(t *testing.T) {
	f := newFixture(t)
	bob := f.member("Bob", domain.RoleCollaborator)
	r := f.run(f.dana, "claude", "task")
	ids := []string{
		f.rule(f.dana, protocol.KnowledgeWriteParams{Scope: "member", Text: "Answer Dana in short lines."}).ID,
		f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Scope: protocol.MemoryScopeMember, Pin: true, Text: "Dana's pinned gotcha."}).Item.ID,
		f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindDecision, Scope: protocol.MemoryScopeMember, Text: "Dana decided on tabs."}).Item.ID,
	}
	got, err := f.svc.HandleAgent(context.Background(), r.ID, protocol.MethodKnowledgePropose,
		[]byte(`{"type":"rule","scope":"member","text":"Remind Dana to rebase."}`))
	if err != nil {
		t.Fatal(err)
	}
	ids = append(ids, got.(protocol.KnowledgeItemResult).Item.ID)
	own, other := f.pack(f.svc, f.dana, r), f.pack(f.svc, bob, r)
	for _, id := range ids {
		if _, ok := packLine(own, id); !ok || !strings.Contains(own.Text, id) {
			t.Errorf("Dana's own pack lacks her member item %s:\n%s", id, own.Text)
		}
		if _, ok := packLine(other, id); ok || strings.Contains(other.Text, id) {
			t.Errorf("Bob's preview of Dana's session holds her member item %s:\n%s", id, other.Text)
		}
	}
	for _, text := range []string{"Answer Dana", "pinned gotcha", "tabs", "rebase"} {
		if strings.Contains(other.Text, text) {
			t.Errorf("Bob's preview holds %q", text)
		}
	}
}

// A session whose owner lost reach to its workspace cannot be read, even
// by someone who still reaches it.
func TestContextRefusesASessionItsOwnerNoLongerReaches(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	scoped, err := New(Config{Store: f.db, Bus: f.bus, Log: f.log})
	if err != nil {
		t.Fatal(err)
	}
	ola, sam := f.member("Ola", domain.RoleCollaborator), f.member("Sam", domain.RoleSuperAdmin)
	if err = f.db.GrantWorkspace(ctx, f.ws.ID, ola.ID, sam.ID); err != nil {
		t.Fatal(err)
	}
	f.rule(sam, protocol.KnowledgeWriteParams{Text: "Workspace secret process."})
	r := f.run(ola, "claude", "task")
	f.finish(r, time.Minute)
	f.pack(scoped, sam, r)
	if err = f.db.RevokeWorkspaceGrant(ctx, f.ws.ID, ola.ID, sam.ID); err != nil {
		t.Fatal(err)
	}
	_, err = scoped.KnowledgeContext(ctx, sam.ID, protocol.KnowledgeContextParams{RunID: string(r.ID)})
	want := fmt.Sprintf("knowledge.context: member %s does not reach workspace %s of session %s, so its context cannot be read", ola.ID, f.ws.ID, r.ID)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeDenied || perr.Message != want {
		t.Fatalf("preview after the owner lost reach = %v; want denied %q", err, want)
	}
}

// The authority block's budget counts every byte it writes: its frame,
// headings and separators as well as its entries.
func TestContextBudgetsTheBlockItWrites(t *testing.T) {
	f := newFixture(t)
	admin := f.member("Ada", domain.RoleAdmin)
	entries := 0
	var ids []string
	for i := range 4 {
		body := fmt.Sprintf("Rule %d.\n%s", i, strings.Repeat(fmt.Sprintf("line %d\n", i), 276))
		item := f.rule(admin, protocol.KnowledgeWriteParams{Text: body})
		ids = append(ids, item.ID)
		entries += len(fmt.Sprintf("[rule %s v1 | approved by Ada %s | scope workspace]\n", item.ID, time.Now().UTC().Format(time.DateOnly))) + len(strings.TrimSpace(body)) + 1
	}
	if entries > protocol.KnowledgeAuthorityBytes {
		t.Fatalf("entries are %d bytes; want them to fit %d alone", entries, protocol.KnowledgeAuthorityBytes)
	}
	p := f.pack(f.svc, f.dana, f.run(f.dana, "claude", "task"))
	_, after, _ := strings.Cut(p.Text, "</cloudfield-context>\n")
	written := len(p.Text) - len(after)
	if written > protocol.KnowledgeAuthorityBytes || !p.Overflow {
		t.Fatalf("authority block is %d bytes, overflow %v; want at most %d, marked overflow", written, p.Overflow, protocol.KnowledgeAuthorityBytes)
	}
	if l, _ := packLine(p, ids[3]); l.Shown != "indexed" || !strings.Contains(p.Text, "knowledge show "+ids[3]) {
		t.Errorf("last rule line = %+v; want it indexed by id", l)
	}
}

// A task names a root file, a dot directory and a ./ path as written.
func TestContextKeepsTheDotsOfNamedFiles(t *testing.T) {
	f := newFixture(t)
	admin := f.member("Ada", domain.RoleAdmin)
	mod := f.rule(admin, protocol.KnowledgeWriteParams{Scope: "path", ScopeRef: "go.mod", Text: "Run go mod tidy."})
	ci := f.rule(admin, protocol.KnowledgeWriteParams{Scope: "path", ScopeRef: ".github/**", Text: "Workflow changes need a security review."})
	p := f.pack(f.svc, f.dana, f.run(f.dana, "claude", "Update go.mod and .github/workflows/ci.yml."))
	for id, why := range map[string]string{mod.ID: "path go.mod matches go.mod, named in the task",
		ci.ID: "path .github/** matches .github/workflows/ci.yml, named in the task"} {
		if l, ok := packLine(p, id); !ok || l.Why != why {
			t.Errorf("line %s = %+v, %v; want %q", id, l, ok, why)
		}
	}
	if _, ok := packLine(f.pack(f.svc, f.dana, f.run(f.dana, "claude", "Bump ./go.mod")), mod.ID); !ok {
		t.Error("a task naming ./go.mod lacks the go.mod rule")
	}
}

// A decision citing a changed file is found behind any number of newer
// decisions that match nothing.
func TestContextFindsADecisionCitingAChangedFile(t *testing.T) {
	f := newFixture(t)
	cited := f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindDecision, Files: []string{"api/db.go"}, Text: "Pool size stays at four."})
	for i := range protocol.MemorySearchMaxLimit + 1 {
		f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindDecision, Text: fmt.Sprintf("Unrelated choice %d.", i)})
	}
	r := f.run(f.dana, "claude", "Fix the login page")
	f.diff(r, "", "api/db.go")
	if l, ok := packLine(f.pack(f.svc, f.dana, r), cited.Item.ID); !ok || l.Why != "recorded decision citing changed api/db.go" {
		t.Fatalf("line for the cited decision = %+v, %v; want it, citing api/db.go", l, ok)
	}
}

type countingLog struct {
	events.EventLog
	reads int
}

func (c *countingLog) ReadBefore(ctx context.Context, f events.Filter, after, before uint64, limit int) ([]events.Event, error) {
	c.reads++
	return c.EventLog.ReadBefore(ctx, f, after, before, limit)
}

// Each checkout's latest diff is read directly, however many snapshots
// another checkout took since.
func TestContextReadsEachCheckoutsLatestDiffDirectly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	admin := f.member("Ada", domain.RoleAdmin)
	rule := f.rule(admin, protocol.KnowledgeWriteParams{Scope: "path", ScopeRef: "migrations/**", Text: "Number migrations in order."})
	lib := &domain.Workspace{Name: "lib", BaseBranch: domain.DefaultBaseBranch}
	if err := f.db.CreateWorkspace(ctx, lib); err != nil {
		t.Fatal(err)
	}
	r := f.run(f.dana, "claude", "task")
	if err := f.db.SetRunRepos(ctx, r.ID, []domain.RunRepo{{WorkspaceID: lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main", BaseCommit: "abc"}}); err != nil {
		t.Fatal(err)
	}
	f.diff(r, lib.ID, "migrations/001.sql")
	for i := range 100 {
		f.diff(r, "", fmt.Sprintf("web/page%d.ts", i))
	}
	log := &countingLog{EventLog: f.log}
	svc, err := New(Config{Store: storetest.Unscoped{DB: f.db}, Bus: f.bus, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := packLine(f.pack(svc, f.dana, r), rule.ID); !ok || log.reads != 0 {
		t.Fatalf("rule selected %v after %d event-log pages; want it from the extra checkout's diff with no walk", ok, log.reads)
	}
}

type failingNames struct{ Store }

func (failingNames) MemberNames(context.Context, []domain.MemberID) (map[domain.MemberID]string, error) {
	return nil, errors.New("disk I/O error")
}

// A failed read of approvers' names fails the pack instead of printing ids.
func TestContextReturnsANameReadError(t *testing.T) {
	f := newFixture(t)
	f.rule(f.member("Ada", domain.RoleAdmin), protocol.KnowledgeWriteParams{Text: "Run make lint before every push."})
	svc, err := New(Config{Store: failingNames{storetest.Unscoped{DB: f.db}}, Bus: f.bus, Log: f.log})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.KnowledgeContext(context.Background(), f.dana.ID, protocol.KnowledgeContextParams{RunID: string(f.run(f.dana, "claude", "task").ID)})
	if err == nil || !strings.Contains(err.Error(), "disk I/O error") {
		t.Fatalf("pack with a failing name read = %v; want the error", err)
	}
}

// A rule matching a changed file ranks ahead of one matched only by a file
// the task names, and a later glob's changed match wins over an earlier
// glob's named one.
func TestContextRanksChangedPathsAheadOfNamedOnes(t *testing.T) {
	f := newFixture(t)
	admin := f.member("Ada", domain.RoleAdmin)
	named := f.rule(admin, protocol.KnowledgeWriteParams{Scope: "path", ScopeRef: "docs/**", Text: "Docs use sentence case."})
	changed := f.rule(admin, protocol.KnowledgeWriteParams{Scope: "path", ScopeRef: "src/**", Text: "Run the src tests."})
	both := f.rule(admin, protocol.KnowledgeWriteParams{Scope: "path", ScopeRef: "docs/**\nsrc/**", Text: "Keep docs and src in step."})
	r := f.run(f.dana, "claude", "Fix docs/a.md")
	f.diff(r, "", "src/b.go")
	p := f.pack(f.svc, f.dana, r)
	at := func(id string) int {
		return slices.IndexFunc(p.Lines, func(l protocol.KnowledgeContextLine) bool { return l.ID == id })
	}
	if at(changed.ID) < 0 || at(named.ID) < 0 || at(changed.ID) > at(named.ID) {
		t.Errorf("lines = %+v; want the changed-path rule ahead of the older named-only one", p.Lines)
	}
	if l, _ := packLine(p, both.ID); l.Why != "path src/** matches changed src/b.go" {
		t.Errorf("two-glob rule why = %q; want the changed match", l.Why)
	}
}

// A glob the matcher refuses is refused at write, and one already stored
// is listed as omitted with the reason.
func TestContextRefusesAndReportsMalformedGlobs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	admin := f.member("Ada", domain.RoleAdmin)
	_, err := f.svc.KnowledgeWrite(ctx, admin.ID, protocol.KnowledgeWriteParams{WorkspaceID: string(f.ws.ID), Type: "rule", Scope: "path",
		ScopeRef: "src/[ab.go", Text: "Typo glob."})
	wantError(t, err, protocol.CodeInvalidParams, `knowledge.write: path glob "src/[ab.go": syntax error in pattern`)
	item := &store.KnowledgeItem{Type: store.KnowledgeRule, WorkspaceID: f.ws.ID, ScopeKind: store.KnowledgeScopePath, ScopeRef: "src/[ab.go",
		Current: store.KnowledgeVersion{Body: "Stored before the check.", Source: store.MemoryFromMember, AuthorID: admin.ID}}
	if err = f.db.CreateKnowledge(ctx, item); err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.ActivateKnowledge(ctx, f.ws.ID, item.ID, 1, admin.ID); err != nil {
		t.Fatal(err)
	}
	p := f.pack(f.svc, f.dana, f.run(f.dana, "claude", "task"))
	if l, ok := packLine(p, item.ID); !ok || l.Shown != "omitted" || l.Why != `path glob "src/[ab.go": syntax error in pattern` || strings.Contains(p.Text, "Stored before") {
		t.Errorf("line for the stored bad glob = %+v, %v; want omitted with the reason, its text left out", l, ok)
	}
}
