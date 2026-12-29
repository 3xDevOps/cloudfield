package store

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

func converse(t *testing.T, db *DB, member domain.MemberID, harness string) memstore.Audience {
	t.Helper()
	if err := db.PutAssistantSession(context.Background(), &AssistantSession{MemberID: member, Agent: "claude", HarnessSessionID: harness}); err != nil {
		t.Fatal(err)
	}
	return memstore.AudienceConversation(harness)
}

func privateRead(t *testing.T, db *DB, member domain.MemberID) bool {
	t.Helper()
	marked, err := db.PrivateRead(context.Background(), member)
	if err != nil {
		t.Fatal(err)
	}
	return marked
}

func privateNote(t *testing.T, db *DB, member domain.MemberID) memstore.Entry {
	t.Helper()
	return mustPut(t, db, member, personWrite(memstore.KindPrivate, "health", "the thetaword appointment is on friday"))
}

func TestMemoryPrivateReadMarks(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	note := privateNote(t, db, a)
	lesson := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	touched := personWrite(memstore.KindLesson, "touched", "written after a private read")
	touched.TouchedPrivate = true
	touchedEntry := mustPut(t, db, a, touched)

	if _, err := db.GetMemoryEntry(ctx, a, note.ID, memstore.AudienceConversation("hs-1")); err == nil {
		t.Fatal("a private read with no conversation to mark returned the entry")
	}
	conv := converse(t, db, a, "hs-1")
	if _, err := db.GetMemoryEntry(ctx, a, lesson.ID, conv); err != nil || privateRead(t, db, a) {
		t.Fatalf("a lesson read marked the conversation: %v", err)
	}
	if _, err := db.GetMemoryEntry(ctx, a, note.ID, memstore.AudiencePage); err != nil || privateRead(t, db, a) {
		t.Fatalf("the page's read marked the conversation: %v", err)
	}
	reads := map[string]func() error{
		"get": func() error { _, err := db.GetMemoryEntry(ctx, a, note.ID, conv); return err },
		"path": func() error {
			_, err := db.GetMemoryEntryByPath(ctx, a, memstore.KindPrivate, "health", conv)
			return err
		},
		"touched": func() error { _, err := db.GetMemoryEntry(ctx, a, touchedEntry.ID, conv); return err },
		"list": func() error {
			_, _, err := db.ListMemoryEntries(ctx, a, memstore.List{Kind: memstore.KindPrivate, Audience: conv})
			return err
		},
		"search": func() error {
			_, err := db.SearchAssistantMemory(ctx, a, memstore.Search{Query: "thetaword", Audience: conv})
			return err
		},
	}
	for name, read := range reads {
		if _, err := db.ResetAssistantSession(ctx, a); err != nil {
			t.Fatal(err)
		}
		conv = converse(t, db, a, "hs-"+name)
		if err := read(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !privateRead(t, db, a) {
			t.Fatalf("%s of a private or private-touched entry left the conversation unmarked", name)
		}
	}
}

func TestMemoryPrivateMarkSurvivesRestart(t *testing.T) {
	t.Parallel()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	note := privateNote(t, db, a)
	if _, err = db.GetMemoryEntry(ctx, a, note.ID, converse(t, db, a, "hs-1")); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if !privateRead(t, openDBAt(t, path), a) {
		t.Fatal("the mark did not survive a restart")
	}
}

func TestMemoryPrivateMarkClearsOnNewContext(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	note := privateNote(t, db, a)
	if _, err := db.GetMemoryEntry(ctx, a, note.ID, converse(t, db, a, "hs-1")); err != nil || !privateRead(t, db, a) {
		t.Fatalf("not marked: %v", err)
	}
	if _, err := db.ResetAssistantSession(ctx, a); err != nil {
		t.Fatal(err)
	}
	if privateRead(t, db, a) {
		t.Fatal("New conversation kept the mark")
	}
	converse(t, db, a, "hs-2")
	if privateRead(t, db, a) {
		t.Fatal("the next conversation started marked")
	}
	if _, err := db.GetMemoryEntry(ctx, a, note.ID, memstore.AudienceConversation("hs-2")); err != nil || !privateRead(t, db, a) {
		t.Fatalf("not marked: %v", err)
	}
	converse(t, db, a, "hs-other-agent")
	if privateRead(t, db, a) {
		t.Fatal("an agent switch kept the mark")
	}
}

func TestMemoryTouchedPrivateNeverShareable(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	conv := converse(t, db, a, "hs-1")
	write := func(slug string) memstore.Entry {
		w := memstore.Write{Kind: memstore.KindLesson, Slug: slug, Body: "deploys need a second look", WrittenBy: memstore.ByAssistant,
			SourceKind: memstore.SourceMessage, Trust: memstore.LevelOwn, WorkspaceID: ws, FromConversation: true}
		return mustPut(t, db, a, w)
	}
	before := write("before")
	if before.TouchedPrivate {
		t.Fatal("a write before any private read is touched_private")
	}
	if _, err := db.GetMemoryEntry(ctx, a, privateNote(t, db, a).ID, conv); err != nil {
		t.Fatal(err)
	}
	after := write("after")
	if !after.TouchedPrivate {
		t.Fatal("a write from a marked conversation is not touched_private")
	}
	var refusal *memstore.ShareRefusal
	if _, err := db.SetMemoryShare(ctx, a, after.ID, memstore.ShareShareable, after.Version, "dev-a"); !errors.As(err, &refusal) {
		t.Fatalf("sharing a touched entry: %v", err)
	}
	if _, err := db.SetMemoryShare(ctx, a, before.ID, memstore.ShareShareable, before.Version, "dev-a"); err != nil {
		t.Fatalf("sharing an untouched entry: %v", err)
	}
}

func TestMemoryPrivateAudiences(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	note := privateNote(t, db, a)
	touched := personWrite(memstore.KindLesson, "touched", "the thetaword lesson")
	touched.TouchedPrivate = true
	mustPut(t, db, a, touched)
	for name, aud := range map[string]memstore.Audience{
		"wake": memstore.AudienceWake, "standing": memstore.AudienceStanding, "export": memstore.AudienceExport(false),
	} {
		if _, err := db.GetMemoryEntry(ctx, a, note.ID, aud); !isNotFound(err) {
			t.Errorf("%s read the private note: %v", name, err)
		}
		list, _, err := db.ListMemoryEntries(ctx, a, memstore.List{Audience: aud})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range list {
			if e.Kind == memstore.KindPrivate || (name == "wake" && e.TouchedPrivate) {
				t.Errorf("%s listed %s", name, e.Path())
			}
		}
		found, err := db.SearchAssistantMemory(ctx, a, memstore.Search{Query: "thetaword", Audience: aud})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range found {
			if e.Kind == memstore.KindPrivate || (name == "wake" && e.TouchedPrivate) {
				t.Errorf("%s search found %s", name, e.Path())
			}
		}
	}
	if privateRead(t, db, a) {
		t.Fatal("a wake, standing or export read marked the conversation")
	}
	shared, err := db.SharedMemoryEntries(ctx, a, mustCreateWorkspace(t, db).ID, memstore.SharedQuery{Query: "thetaword"})
	if err != nil || len(shared) != 0 {
		t.Fatalf("a teammate's lookup = %+v, %v", shared, err)
	}
}

func TestMemoryPrivateMarkPerMember(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, b := memoryMembers(t, db)
	converse(t, db, a, "hs-a")
	if _, err := db.GetMemoryEntry(ctx, b, privateNote(t, db, b).ID, converse(t, db, b, "hs-b")); err != nil {
		t.Fatal(err)
	}
	if privateRead(t, db, a) || !privateRead(t, db, b) {
		t.Fatal("b's private read marked a, or did not mark b")
	}
	if _, err := db.GetMemoryEntry(ctx, b, privateNote(t, db, a).ID, memstore.AudienceConversation("hs-b")); !isNotFound(err) {
		t.Fatalf("b read a's private note: %v", err)
	}
}

// TestPrivateSearchThenSendAndWake holds the memory half: a conversation
// search that returns a private excerpt marks the conversation before it
// returns, and a wake's search returns no private entry and marks nothing.
func TestPrivateSearchThenSendAndWake(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	privateNote(t, db, a)
	found, err := db.SearchAssistantMemory(ctx, a, memstore.Search{Query: "thetaword", Audience: memstore.AudienceWake})
	if err != nil || len(found) != 0 || privateRead(t, db, a) {
		t.Fatalf("wake search = %+v, %v", found, err)
	}
	found, err = db.SearchAssistantMemory(ctx, a, memstore.Search{Query: "thetaword", Audience: converse(t, db, a, "hs-1")})
	if err != nil || len(found) != 1 || !privateRead(t, db, a) {
		t.Fatalf("conversation search = %+v, %v; want the note and the mark", found, err)
	}
	if _, err = db.SearchAssistantMemory(ctx, a, memstore.Search{Query: "nothing-matches", Audience: memstore.AudienceConversation("hs-1")}); err != nil {
		t.Fatal(err)
	}
}
