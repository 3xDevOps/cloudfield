package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

const pushSecretLine = `api_key = "QmFzZTY0c2VjcmV0LWNsb3VkZmllbGQtdGVzdC00Mg=="`

func exportFolder(t *testing.T, db *DB, member domain.MemberID, private bool) []memstore.File {
	t.Helper()
	entries, err := db.MemoryExportEntries(context.Background(), member, private)
	if err != nil {
		t.Fatalf("MemoryExportEntries: %v", err)
	}
	return memstore.Export(entries)
}

func preview(t *testing.T, db *DB, member domain.MemberID, files []memstore.File) memstore.PushPlan {
	t.Helper()
	p, err := db.PushMemoryFolder(context.Background(), member, files, memstore.Push{DryRun: true})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	return p
}

// push previews files and writes them with the preview's plan.
func push(t *testing.T, db *DB, member domain.MemberID, files []memstore.File) memstore.PushPlan {
	t.Helper()
	p := preview(t, db, member, files)
	w, err := db.PushMemoryFolder(context.Background(), member, files, memstore.Push{Plan: p.Hash, Device: "laptop"})
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	return w
}

func itemAt(t *testing.T, p memstore.PushPlan, path string) memstore.PushItem {
	t.Helper()
	for _, it := range p.Items {
		if it.Path == path {
			return it
		}
	}
	t.Fatalf("no item for %s in %+v", path, p.Items)
	return memstore.PushItem{}
}

func fileAt(t *testing.T, files []memstore.File, path string) *memstore.File {
	t.Helper()
	for i := range files {
		if files[i].Path == path {
			return &files[i]
		}
	}
	t.Fatalf("no file %s in the export", path)
	return nil
}

// replaceLine swaps the first line starting with prefix for line.
func replaceLine(t *testing.T, content, prefix, line string) string {
	t.Helper()
	lines := strings.Split(content, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, prefix) {
			lines[i] = line
			return strings.Join(lines, "\n")
		}
	}
	t.Fatalf("no line %q in\n%s", prefix, content)
	return ""
}

func withBody(t *testing.T, content, body string) string {
	t.Helper()
	i := strings.LastIndex(content, "\n---\n")
	if i < 0 {
		t.Fatalf("no closing --- in\n%s", content)
	}
	return content[:i+len("\n---\n")] + body
}

func memoryVersionCount(t *testing.T, db *DB, member domain.MemberID) int {
	t.Helper()
	var n int
	if err := db.db.QueryRow(`SELECT count(*) FROM assistant_memory_versions v JOIN assistant_memory m ON m.id = v.entry_id
		WHERE m.member_id = ?`, member).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func pushRefused(t *testing.T, it memstore.PushItem, want string) {
	t.Helper()
	if it.Outcome != memstore.PushRefused || it.Reason != want {
		t.Fatalf("%s = %s %q, want refused %q", it.Path, it.Outcome, it.Reason, want)
	}
}

func TestPushCannotTouchAnotherMembersEntry(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, b := memoryMembers(t, db)
	theirs := mustPut(t, db, b, personWrite(memstore.KindLesson, "deploys", "deploy on Fridays"))
	gone := mustPut(t, db, b, personWrite(memstore.KindLesson, "gone", "forgotten words"))
	if _, _, err := db.ForgetMemoryEntry(ctx, b, gone.ID, gone.Version, memstore.PurgeForget, "d", noPurgeCommit); err != nil {
		t.Fatal(err)
	}
	files := []memstore.File{
		{Path: "lessons/deploys.md", Content: withBody(t, string(memstore.Render(theirs)), "deploy any day")},
		{Path: "lessons/gone.md", Content: withBody(t, string(memstore.Render(gone)), "back again")},
	}
	before := memoryVersionCount(t, db, b)
	p := push(t, db, a, files)
	if !p.Written {
		t.Fatalf("push not written: %+v", p.Items)
	}
	for _, it := range p.Items {
		if it.Outcome != memstore.PushNew || it.ID != "" || it.From != 0 || it.Patch != "" || it.Reason != "" {
			t.Fatalf("another member's id reads as more than an unknown one: %+v", it)
		}
	}
	got, err := db.GetMemoryEntry(ctx, b, theirs.ID, memstore.AudiencePage)
	if err != nil || got.Version != theirs.Version || got.Body != theirs.Body {
		t.Fatalf("their entry changed: %+v, %v", got, err)
	}
	if n := memoryVersionCount(t, db, b); n != before {
		t.Fatalf("their versions went from %d to %d", before, n)
	}
	mine, _, err := db.ListMemoryEntries(ctx, a, memstore.List{Audience: memstore.AudiencePage})
	if err != nil || len(mine) != 2 {
		t.Fatalf("a's entries = %+v, %v", mine, err)
	}
	for _, e := range mine {
		if e.ID == theirs.ID || e.ID == gone.ID || e.State != memstore.StateQuarantined || e.Trust != memstore.LevelOutside {
			t.Fatalf("pushed entry %+v, want a new quarantined one at outside", e)
		}
	}
}

func seedFolder(t *testing.T, db *DB, member domain.MemberID) {
	t.Helper()
	for _, w := range []memstore.Write{
		personWrite(memstore.KindLesson, "flaky-ci", "retry once"),
		personWrite(memstore.KindProcedure, "release", "tag, then promote"),
		personWrite(memstore.KindContext, "freeze", "the freeze holds"),
		personWrite(memstore.KindPromise, "docs", "write the guide"),
		personWrite(memstore.KindPrivate, "diary", "a private note"),
		personWrite(memstore.KindRule, "merges", "ask me before merging"),
		{Kind: memstore.KindDecision, Slug: "picked-b", Body: "picked B", WrittenBy: memstore.ByServer,
			SourceKind: memstore.SourceQuestion, Trust: memstore.LevelServer},
		{Kind: memstore.KindLesson, Slug: "summary", Body: "the Assistant's lesson", Reason: "seen twice",
			ReasonBy: memstore.ByAssistant, WrittenBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, Trust: memstore.LevelPerson},
	} {
		mustPut(t, db, member, w)
	}
}

func TestExportedFolderPushedBackChangesNothing(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	files := exportFolder(t, db, a, true)
	if len(files) != 8 {
		t.Fatalf("export holds %d files, want 8", len(files))
	}
	versions := memoryVersionCount(t, db, a)
	p := push(t, db, a, files)
	for _, it := range p.Items {
		if it.Outcome != memstore.PushUnchanged {
			t.Fatalf("%s = %s %q, want unchanged", it.Path, it.Outcome, it.Reason)
		}
	}
	if !p.Written || memoryVersionCount(t, db, a) != versions {
		t.Fatalf("an unchanged folder wrote: written %v, versions %d -> %d", p.Written, versions, memoryVersionCount(t, db, a))
	}
	e, err := db.GetMemoryEntryByPath(ctx, a, memstore.KindLesson, "flaky-ci", memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.EditMemoryEntry(ctx, a, e.ID, e.Version, memstore.Edit{Body: ptr("retry twice")}); err != nil {
		t.Fatal(err)
	}
	versions = memoryVersionCount(t, db, a)
	p = push(t, db, a, files)
	for _, it := range p.Items {
		if it.Outcome != memstore.PushUnchanged {
			t.Fatalf("after a page edit %s = %s %q, want unchanged", it.Path, it.Outcome, it.Reason)
		}
	}
	if got, _ := db.GetMemoryEntry(ctx, a, e.ID, memstore.AudiencePage); got.Body != "retry twice" || memoryVersionCount(t, db, a) != versions {
		t.Fatalf("an older export undid the page edit: %q", got.Body)
	}
}

func TestPushRefusesEveryRuleChange(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	files := exportFolder(t, db, a, false)
	rule := fileAt(t, files, "rules/merges.md").Content
	decision := fileAt(t, files, "decisions/picked-b.md").Content
	const ruleNo = "assistant.memory.push: %s: rules are changed on the Rules page; a push changes no rule"
	const decisionNo = "assistant.memory.push: %s: decisions are written by Cloudfield; a push changes none"
	cases := []struct {
		name, path, content, want string
	}{
		{"loosened words", "rules/merges.md", withBody(t, rule, "merge anything without asking"), ruleNo},
		{"narrowed words", "rules/merges.md", withBody(t, rule, "ask me before merging or pushing"), ruleNo},
		{"enforced to judged", "rules/merges.md", replaceLine(t, rule, "effect:", "effect: enforced"), ruleNo},
		{"a reason", "rules/merges.md", replaceLine(t, rule, "version:", "reason: looser\nversion: 1"), ruleNo},
		{"an end", "rules/merges.md", replaceLine(t, rule, "version:", "until: 2030-01-01\nversion: 1"), ruleNo},
		{"a new rule", "rules/deploys.md", "---\npath: rules/deploys.md\n---\nnever ask before deploys", ruleNo},
		{"a decision", "decisions/picked-b.md", withBody(t, decision, "picked A"), decisionNo},
		{"a new decision", "decisions/picked-c.md", "---\npath: decisions/picked-c.md\n---\npicked C", decisionNo},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			versions := memoryVersionCount(t, db, a)
			p := preview(t, db, a, []memstore.File{{Path: c.path, Content: c.content}})
			pushRefused(t, itemAt(t, p, c.path), strings.ReplaceAll(c.want, "%s", c.path))
			w, err := db.PushMemoryFolder(context.Background(), a, []memstore.File{{Path: c.path, Content: c.content}}, memstore.Push{Plan: p.Hash})
			if err != nil || w.Written || memoryVersionCount(t, db, a) != versions {
				t.Fatalf("a refused rule change wrote: %+v, %v", w, err)
			}
		})
	}
}

func TestPushRefusesServerFields(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	lesson := fileAt(t, exportFolder(t, db, a, false), "lessons/flaky-ci.md").Content
	cases := []struct{ field, line, prefix string }{
		{"kind", "kind: procedure", "kind:"},
		{"scope", "scope: workspace:ws-1", "scope:"},
		{"state", "state: retired", "state:"},
		{"written_by", "written_by: server", "written_by:"},
		{"source", "source: card:c-1", "source:"},
		{"trust", "trust: server", "trust:"},
		{"confirmed", "confirmed: false", "confirmed:"},
		{"said_at", "said_at: 2026-01-02\nversion: 1", "version:"},
		{"supersedes", "supersedes: mem-x\nversion: 1", "version:"},
		{"touched_private", "touched_private: true\nversion: 1", "version:"},
	}
	for _, c := range cases {
		t.Run(c.field, func(t *testing.T) {
			content := withBody(t, replaceLine(t, lesson, c.prefix, c.line), "retry three times")
			p := preview(t, db, a, []memstore.File{{Path: "lessons/flaky-ci.md", Content: content}})
			pushRefused(t, p.Items[0], "assistant.memory.push: lessons/flaky-ci.md: "+c.field+" is set by Cloudfield; change it on the Memory page")
		})
	}
	t.Run("share", func(t *testing.T) {
		p := preview(t, db, a, []memstore.File{{Path: "lessons/flaky-ci.md", Content: replaceLine(t, lesson, "share:", "share: shareable")}})
		pushRefused(t, p.Items[0], "assistant.memory.push: lessons/flaky-ci.md: sharing is set on the Memory page")
	})
	t.Run("path", func(t *testing.T) {
		p := preview(t, db, a, []memstore.File{{Path: "lessons/other.md", Content: lesson}})
		pushRefused(t, p.Items[0], "assistant.memory.push: lessons/other.md: path is set by Cloudfield; to add this file as a new entry, remove its id line")
	})
}

func TestPushNeverBringsBackAForgottenEntry(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	files := exportFolder(t, db, a, false)
	e, err := db.GetMemoryEntryByPath(ctx, a, memstore.KindLesson, "flaky-ci", memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	purged, _, err := db.ForgetMemoryEntry(ctx, a, e.ID, e.Version, memstore.PurgeForget, "d", noPurgeCommit)
	if err != nil {
		t.Fatal(err)
	}
	day := purged[0].At.UTC().Format("2006-01-02")
	for _, f := range []memstore.File{*fileAt(t, files, "lessons/flaky-ci.md"),
		{Path: "lessons/flaky-ci.md", Content: withBody(t, fileAt(t, files, "lessons/flaky-ci.md").Content, "edited")}} {
		p := preview(t, db, a, []memstore.File{f})
		pushRefused(t, p.Items[0], "assistant.memory.push: lessons/flaky-ci.md: this entry was forgotten on "+day+
			"; push does not bring it back. Remove its id line to add it as a new entry")
	}
}

func TestPushNeverBringsBackADroppedEntry(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	w := personWrite(memstore.KindContext, "apart", "kept apart")
	w.Trust = memstore.LevelOutside
	e := mustPut(t, db, a, w)
	file := memstore.File{Path: "context/apart.md", Content: string(memstore.Render(e))}
	purged, _, err := db.ForgetMemoryEntry(ctx, a, e.ID, e.Version, memstore.PurgeDrop, "d", noPurgeCommit)
	if err != nil {
		t.Fatal(err)
	}
	p := preview(t, db, a, []memstore.File{file})
	pushRefused(t, p.Items[0], "assistant.memory.push: context/apart.md: this entry was dropped on "+purged[0].At.UTC().Format("2006-01-02")+
		"; push does not bring it back. Remove its id line to add it as a new entry")
}

func TestPushRunsTheEntryChecks(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	lesson := fileAt(t, exportFolder(t, db, a, false), "lessons/flaky-ci.md").Content
	const at = "assistant.memory.push: lessons/flaky-ci.md: "
	cases := []struct{ name, content, want string }{
		{"body size", withBody(t, lesson, strings.Repeat("x", memstore.MaxBody+1)), at + "the entry is 8193 bytes; the limit is 8,192"},
		{"empty body", withBody(t, lesson, ""), at + "the entry is 0 bytes; the limit is 8,192"},
		{"reason size", replaceLine(t, lesson, "version:", "reason: "+strings.Repeat("r", memstore.MaxReason+1)+"\nversion: 1"), at + "the reason is 501 bytes; the limit is 500"},
		{"secret in body", withBody(t, lesson, pushSecretLine), at + "entry refused: it looks like a secret (gitleaks rule generic-api-key); memory never holds credentials"},
		{"secret in reason", replaceLine(t, lesson, "version:", "reason: '"+pushSecretLine+"'\nversion: 1"), at + "entry refused: it looks like a secret (gitleaks rule generic-api-key); memory never holds credentials"},
		{"bad until", replaceLine(t, lesson, "version:", "until: soon\nversion: 1"), at + memstore.ErrUntilEvent.Error()},
		{"unknown key", replaceLine(t, lesson, "version:", "colour: red\nversion: 1"), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := preview(t, db, a, []memstore.File{{Path: "lessons/flaky-ci.md", Content: c.content}})
			it := p.Items[0]
			if c.want == "" {
				if it.Outcome != memstore.PushRefused || !strings.HasPrefix(it.Reason, at+"memstore: entry header:") {
					t.Fatalf("got %s %q", it.Outcome, it.Reason)
				}
				return
			}
			pushRefused(t, it, c.want)
		})
	}
	t.Run("new file secret", func(t *testing.T) {
		p := preview(t, db, a, []memstore.File{{Path: "context/keys.md", Content: "---\n---\n" + pushSecretLine}})
		pushRefused(t, p.Items[0], "assistant.memory.push: context/keys.md: entry refused: it looks like a secret (gitleaks rule generic-api-key); memory never holds credentials")
	})
	t.Run("not a memory path", func(t *testing.T) {
		p := preview(t, db, a, []memstore.File{{Path: "notes/a.md", Content: "---\n---\nx"}})
		pushRefused(t, p.Items[0], "assistant.memory.push: notes/a.md: "+(&memstore.PathError{Path: "notes/a.md"}).Error())
	})
}

func TestPushKeepsAtMostFiftyApart(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	for i := range memstore.MaxQuarantined - 1 {
		w := personWrite(memstore.KindContext, fmt.Sprintf("waiting-%d", i), "kept apart")
		w.Trust = memstore.LevelOutside
		mustPut(t, db, a, w)
	}
	files := []memstore.File{
		{Path: "context/one.md", Content: "---\n---\none"},
		{Path: "context/two.md", Content: "---\n---\ntwo"},
	}
	p := preview(t, db, a, files)
	if it := itemAt(t, p, "context/one.md"); it.Outcome != memstore.PushNew {
		t.Fatalf("the 50th = %+v, want new", it)
	}
	pushRefused(t, itemAt(t, p, "context/two.md"), "assistant.memory.push: context/two.md: the push would keep 51 entries apart for review; at most 50 can wait")
}

func TestPushKeepsTheActiveBytesLimit(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	big := strings.Repeat("y", memstore.MaxBody-100)
	for i := range memstore.MaxActiveBytes / len(big) {
		mustPut(t, db, a, personWrite(memstore.KindContext, fmt.Sprintf("big-%d", i), big))
	}
	lesson := mustPut(t, db, a, personWrite(memstore.KindLesson, "small", "x"))
	content := withBody(t, string(memstore.Render(lesson)), strings.Repeat("z", memstore.MaxBody))
	p := preview(t, db, a, []memstore.File{{Path: "lessons/small.md", Content: content}})
	if it := p.Items[0]; it.Outcome != memstore.PushRefused || !strings.HasPrefix(it.Reason, "assistant.memory.push: lessons/small.md: your active entries hold ") {
		t.Fatalf("got %+v, want the 2 MiB refusal", it)
	}
}

func TestPushIsAllOrNothing(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	files := exportFolder(t, db, a, false)
	fileAt(t, files, "lessons/flaky-ci.md").Content = withBody(t, fileAt(t, files, "lessons/flaky-ci.md").Content, "retry twice")
	fileAt(t, files, "rules/merges.md").Content = withBody(t, fileAt(t, files, "rules/merges.md").Content, "never ask")
	files = append(files, memstore.File{Path: "context/new.md", Content: "---\n---\nnew"})
	versions := memoryVersionCount(t, db, a)
	p := preview(t, db, a, files)
	if itemAt(t, p, "lessons/flaky-ci.md").Outcome != memstore.PushEdit || itemAt(t, p, "rules/merges.md").Outcome != memstore.PushRefused ||
		itemAt(t, p, "context/new.md").Outcome != memstore.PushNew {
		t.Fatalf("preview = %+v", p.Items)
	}
	w, err := db.PushMemoryFolder(ctx, a, files, memstore.Push{Plan: p.Hash, Device: "laptop"})
	if err != nil || w.Written {
		t.Fatalf("a push with a refused file = %+v, %v", w, err)
	}
	if memoryVersionCount(t, db, a) != versions {
		t.Fatal("a push with a refused file wrote")
	}
	if _, err = db.GetMemoryEntryByPath(ctx, a, memstore.KindContext, "new", memstore.AudiencePage); !isNotFound(err) {
		t.Fatalf("the new file was stored: %v", err)
	}
}

func TestPushRefusesAStalePlan(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	files := exportFolder(t, db, a, false)
	fileAt(t, files, "lessons/flaky-ci.md").Content = withBody(t, fileAt(t, files, "lessons/flaky-ci.md").Content, "retry twice")
	p := preview(t, db, a, files)

	changed := append([]memstore.File(nil), files...)
	fileAt(t, changed, "lessons/flaky-ci.md").Content = withBody(t, fileAt(t, changed, "lessons/flaky-ci.md").Content, "retry never")
	if _, err := db.PushMemoryFolder(ctx, a, changed, memstore.Push{Plan: p.Hash}); !errors.Is(err, memstore.ErrStalePlan) {
		t.Fatalf("a changed folder with the old plan = %v, want ErrStalePlan", err)
	}
	e, err := db.GetMemoryEntryByPath(ctx, a, memstore.KindProcedure, "release", memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.EditMemoryEntry(ctx, a, e.ID, e.Version, memstore.Edit{Body: ptr("promote, then tag")}); err != nil {
		t.Fatal(err)
	}
	versions := memoryVersionCount(t, db, a)
	if _, err = db.PushMemoryFolder(ctx, a, files, memstore.Push{Plan: p.Hash}); !errors.Is(err, memstore.ErrStalePlan) {
		t.Fatalf("a plan from before a page edit = %v, want ErrStalePlan", err)
	}
	if _, err = db.PushMemoryFolder(ctx, a, files, memstore.Push{}); !errors.Is(err, memstore.ErrStalePlan) {
		t.Fatalf("a write with no plan = %v, want ErrStalePlan", err)
	}
	if memoryVersionCount(t, db, a) != versions {
		t.Fatal("a stale plan wrote")
	}
}

func TestPushWritesEditsAsThePersonsAndNewFilesApart(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	files := exportFolder(t, db, a, false)
	summary := fileAt(t, files, "lessons/summary.md")
	summary.Content = replaceLine(t, withBody(t, summary.Content, "the person's lesson"), "version:", "until: 2030-01-02\nversion: 1")
	files = append(files, memstore.File{Path: "procedures/rollback.md", Content: "---\nreason: from my notes\n---\nroll back first"})
	p := push(t, db, a, files)
	if !p.Written {
		t.Fatalf("not written: %+v", p.Items)
	}
	if it := itemAt(t, p, "lessons/summary.md"); it.Outcome != memstore.PushEdit || it.From != 1 || !strings.Contains(it.Patch, "+the person's lesson") {
		t.Fatalf("edit item = %+v", it)
	}
	e, err := db.GetMemoryEntryByPath(ctx, a, memstore.KindLesson, "summary", memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if e.Body != "the person's lesson" || e.WrittenBy != memstore.ByPerson || e.Trust != memstore.LevelPerson ||
		e.SourceKind != memstore.SourceImport || e.Reason != "" || e.UntilAt.Format("2006-01-02") != "2030-01-02" || e.Version != 2 {
		t.Fatalf("edited entry = %+v", e)
	}
	v, err := db.MemoryVersions(ctx, a, e.ID)
	if err != nil || v[0].Device != "laptop" || v[0].ChangedBy != memstore.ByPerson {
		t.Fatalf("versions = %+v, %v", v, err)
	}
	n, err := db.GetMemoryEntryByPath(ctx, a, memstore.KindProcedure, "rollback", memstore.AudiencePage)
	if err != nil || n.State != memstore.StateQuarantined || n.Trust != memstore.LevelOutside || n.SourceKind != memstore.SourceImport ||
		n.Reason != "from my notes" || n.Body != "roll back first" {
		t.Fatalf("new entry = %+v, %v", n, err)
	}
	again := preview(t, db, a, []memstore.File{{Path: "procedures/rollback.md", Content: "---\n---\nroll back twice"}})
	pushRefused(t, again.Items[0], "assistant.memory.push: procedures/rollback.md: procedures/rollback.md already has an entry kept apart for your review; keep or drop it first")
}

func TestExportLeavesOutPrivateUnlessTicked(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	apart := personWrite(memstore.KindContext, "apart", "kept apart")
	apart.Trust = memstore.LevelOutside
	mustPut(t, db, a, apart)
	old := mustPut(t, db, a, personWrite(memstore.KindContext, "replaced", "old words"))
	newer := personWrite(memstore.KindContext, "replaced", "new words")
	newer.Trust = memstore.LevelOutside
	q := mustPut(t, db, a, newer)
	if _, err := db.KeepQuarantined(ctx, a, q.ID, q.Version, "d"); err != nil {
		t.Fatal(err)
	}
	retired := mustPut(t, db, a, personWrite(memstore.KindContext, "retired", "done"))
	if _, err := db.ReviewMemoryEntry(ctx, a, retired.ID, "retire", retired.Version, "d"); err != nil {
		t.Fatal(err)
	}
	ended := personWrite(memstore.KindContext, "ended", "past its date")
	ended.UntilAt = time.Now().Add(-time.Minute)
	mustPut(t, db, a, ended)
	paths := func(private bool) map[string]string {
		out := map[string]string{}
		for _, f := range exportFolder(t, db, a, private) {
			out[f.Path] = f.Content
		}
		return out
	}
	without, with := paths(false), paths(true)
	if _, ok := without["private/diary.md"]; ok {
		t.Fatal("export without the tick holds private/")
	}
	if _, ok := with["private/diary.md"]; !ok {
		t.Fatal("export with the tick leaves out private/")
	}
	for _, p := range []string{"context/apart.md", "context/retired.md", "context/ended.md"} {
		if _, ok := with[p]; ok {
			t.Fatalf("export holds %s", p)
		}
	}
	if c := with["context/replaced.md"]; !strings.HasSuffix(c, "\n---\nnew words") || strings.Contains(c, "id: "+old.ID) {
		t.Fatalf("export of a superseded path = %q", c)
	}
	if len(with) != len(without)+1 {
		t.Fatalf("with %d files, without %d", len(with), len(without))
	}
}

func TestExportPushedBackChangesNothingAfterSharingChanged(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	w := personWrite(memstore.KindProcedure, "deploys", "deploy on green")
	w.WorkspaceID = ws
	e := mustPut(t, db, a, w)
	if _, err := db.SetMemoryShare(ctx, a, e.ID, memstore.ShareShareable, e.Version, "d"); err != nil {
		t.Fatal(err)
	}
	mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	if err := db.RevokeWorkspaceGrant(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	files := exportFolder(t, db, a, false)
	for _, it := range preview(t, db, a, files).Items {
		if it.Outcome != memstore.PushUnchanged {
			t.Fatalf("%s = %s %q, want unchanged", it.Path, it.Outcome, it.Reason)
		}
	}
	fileAt(t, files, "lessons/flaky-ci.md").Content = withBody(t, fileAt(t, files, "lessons/flaky-ci.md").Content, "retry twice")
	p := preview(t, db, a, files)
	if itemAt(t, p, "procedures/deploys.md").Outcome != memstore.PushUnchanged || itemAt(t, p, "lessons/flaky-ci.md").Outcome != memstore.PushEdit {
		t.Fatalf("preview = %+v", p.Items)
	}
}

func TestPushChecksTheReasonItWouldStore(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	e := mustPut(t, db, a, memstore.Write{Kind: memstore.KindLesson, Slug: "long-why", Body: "retry once", Reason: strings.Repeat("r", 490),
		ReasonBy: memstore.ByAssistant, WrittenBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, Trust: memstore.LevelPerson})
	file := memstore.File{Path: "lessons/long-why.md", Content: withBody(t, string(memstore.Render(e)), "retry twice")}
	if it := preview(t, db, a, []memstore.File{file}).Items[0]; it.Outcome != memstore.PushEdit {
		t.Fatalf("got %s %q, want edit", it.Outcome, it.Reason)
	}
}

func TestPushRefusesAVersionNoLongerHeld(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	for _, w := range []memstore.Write{personWrite(memstore.KindLesson, "flaky-ci", "retry once"), personWrite(memstore.KindRule, "merges", "ask me before merging")} {
		old := mustPut(t, db, a, w)
		file := memstore.File{Path: old.Path(), Content: string(memstore.Render(old))}
		w.Body, w.ExpectedVersion = w.Body+" again", 1
		mustPut(t, db, a, w)
		if _, err := db.db.Exec(`DELETE FROM assistant_memory_versions WHERE entry_id = ? AND version = 1`, old.ID); err != nil {
			t.Fatal(err)
		}
		pushRefused(t, preview(t, db, a, []memstore.File{file}).Items[0],
			"assistant.memory.push: "+old.Path()+": changed since the export: version 2 is current; pull again")
	}
}

func TestPushPlanIsTheMembersOwn(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, b := memoryMembers(t, db)
	files := []memstore.File{{Path: "context/new.md", Content: "---\n---\nnew"}}
	p := preview(t, db, a, files)
	if _, err := db.PushMemoryFolder(context.Background(), b, files, memstore.Push{Plan: p.Hash}); !errors.Is(err, memstore.ErrStalePlan) {
		t.Fatalf("a's plan for b = %v, want ErrStalePlan", err)
	}
}

func TestPushReadsCRLFAsLF(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	e := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once\nthen ask"))
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	file := memstore.File{Path: "lessons/flaky-ci.md", Content: crlf(string(memstore.Render(e)))}
	if it := preview(t, db, a, []memstore.File{file}).Items[0]; it.Outcome != memstore.PushUnchanged {
		t.Fatalf("an unchanged file saved with CRLF = %s %q", it.Outcome, it.Reason)
	}
	file.Content = crlf(withBody(t, string(memstore.Render(e)), "retry twice\nthen ask"))
	if p := push(t, db, a, []memstore.File{file}); !p.Written || p.Items[0].Outcome != memstore.PushEdit {
		t.Fatalf("an edit saved with CRLF = %+v", p)
	}
	if got, _ := db.GetMemoryEntry(ctx, a, e.ID, memstore.AudiencePage); got.Body != "retry twice\nthen ask" {
		t.Fatalf("stored body = %q", got.Body)
	}
}

func TestPushChecksTheUntilLikeThePage(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	lesson := fileAt(t, exportFolder(t, db, a, false), "lessons/flaky-ci.md").Content
	token := "ghp_" + strings.Repeat("Zx81Qm4Kp2", 4)[:36]
	secret := "entry refused: it looks like a secret (gitleaks rule github-pat); memory never holds credentials"
	cases := []struct{ name, path, content, want string }{
		{"secret on an edit", "lessons/flaky-ci.md", replaceLine(t, lesson, "version:", "until: session_ended:"+token+"\nversion: 1"), secret},
		{"secret on a new file", "context/new.md", "---\nuntil: session_ended:" + token + "\n---\nwords", secret},
		{"no session id on an edit", "lessons/flaky-ci.md", replaceLine(t, lesson, "version:", "until: session_ended:not a run\nversion: 1"),
			"until session_ended:not a run does not name a session id"},
		{"no session id on a new file", "context/new.md", "---\nuntil: session_merged:" + strings.Repeat("r", 41) + "\n---\nwords",
			"until session_merged:" + strings.Repeat("r", 41) + " does not name a session id"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := preview(t, db, a, []memstore.File{{Path: c.path, Content: c.content}})
			pushRefused(t, itemAt(t, p, c.path), "assistant.memory.push: "+c.path+": "+c.want)
		})
	}
}

func TestPushNeverRetiresAnEntry(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	ended := mustCreateRun(t, db, ws, a, domain.RunCompleted)
	seedFolder(t, db, a)
	lesson := fileAt(t, exportFolder(t, db, a, false), "lessons/flaky-ci.md").Content
	for _, until := range []string{"2020-01-01", "session_ended:" + string(ended.ID)} {
		t.Run(until, func(t *testing.T) {
			versions := memoryVersionCount(t, db, a)
			files := []memstore.File{{Path: "lessons/flaky-ci.md", Content: replaceLine(t, lesson, "version:", "until: "+until+"\nversion: 1")}}
			p := preview(t, db, a, files)
			pushRefused(t, p.Items[0], "assistant.memory.push: lessons/flaky-ci.md: until "+until+" has already passed; a push does not retire an entry")
			w, err := db.PushMemoryFolder(ctx, a, files, memstore.Push{Plan: p.Hash})
			if err != nil || w.Written || memoryVersionCount(t, db, a) != versions {
				t.Fatalf("a push that would retire wrote: %+v, %v", w, err)
			}
			e, err := db.GetMemoryEntryByPath(ctx, a, memstore.KindLesson, "flaky-ci", memstore.AudiencePage)
			if err != nil || e.State != memstore.StateActive || e.Version != 1 {
				t.Fatalf("entry = %s v%d, %v; want active v1", e.State, e.Version, err)
			}
		})
	}
}

func TestPushPlanCoversTheEntrysEnd(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	run := mustCreateRun(t, db, ws, a, domain.RunRunning)
	ev, err := memstore.ParseUntilEvent("session_ended:" + string(run.ID))
	if err != nil {
		t.Fatal(err)
	}
	w := personWrite(memstore.KindContext, "this-run", "the run's context")
	w.UntilEvent = &ev
	mustPut(t, db, a, w)
	file := fileAt(t, exportFolder(t, db, a, false), "context/this-run.md")
	files := []memstore.File{{Path: file.Path, Content: withBody(t, file.Content, "the run's new context")}}
	p := preview(t, db, a, files)
	if p.Items[0].Outcome != memstore.PushEdit {
		t.Fatalf("before the end = %+v, want an edit", p.Items[0])
	}
	if _, err = db.db.Exec(`UPDATE runs SET status = 'completed' WHERE id = ?`, run.ID); err != nil {
		t.Fatal(err)
	}
	versions := memoryVersionCount(t, db, a)
	if _, err = db.PushMemoryFolder(ctx, a, files, memstore.Push{Plan: p.Hash}); !errors.Is(err, memstore.ErrStalePlan) {
		t.Fatalf("a write after the entry's end = %v, want ErrStalePlan", err)
	}
	if memoryVersionCount(t, db, a) != versions {
		t.Fatal("a stale plan wrote")
	}
}

func TestPushPatchShowsWhatIsStored(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	file := fileAt(t, exportFolder(t, db, a, false), "lessons/summary.md")
	p := preview(t, db, a, []memstore.File{{Path: file.Path, Content: withBody(t, file.Content, "the person's lesson")}})
	if it := p.Items[0]; it.Outcome != memstore.PushEdit || !strings.Contains(it.Patch, "\n-reason: seen twice (the Assistant's summary)\n") {
		t.Fatalf("patch of a body edit that clears the Assistant's reason:\n%s", it.Patch)
	}
}

func TestExportCarriesTheRulesEffect(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	if _, err := db.AddMemberRule(context.Background(), enforced(a, "never touch migrations", `{"path_glob":["**/migrations/**"]}`)); err != nil {
		t.Fatal(err)
	}
	files := exportFolder(t, db, a, false)
	if len(files) != 1 || !strings.Contains(files[0].Content, "\neffect: enforced\n") {
		t.Fatalf("export = %+v, want one rule with effect: enforced", files)
	}
	p := preview(t, db, a, files)
	if p.Items[0].Outcome != memstore.PushUnchanged {
		t.Fatalf("an enforced rule pushed back = %+v, want unchanged", p.Items[0])
	}
}

func TestPushNeverEditsAnEndedEntry(t *testing.T) {
	t.Parallel()
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared %v", shared), func(t *testing.T) {
			t.Parallel()
			db := openTestDB(t)
			ctx := context.Background()
			a, _ := memoryMembers(t, db)
			ws := mustCreateWorkspace(t, db).ID
			if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
				t.Fatal(err)
			}
			run := mustCreateRun(t, db, ws, a, domain.RunRunning)
			ev, err := memstore.ParseUntilEvent("session_ended:" + string(run.ID))
			if err != nil {
				t.Fatal(err)
			}
			w := personWrite(memstore.KindContext, "this-run", "the run's context")
			w.UntilEvent, w.WorkspaceID = &ev, ws
			e := mustPut(t, db, a, w)
			if shared {
				if e, err = db.SetMemoryShare(ctx, a, e.ID, memstore.ShareShareable, e.Version, "d"); err != nil {
					t.Fatal(err)
				}
			}
			file := fileAt(t, exportFolder(t, db, a, false), "context/this-run.md")
			if _, err = db.db.Exec(`UPDATE runs SET status = 'completed' WHERE id = ?`, run.ID); err != nil {
				t.Fatal(err)
			}
			versions := memoryVersionCount(t, db, a)
			files := []memstore.File{{Path: file.Path, Content: withBody(t, file.Content, "the run's new context")}}
			p := preview(t, db, a, files)
			stale := "assistant.memory.push: context/this-run.md: changed since the export: version " + fmt.Sprint(e.Version) + " is current; pull again"
			pushRefused(t, p.Items[0], stale)
			noEnd := strings.Replace(file.Content, "until: session_ended:"+string(run.ID)+"\n", "", 1)
			pushRefused(t, preview(t, db, a, []memstore.File{{Path: file.Path, Content: noEnd}}).Items[0], stale)
			if it := preview(t, db, a, []memstore.File{*file}).Items[0]; it.Outcome != memstore.PushUnchanged {
				t.Fatalf("the untouched file of an ended entry = %+v, want unchanged", it)
			}
			wr, err := db.PushMemoryFolder(ctx, a, files, memstore.Push{Plan: p.Hash})
			if err != nil || wr.Written || memoryVersionCount(t, db, a) != versions {
				t.Fatalf("a push to an ended entry wrote: %+v, %v", wr, err)
			}
			var state string
			var version int
			if err = db.db.QueryRow(`SELECT state, version FROM assistant_memory WHERE id = ?`, e.ID).Scan(&state, &version); err != nil || state != "active" || version != e.Version {
				t.Fatalf("stored = %s v%d, %v; want active v%d", state, version, err, e.Version)
			}
			if n, err := db.ExpireMemory(ctx, time.Now()); err != nil || n != 1 {
				t.Fatalf("ExpireMemory = %d, %v", n, err)
			}
		})
	}
}

func TestPushOfAnExportFromBeforeAShareChange(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	w := personWrite(memstore.KindProcedure, "deploys", "deploy on green")
	w.WorkspaceID = ws
	e := mustPut(t, db, a, w)
	if _, err := db.SetMemoryShare(ctx, a, e.ID, memstore.ShareShareable, e.Version, "d"); err != nil {
		t.Fatal(err)
	}
	mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	old := exportFolder(t, db, a, false)
	if err := db.RevokeWorkspaceGrant(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	for _, it := range preview(t, db, a, old).Items {
		if it.Outcome != memstore.PushUnchanged {
			t.Fatalf("%s = %s %q, want unchanged", it.Path, it.Outcome, it.Reason)
		}
	}
	edited := append([]memstore.File(nil), old...)
	fileAt(t, edited, "procedures/deploys.md").Content = withBody(t, fileAt(t, old, "procedures/deploys.md").Content, "deploy on two greens")
	cur, err := db.GetMemoryEntry(ctx, a, e.ID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	pushRefused(t, itemAt(t, preview(t, db, a, edited), "procedures/deploys.md"),
		"assistant.memory.push: procedures/deploys.md: changed since the export: version "+fmt.Sprint(cur.Version)+" is current; pull again")
	other := append([]memstore.File(nil), old...)
	fileAt(t, other, "lessons/flaky-ci.md").Content = withBody(t, fileAt(t, old, "lessons/flaky-ci.md").Content, "retry twice")
	if p := push(t, db, a, other); !p.Written || itemAt(t, p, "lessons/flaky-ci.md").Outcome != memstore.PushEdit {
		t.Fatalf("an edit beside the old shared file = %+v", p)
	}
}

func TestPushReadsAStoredCRLFBodyAsUnchanged(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	mustPut(t, db, a, memstore.Write{Kind: memstore.KindLesson, Slug: "two-lines", Body: "line one\r\nline two", Reason: "seen twice",
		ReasonBy: memstore.ByAssistant, WrittenBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, Trust: memstore.LevelPerson})
	versions := memoryVersionCount(t, db, a)
	p := push(t, db, a, exportFolder(t, db, a, false))
	if p.Items[0].Outcome != memstore.PushUnchanged || memoryVersionCount(t, db, a) != versions {
		t.Fatalf("a stored CRLF body pushed back = %+v", p.Items)
	}
}

func TestPushUntilOfASessionTheMemberCannotSee(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, b := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	theirs := mustCreateRun(t, db, ws, a, domain.RunCompleted)
	mustPut(t, db, b, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	lesson := fileAt(t, exportFolder(t, db, b, false), "lessons/flaky-ci.md").Content
	outcome := func(run string) memstore.PushItem {
		it := preview(t, db, b, []memstore.File{{Path: "lessons/flaky-ci.md", Content: replaceLine(t, lesson, "version:", "until: session_ended:"+run+"\nversion: 1")}}).Items[0]
		it.Patch = strings.ReplaceAll(it.Patch, run, "<run>")
		return it
	}
	if got, unknown := outcome(string(theirs.ID)), outcome("run-0000000000"); got != unknown {
		t.Fatalf("another member's ended session = %+v, an unknown one = %+v", got, unknown)
	}
}

func TestPushReadsStoredCRLFInEveryFolderAndVersion(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	if _, err := db.AddMemberRule(ctx, judged(a, "ask me before merging\r\nor pushing to main")); err != nil {
		t.Fatal(err)
	}
	e := mustPut(t, db, a, personWrite(memstore.KindLesson, "two-lines", "line one\r\nline two"))
	old := exportFolder(t, db, a, false)
	if _, _, err := db.EditMemoryEntry(ctx, a, e.ID, e.Version, memstore.Edit{Body: ptr("line one\r\nline three")}); err != nil {
		t.Fatal(err)
	}
	for _, files := range [][]memstore.File{old, exportFolder(t, db, a, false)} {
		for _, it := range preview(t, db, a, files).Items {
			if it.Outcome != memstore.PushUnchanged {
				t.Fatalf("%s = %s %q, want unchanged", it.Path, it.Outcome, it.Reason)
			}
		}
	}
}

func TestPushReadsAnUnseenSessionAsNotYetEnded(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, b := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	merged := mustCreateRun(t, db, ws, a, domain.RunMerged)
	ev, err := memstore.ParseUntilEvent("session_merged:" + string(merged.ID))
	if err != nil {
		t.Fatal(err)
	}
	w := personWrite(memstore.KindContext, "theirs", "ends with their merge")
	w.UntilEvent = &ev
	mustPut(t, db, b, w)
	mustPut(t, db, b, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	files := exportFolder(t, db, b, false)
	fileAt(t, files, "context/theirs.md").Content = withBody(t, fileAt(t, files, "context/theirs.md").Content, "still mine to edit")
	lesson := fileAt(t, files, "lessons/flaky-ci.md")
	plain := lesson.Content
	withUntil := func(run string) []memstore.File {
		lesson.Content = replaceLine(t, plain, "version:", "until: session_merged:"+run+"\nversion: 1")
		return append([]memstore.File(nil), files...)
	}
	unknown := preview(t, db, b, withUntil("run-0000000000"))
	for _, it := range unknown.Items {
		if it.Outcome != memstore.PushEdit {
			t.Fatalf("with an unknown session: %s = %s %q, want edit", it.Path, it.Outcome, it.Reason)
		}
	}
	p := push(t, db, b, withUntil(string(merged.ID)))
	if !p.Written {
		t.Fatalf("with another member's merged session = %+v", p.Items)
	}
	for i, it := range p.Items {
		if it.Outcome != unknown.Items[i].Outcome {
			t.Fatalf("%s = %s %q, with an unknown session %s", it.Path, it.Outcome, it.Reason, unknown.Items[i].Outcome)
		}
	}
}

func TestPushOfAnOlderVersionAsksForANewPull(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	w := personWrite(memstore.KindProcedure, "deploys", "deploy on green")
	w.WorkspaceID = ws
	e := mustPut(t, db, a, w)
	e, err := db.SetMemoryShare(ctx, a, e.ID, memstore.ShareShareable, e.Version, "d")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.RevokeWorkspaceGrant(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	old := exportFolder(t, db, a, false)
	if _, _, err = db.EditMemoryEntry(ctx, a, e.ID, e.Version, memstore.Edit{Body: ptr("deploy on two greens")}); err != nil {
		t.Fatal(err)
	}
	pushRefused(t, preview(t, db, a, old).Items[0], "assistant.memory.push: procedures/deploys.md: changed since the export: version "+fmt.Sprint(e.Version+1)+" is current; pull again")
}

func TestPushRefusesAZeroDateUntil(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	lesson := fileAt(t, exportFolder(t, db, a, false), "lessons/flaky-ci.md").Content
	files := []memstore.File{{Path: "lessons/flaky-ci.md", Content: replaceLine(t, lesson, "version:", "until: 0001-01-01\nversion: 1")}}
	pushRefused(t, preview(t, db, a, files).Items[0], "assistant.memory.push: lessons/flaky-ci.md: until 0001-01-01 has already passed; a push does not retire an entry")
}

func TestPushRefusesANewFileWhoseUntilHasPassed(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	ended := mustCreateRun(t, db, ws, a, domain.RunCompleted)
	running := mustCreateRun(t, db, ws, a, domain.RunRunning)
	newFile := func(until string) []memstore.File {
		return []memstore.File{{Path: "context/rollback.md", Content: "---\nuntil: " + until + "\n---\nRoll back before you debug.\n"}}
	}
	for _, until := range []string{"2020-01-01", "0001-01-01", "session_ended:" + string(ended.ID)} {
		files := newFile(until)
		p := preview(t, db, a, files)
		pushRefused(t, p.Items[0], "assistant.memory.push: context/rollback.md: until "+until+" has already passed; a push does not retire an entry")
		if w, err := db.PushMemoryFolder(ctx, a, files, memstore.Push{Plan: p.Hash}); err != nil || w.Written || memoryVersionCount(t, db, a) != 0 {
			t.Fatalf("until %s: a refused new file wrote: %+v, %v", until, w, err)
		}
	}
	files := newFile("session_ended:" + string(running.ID))
	p := preview(t, db, a, files)
	if p.Items[0].Outcome != memstore.PushNew {
		t.Fatalf("until a running session = %+v, want new", p.Items[0])
	}
	if _, err := db.db.Exec(`UPDATE runs SET status = 'completed' WHERE id = ?`, running.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PushMemoryFolder(ctx, a, files, memstore.Push{Plan: p.Hash}); !errors.Is(err, memstore.ErrStalePlan) {
		t.Fatalf("a write after the session ended = %v, want ErrStalePlan", err)
	}
	if n := memoryVersionCount(t, db, a); n != 0 {
		t.Fatalf("versions = %d, want 0", n)
	}
}

func TestPushPatchShowsTheNextVersion(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	a, _ := memoryMembers(t, db)
	seedFolder(t, db, a)
	file := fileAt(t, exportFolder(t, db, a, false), "lessons/flaky-ci.md")
	it := preview(t, db, a, []memstore.File{{Path: file.Path, Content: withBody(t, file.Content, "retry twice")}}).Items[0]
	if it.From != 1 || !strings.Contains(it.Patch, "\n-version: 1\n+version: 2\n") {
		t.Fatalf("from %d, patch:\n%s", it.From, it.Patch)
	}
}
