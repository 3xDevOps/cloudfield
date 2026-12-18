package store

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/memstore"
)

func TestPeerMemoryFolderEditRequiresNewShare(t *testing.T) {
	for _, field := range []string{"body", "reason", "until"} {
		t.Run(field, func(t *testing.T) {
			f := newPeerMemory(t)
			enableTeamForTest(t, f.DB)
			ctx, owner := t.Context(), f.r.To
			e := f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Short queue"))
			first, err := f.policy.AskShared(ctx, f.b, f.r, allowQuote)
			if err != nil || first.Answer == nil {
				t.Fatalf("quote = %+v, %v", first, err)
			}
			f.r.Key = "repeat"
			reuse, fresh, err := f.Reserve(ctx, f.b, f.r)
			if err != nil || fresh || reuse.Answer == nil || reuse.ID == first.ID {
				t.Fatalf("reuse = %+v, fresh %t, %v", reuse, fresh, err)
			}

			edit := e
			switch field {
			case "body":
				edit.Body = "Long queue"
			case "reason":
				edit.Reason = "Faster builds"
			case "until":
				edit.UntilAt = f.now.AddDate(1, 0, 0).Truncate(24 * time.Hour)
			}
			files := memstore.Export([]memstore.Entry{edit})
			plan := preview(t, f.DB, owner, files)
			item := itemAt(t, plan, e.Path())
			if item.Outcome != memstore.PushEdit || !strings.Contains(item.Patch, "-share: shareable\n+share: mine\n") {
				t.Errorf("preview = %+v, want edit from shareable to mine", item)
			}
			f.count(t, "peer_answer", 1)
			out, err := f.DB.PushMemoryFolder(ctx, owner, files, memstore.Push{Plan: plan.Hash, Device: string(f.bDevice.ID)})
			if err != nil || !out.Written || itemAt(t, out, e.Path()) != item {
				t.Fatalf("push = %+v, %v", out, err)
			}
			next, err := f.DB.GetMemoryEntry(ctx, owner, e.ID, memstore.AudiencePage)
			if err != nil || next.Version != e.Version+1 || next.Share != memstore.ShareMine ||
				next.Body != edit.Body || next.Reason != edit.Reason || !next.UntilAt.Equal(edit.UntilAt) {
				t.Errorf("current entry = %+v, %v", next, err)
			}
			versions, err := f.DB.MemoryVersions(ctx, owner, e.ID)
			if err != nil || len(versions) < 2 || versions[0].Version != next.Version || versions[0].Share != memstore.ShareMine ||
				versions[1].Version != e.Version || versions[1].Share != memstore.ShareShareable {
				t.Errorf("history = %+v, %v", versions, err)
			}
			f.checkWithdrawn(t, []string{first.ID, reuse.ID})
			f.r.Key, f.now = "after-edit", f.now.Add(time.Hour)
			id := f.reserve(t)
			f.lookup(t, id)
			if _, err = f.DB.SetMemoryShare(ctx, owner, e.ID, memstore.ShareShareable, next.Version, string(f.bDevice.ID)); err != nil {
				t.Fatal(err)
			}
			f.lookup(t, id, e.ID)
		})
	}
}

func TestPeerMemoryFolderUnchangedKeepsShare(t *testing.T) {
	f := newPeerMemory(t)
	enableTeamForTest(t, f.DB)
	e := f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Queue"))
	first, err := f.policy.AskShared(t.Context(), f.b, f.r, allowQuote)
	if err != nil || first.Answer == nil {
		t.Fatalf("quote = %+v, %v", first, err)
	}
	out := push(t, f.DB, f.r.To, exportFolder(t, f.DB, f.r.To, false))
	if !out.Written || itemAt(t, out, e.Path()).Outcome != memstore.PushUnchanged {
		t.Fatalf("push = %+v", out)
	}
	got, err := f.Result(t.Context(), f.b, first.ID)
	if err != nil || got.Answer == nil {
		t.Fatalf("saved quote = %+v, %v", got, err)
	}
	if q, err := f.policy.PreviewMemory(t.Context(), f.bDevice, f.r.Workspace, e.ID, e.Version); err != nil || q == nil {
		t.Fatalf("shared version = %+v, %v", q, err)
	}
}

func TestPeerMemoryFolderPlanBeforeTeamEnabled(t *testing.T) {
	f := newPeerMemory(t)
	e := f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Short queue"))
	e.Body = "Long queue"
	files := memstore.Export([]memstore.Entry{e})
	off := preview(t, f.DB, f.r.To, files)
	enableTeamForTest(t, f.DB)
	if _, err := f.DB.PushMemoryFolder(t.Context(), f.r.To, files, memstore.Push{Plan: off.Hash}); !errors.Is(err, memstore.ErrStalePlan) {
		t.Fatalf("Team on with previous preview = %v, want stale plan", err)
	}
}

func TestPeerMemoryFolderPlanAcrossTeamRestart(t *testing.T) {
	f := newPeerMemory(t)
	enableTeamForTest(t, f.DB)
	ctx, owner := t.Context(), f.r.To
	e := f.share(t, personWrite(memstore.KindContext, f.r.Topic, "Short queue"))
	files := exportFolder(t, f.DB, owner, false)
	file := fileAt(t, files, e.Path())
	file.Content = withBody(t, file.Content, "Long queue")
	on := preview(t, f.DB, owner, files)

	var path string
	if err := f.DB.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	if err := f.DB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	db.SetAssistantMemory(true)
	off := preview(t, db, owner, files)
	line := fmt.Sprintf("%s\x00%s\x00edit\x00%s\x00%d\x00%d\x00%s\x00%x\x00\n",
		owner, file.Path, e.ID, e.Version, e.Version, e.State, sha256.Sum256([]byte(file.Content)))
	if want := fmt.Sprintf("%x", sha256.Sum256([]byte(line))); off.Hash != want {
		t.Fatalf("Team off hash = %s, want %s", off.Hash, want)
	}
	if _, err = db.PushMemoryFolder(ctx, owner, files, memstore.Push{Plan: on.Hash}); !errors.Is(err, memstore.ErrStalePlan) {
		t.Fatalf("Team off with previous preview = %v, want stale plan", err)
	}
	out, err := db.PushMemoryFolder(ctx, owner, files, memstore.Push{Plan: off.Hash})
	if err != nil || !out.Written || strings.Contains(itemAt(t, out, e.Path()).Patch, "+share: mine") {
		t.Fatalf("Team off push = %+v, %v", out, err)
	}
	next, err := db.GetMemoryEntry(ctx, owner, e.ID, memstore.AudiencePage)
	if err != nil || next.Version != e.Version+1 || next.Share != memstore.ShareShareable || next.Body != "Long queue" {
		t.Fatalf("Team off entry = %+v, %v", next, err)
	}
}
