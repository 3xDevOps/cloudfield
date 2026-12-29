package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/attribution"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var blue = []attribution.Candidate{{Hue: 264.7, Weight: 1}}

func picture(sha string, hues []attribution.Candidate) *Picture {
	return &Picture{GitHubID: 7, SHA256: sha, ContentType: "image/png", Bytes: []byte("png " + sha), ETag: `"` + sha + `"`,
		Hues: hues, FetchedAt: time.Now(), CheckedAt: time.Now()}
}

// The migration adds empty picture tables and leaves every member and
// workspace as they were, with no picture and no icon.
func TestPicturesMigration(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, memberColorsMigration)
	if _, err := raw.Exec(`INSERT INTO members (id, display_name, public_key, color, color_dark, color_chosen, role, created_at)
		VALUES ('m-a', 'ann', ?, '#008492', '#61c568', 0, 'collaborator', 1)`, testKey(t, "")); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO workspaces (id, name, created_at, origin) VALUES ('ws-a', 'app', 1, 'https://github.com/octocat/app')`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v%d): %v", memberColorsMigration, err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	m, err := db.GetMember(ctx, "m-a")
	if err != nil {
		t.Fatal(err)
	}
	if m.Picture != "" || m.Color != "#008492" || m.ColorDark != "#61c568" || m.ColorChosen {
		t.Errorf("member after the migration = %+v, want its colors and no picture", m)
	}
	w, err := db.GetWorkspace(ctx, "ws-a")
	if err != nil {
		t.Fatal(err)
	}
	if w.Icon != "" || w.Origin != "https://github.com/octocat/app" {
		t.Errorf("workspace after the migration = %+v, want its origin and no icon", w)
	}
	if _, err = db.MemberPicture(ctx, "m-a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("MemberPicture = %v, want ErrNotFound", err)
	}
	if _, err = db.WorkspaceIcon(ctx, "ws-a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("WorkspaceIcon = %v, want ErrNotFound", err)
	}
}

// A first picture, and a changed one, draws the member's colors again from
// its hues with everyone else's held; the same picture again, or a picture
// of a member who chose their color, moves no color. Going back to
// automatic, or moving off another member's chosen color, draws from the
// picture too.
func TestAPictureDrawsOnlyItsMembersColors(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	var ids []domain.MemberID
	for _, name := range []string{"ann", "ben", "cat"} {
		m := &domain.Member{DisplayName: name, Role: domain.RoleCollaborator}
		if err := db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	ann, ben, cat := ids[0], ids[1], ids[2]
	store := func(who domain.MemberID, p *Picture) *domain.Member {
		t.Helper()
		before := colorsOf(t, db)
		changed, err := db.StoreMemberPicture(ctx, who, p)
		if err != nil {
			t.Fatal(err)
		}
		for id, was := range before {
			if id != who && colorsOf(t, db)[id] != was {
				t.Errorf("%s's picture moved %s's colors", who, id)
			}
		}
		return changed
	}

	changed := store(ben, picture("aaaaaaaaaaaaaaaa", blue))
	inputs := []attribution.MemberInput{{ID: string(ann)}, {ID: string(ben), Candidates: blue}, {ID: string(cat)}}
	colors := colorsOf(t, db)
	for i, id := range ids {
		if id != ben {
			inputs[i].Fixed = colors[id].Color
		}
	}
	if changed == nil || changed.ID != ben || changed.Picture != "aaaaaaaaaaaa" || changed.Color != attribution.Assign(inputs, attribution.Light)[1] {
		t.Fatalf("ben's first picture = %+v, want version aaaaaaaaaaaa and the blue drawn with the others held", changed)
	}
	if got, err := db.GetMember(ctx, ben); err != nil || got.Picture != "aaaaaaaaaaaa" || got.Color != changed.Color || got.ColorDark != changed.ColorDark {
		t.Fatalf("ben stored = %+v %v, want %+v", got, err, changed)
	}
	if again := store(ben, picture("aaaaaaaaaaaaaaaa", blue)); again != nil {
		t.Errorf("the same picture again changed %+v", again)
	}
	if grey := store(ben, picture("bbbbbbbbbbbbbbbb", nil)); grey == nil || grey.Picture != "bbbbbbbbbbbb" {
		t.Errorf("a changed picture = %+v, want version bbbbbbbbbbbb", grey)
	}
	wantApart(t, colorsOf(t, db))

	if _, _, err := db.SetMemberColor(ctx, cat, "#123456"); err != nil {
		t.Fatal(err)
	}
	if chosen := store(cat, picture("cccccccccccccccc", blue)); chosen == nil || chosen.Color != "#123456" || !chosen.ColorChosen {
		t.Errorf("cat's picture = %+v, want the picture and the chosen #123456 kept", chosen)
	}
	held := colorsOf(t, db)
	catFrom := func(annColor string) string {
		return attribution.Assign([]attribution.MemberInput{{ID: string(ann), Fixed: annColor}, {ID: string(ben), Fixed: held[ben].Color},
			{ID: string(cat), Candidates: blue}}, attribution.Light)[2]
	}
	if _, _, err := db.SetMemberColor(ctx, cat, ""); err != nil {
		t.Fatal(err)
	}
	auto := colorsOf(t, db)[cat]
	if auto.ColorChosen || auto.Color != catFrom(held[ann].Color) {
		t.Errorf("cat back to automatic = %+v, want %s drawn from the picture", auto, catFrom(held[ann].Color))
	}
	if _, _, err := db.SetMemberColor(ctx, ann, auto.Color); err != nil {
		t.Fatal(err)
	}
	if got := colorsOf(t, db)[cat].Color; got != catFrom(auto.Color) {
		t.Errorf("cat moved off ann's chosen %s = %s, want %s drawn from the picture", auto.Color, got, catFrom(auto.Color))
	}

	p, err := db.MemberPicture(ctx, ben)
	if err != nil || p.SHA256 != "bbbbbbbbbbbbbbbb" || string(p.Bytes) != "png bbbbbbbbbbbbbbbb" || p.Hues != nil {
		t.Fatalf("MemberPicture = %+v %v", p, err)
	}
	if _, err = db.StoreMemberPicture(ctx, "mem-nobody", picture("dddddddddddddddd", nil)); !errors.Is(err, ErrNotFound) {
		t.Errorf("a picture of nobody = %v, want ErrNotFound", err)
	}
}

// A member's GitHub id is the one their picture came from while it stays
// bound, else the account bound first; a subject that is no numeric id
// names none. Removing the member removes their picture.
func TestMemberGitHubIDs(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	add := func(name string, subjects ...string) domain.MemberID {
		t.Helper()
		m := &domain.Member{DisplayName: name, Role: domain.RoleCollaborator}
		if err := db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		for _, s := range subjects {
			if err := db.BindIdentity(ctx, &domain.Identity{Member: m.ID, Provider: "github", Subject: s}); err != nil {
				t.Fatal(err)
			}
		}
		return m.ID
	}
	ann, ben := add("ann", "101", "102"), add("ben", "mem-ben", "0", "007", "-3")
	if ids, err := db.MemberGitHubIDs(ctx); err != nil || len(ids) != 1 || ids[ann] != 101 {
		t.Fatalf("MemberGitHubIDs = %v %v, want ann's first account 101 and nothing for ben %s", ids, err, ben)
	}
	p := picture("aaaaaaaaaaaaaaaa", nil)
	p.GitHubID = 102
	if _, err := db.StoreMemberPicture(ctx, ann, p); err != nil {
		t.Fatal(err)
	}
	if ids, err := db.MemberGitHubIDs(ctx); err != nil || ids[ann] != 102 {
		t.Fatalf("MemberGitHubIDs = %v %v, want ann's picture's account 102", ids, err)
	}
	if err := db.DeleteMember(ctx, ann, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.MemberPicture(ctx, ann); !errors.Is(err, ErrNotFound) {
		t.Errorf("a removed member's picture = %v, want ErrNotFound", err)
	}
}

// A workspace's icon is its owner's picture, which every workspace of
// that owner shares; each write says which workspaces' icons it changed.
func TestWorkspacesShareTheirOwnersPicture(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	var ids []domain.WorkspaceID
	for _, name := range []string{"app", "site", "other"} {
		w := &domain.Workspace{Name: name}
		if err := db.CreateWorkspace(ctx, w); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, w.ID)
	}
	for _, id := range ids[:2] {
		if changed, err := db.SetWorkspaceIconOwner(ctx, id, "octocat"); err != nil || changed != nil {
			t.Fatalf("owner without a picture = %+v %v, want no icon changed", changed, err)
		}
	}
	if w, err := db.GetWorkspace(ctx, ids[0]); err != nil || w.Icon != "" {
		t.Fatalf("icon before the owner's picture = %+v %v", w, err)
	}
	changed, err := db.StoreOwnerPicture(ctx, "octocat", picture("eeeeeeeeeeeeeeee", nil))
	if err != nil || len(changed) != 2 || changed[0].ID != ids[0] || changed[1].ID != ids[1] || changed[1].Icon != "eeeeeeeeeeee" {
		t.Fatalf("the owner's first picture changed %+v %v, want app and site with icon eeeeeeeeeeee", changed, err)
	}
	if changed, err = db.StoreOwnerPicture(ctx, "octocat", picture("eeeeeeeeeeeeeeee", nil)); err != nil || changed != nil {
		t.Fatalf("the same picture again changed %+v %v", changed, err)
	}
	list, err := db.ListWorkspaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range list {
		if want := map[bool]string{true: "eeeeeeeeeeee"}[w.ID != ids[2]]; w.Icon != want {
			t.Errorf("%s icon = %q, want %q", w.Name, w.Icon, want)
		}
	}
	if p, perr := db.WorkspaceIcon(ctx, ids[1]); perr != nil || string(p.Bytes) != "png eeeeeeeeeeeeeeee" {
		t.Errorf("WorkspaceIcon = %+v %v", p, perr)
	}
	if _, err = db.WorkspaceIcon(ctx, ids[2]); !errors.Is(err, ErrNotFound) {
		t.Errorf("WorkspaceIcon without an owner = %v, want ErrNotFound", err)
	}
	if w, cerr := db.SetWorkspaceIconOwner(ctx, ids[1], ""); cerr != nil || w == nil || w.ID != ids[1] || w.Icon != "" {
		t.Errorf("site with no owner = %+v %v, want its icon gone", w, cerr)
	}
	if _, err = db.SetWorkspaceIconOwner(ctx, "ws-nowhere", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetWorkspaceIconOwner of nowhere = %v, want ErrNotFound", err)
	}
}

// A merge keeps the survivor's picture and colors and deletes the
// absorbed member's picture.
func TestMergeKeepsTheSurvivorsPicture(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := &domain.Member{DisplayName: "A", TailnetLogin: "a@", Role: domain.RoleAdmin}
	b := &domain.Member{DisplayName: "B", PublicKey: testKey(t, "b"), Role: domain.RoleAdmin}
	for i, m := range []*domain.Member{a, b} {
		if err := db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		if _, err := db.StoreMemberPicture(ctx, m.ID, picture([]string{"aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"}[i], blue)); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := db.GetMember(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.CreateMergeCode(ctx, a.ID, "code", now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	plan, err := db.PlanMerge(ctx, "code", b.ID, "", now)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := db.ProposeMerge(ctx, MergeProposal{CodeHash: "code", Proposer: b.ID, Keep: a.ID, Digest: plan.Digest, Now: now, Expires: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.AcceptMerge(ctx, MergeAccept{ProposalID: pm.ProposalID, Caller: a.ID, Digest: plan.Digest, Now: now}); err != nil {
		t.Fatal(err)
	}
	if got, gerr := db.GetMember(ctx, a.ID); gerr != nil || got.Picture != "aaaaaaaaaaaa" || lookOf(got) != lookOf(kept) {
		t.Errorf("survivor = %+v %v, want its picture and colors kept", got, gerr)
	}
	if _, err = db.MemberPicture(ctx, b.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("absorbed member's picture = %v, want it deleted", err)
	}
}
