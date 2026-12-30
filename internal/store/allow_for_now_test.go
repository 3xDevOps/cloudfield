package store

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestAllowForNowKeepsTheDeadlineAndEverySavedChoice(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	var runs []*domain.Run
	saved := map[domain.RunID]AutoAllow{}
	add := func(i int) {
		t.Helper()
		r := &domain.Run{WorkspaceID: w.ID, MemberID: ada.ID, HomeMemberID: ada.ID, Task: "test", Harness: "claude", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, PromptPolicy: domain.PermissionPromptsAsk}
		if i%3 == 2 {
			r.Mode = domain.LaunchHeadless
		}
		if i == 8 {
			r.Status = domain.RunProvisioning
		}
		if err = db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, r)
		if i%3 == 1 {
			attachChild(t, db, runs[i-1], r)
		}
		if i%2 == 0 {
			if err = db.SetRunAutoAllow(ctx, AutoAllowRow{RunID: r.ID, On: i%4 == 0, SetBy: ada.ID, SetAt: time.Now(), Source: domain.AutoAllowSourceLaunch, Client: domain.AutoAllowClientCLI}); err != nil {
				t.Fatal(err)
			}
		}
		saved[r.ID], err = db.RunAutoAllow(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 7; i++ {
		add(i)
	}
	other := liveACP(t, db, w.ID, bob.ID)
	if err = db.SetLaunchPrompts(ctx, ada.ID, domain.PermissionPromptsAsk, time.Now()); err != nil {
		t.Fatal(err)
	}
	initial, err := db.MemberAllowForNow(ctx, ada.ID)
	if err != nil || initial.Active() {
		t.Fatalf("initial %+v, %v", initial, err)
	}
	change := AllowForNowChange{Was: initial.Revision, Hours: 1, Client: domain.AutoAllowClientCLI}
	if _, err = db.SetAllowForNow(ctx, ada.ID, change); err != nil {
		t.Fatal(err)
	}
	on, err := db.MemberAllowForNow(ctx, ada.ID)
	if err != nil || !on.Active() || on.ExpiresAt.Sub(on.SetAt) != time.Hour {
		t.Fatalf("on %+v, %v", on, err)
	}
	for i := 7; i < 10; i++ {
		add(i)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	again, err := db.MemberAllowForNow(ctx, ada.ID)
	if err != nil || !again.Active() || again.ExpiresAt != on.ExpiresAt || again.Revision != on.Revision {
		t.Fatalf("restart %+v, %v", again, err)
	}
	if _, err = db.SetAllowForNow(ctx, ada.ID, change); !errors.Is(err, ErrConflict) {
		t.Fatalf("replay %v", err)
	}
	for _, r := range runs {
		a, e := db.EffectiveAutoAllow(ctx, r.ID)
		if e != nil || !a.On || a.SetBy != ada.ID || a.ExpiresAt != on.ExpiresAt {
			t.Fatalf("on %s %+v, %v", r.ID, a, e)
		}
		if a, e = db.RunAutoAllow(ctx, r.ID); e != nil || a != saved[r.ID] {
			t.Fatalf("saved %s %+v, %v", r.ID, a, e)
		}
	}
	if a, e := db.EffectiveAutoAllow(ctx, other.ID); e != nil || a.On {
		t.Fatalf("other member %+v, %v", a, e)
	}
	if choice, readErr := db.LaunchPrompts(ctx, ada.ID); readErr != nil || choice != domain.PermissionPromptsAsk {
		t.Fatalf("saved launch choice during timer = %q, %v", choice, readErr)
	}
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // read only
	for _, r := range runs {
		choice, a, e := effectiveAutoAllow(ctx, tx, r.ID, on.ExpiresAt.Add(-time.Nanosecond))
		if e != nil || choice != a || !a.On || a.ExpiresAt != on.ExpiresAt {
			t.Fatalf("before expiry %s %+v, %v", r.ID, a, e)
		}
		choice, a, e = effectiveAutoAllow(ctx, tx, r.ID, on.ExpiresAt)
		if e != nil || choice != a || a != saved[r.ID] {
			t.Fatalf("expired %s %+v, %v, want %+v", r.ID, a, e, saved[r.ID])
		}
	}
}

func TestAllowForNowChecksAllAttachedAncestors(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	parent := liveACP(t, db, w.ID, ada.ID)
	child := liveACP(t, db, w.ID, ada.ID)
	leaf := liveACP(t, db, w.ID, ada.ID)
	other := liveACP(t, db, w.ID, bob.ID)
	attachChild(t, db, parent, child)
	attachChild(t, db, child, leaf)
	mixed := liveACP(t, db, w.ID, ada.ID)
	attachChild(t, db, other, mixed)
	for _, r := range []*domain.Run{parent, child, leaf} {
		by := ada.ID
		if r == parent {
			by = bob.ID
		}
		if err := db.SetRunAutoAllow(ctx, AutoAllowRow{RunID: r.ID, SetBy: by, SetAt: time.Now(), Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientCLI}); err != nil {
			t.Fatal(err)
		}
	}
	a, err := db.MemberAllowForNow(ctx, ada.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.SetAllowForNow(ctx, ada.ID, AllowForNowChange{Was: a.Revision, Hours: 8, Client: domain.AutoAllowClientCLI}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []domain.RunID{parent.ID, child.ID, leaf.ID, mixed.ID} {
		if got, e := db.EffectiveAutoAllow(ctx, id); e != nil || got.On {
			t.Fatalf("guard %s %+v, %v", id, got, e)
		}
	}
	if err = db.ClearRunAutoAllow(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	ids, err := db.AllowForNowCandidates(ctx, ada.ID)
	if err != nil || !slices.Contains(ids, leaf.ID) || len(ids) != 3 {
		t.Fatalf("eligible %v, %v", ids, err)
	}
}
