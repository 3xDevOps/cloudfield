package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/attribution"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// look is how a member looks: their colors and whether they chose them.
type look struct {
	Color, ColorLight string
	ColorChosen       bool
}

func lookOf(m *domain.Member) look { return look{m.Color, m.ColorLight, m.ColorChosen} }

func colorsOf(t *testing.T, db *DB) map[domain.MemberID]look {
	t.Helper()
	members, err := db.ListMembers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[domain.MemberID]look, len(members))
	for _, m := range members {
		out[m.ID] = lookOf(m)
	}
	return out
}

func wantApart(t *testing.T, colors map[domain.MemberID]look) {
	t.Helper()
	for a, ca := range colors {
		for b, cb := range colors {
			if a >= b {
				continue
			}
			for _, pair := range [][2]string{{ca.Color, cb.Color}, {ca.ColorLight, cb.ColorLight}} {
				if d := attribution.Distance(pair[0], pair[1]); d < attribution.MinDistance {
					t.Errorf("%s %s and %s %s are %.3f apart", a, pair[0], b, pair[1], d)
				}
			}
		}
	}
}

// Members who join at the same time are drawn one at a time, each after
// those already there: drawn from the same state, two would take colors
// nearly alike whenever their ids hash to hues within about 36 degrees.
func TestJoinsAtTheSameTimeGetColorsApart(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Go(func() {
			errs <- db.CreateMember(context.Background(), &domain.Member{DisplayName: fmt.Sprint("joiner ", i), Role: domain.RoleCollaborator})
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	colors := colorsOf(t, db)
	for id, c := range colors {
		if c.Color == "" || c.ColorLight == "" || c.ColorChosen {
			t.Errorf("%s joined with %+v, want drawn colors on both themes", id, c)
		}
	}
	wantApart(t, colors)
}

func TestChoosingAColorMovesOnlyTheMembersTooCloseToIt(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	var ids []domain.MemberID
	for _, name := range []string{"ann", "ben", "cat", "dan"} {
		m := &domain.Member{DisplayName: name, Role: domain.RoleCollaborator}
		if err := db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	ann, ben, dan := ids[0], ids[1], ids[3]

	choose := func(who domain.MemberID, color string) []domain.MemberID {
		t.Helper()
		before := colorsOf(t, db)
		me, changed, err := db.SetMemberColor(ctx, who, color)
		if err != nil {
			t.Fatal(err)
		}
		after := colorsOf(t, db)
		if me.ID != who || after[who] != lookOf(me) {
			t.Fatalf("SetMemberColor returned %+v, stored %+v", me, after[who])
		}
		var moved []domain.MemberID
		for _, m := range changed {
			moved = append(moved, m.ID)
		}
		for id, was := range before {
			if id == who {
				continue
			}
			now := after[id]
			for _, c := range [][3]string{{"dark", was.Color, now.Color}, {"light", was.ColorLight, now.ColorLight}} {
				near := color != "" && !was.ColorChosen && attribution.Distance(c[1], color) < attribution.MinDistance
				switch {
				case near && attribution.Distance(c[2], color) < attribution.MinDistance:
					t.Errorf("%s's %s color %s stayed within reach of %s", id, c[0], c[2], color)
				case !near && c[1] != c[2]:
					t.Errorf("%s's %s color moved from %s to %s, though it was not close to %s", id, c[0], c[1], c[2], color)
				}
			}
		}
		return moved
	}

	target := colorsOf(t, db)[ben].Color
	if moved := choose(dan, target); len(moved) < 2 || moved[0] != dan || !slices.Contains(moved, ben) {
		t.Fatalf("dan taking ben's color changed %v, want dan, then ben among those moved", moved)
	}
	if got := colorsOf(t, db)[dan]; got != (look{target, target, true}) {
		t.Fatalf("dan = %+v, want %s chosen on both themes", got, target)
	}
	if moved := choose(ann, target); len(moved) != 1 || moved[0] != ann {
		t.Fatalf("ann taking dan's chosen color changed %v, want ann alone: a chosen color never moves", moved)
	}
	if moved := choose(ann, target); len(moved) != 0 {
		t.Fatalf("choosing the same color again changed %v", moved)
	}

	if moved := choose(ann, ""); len(moved) != 1 || moved[0] != ann {
		t.Fatalf("ann going back to automatic changed %v, want ann alone", moved)
	}
	colors := colorsOf(t, db)
	if got := colors[ann]; got.ColorChosen || got.ColorLight == "" {
		t.Fatalf("ann after automatic = %+v, want drawn colors", got)
	}
	wantApart(t, colors)
	if moved := choose(ann, ""); len(moved) != 0 {
		t.Fatalf("automatic while automatic changed %v", moved)
	}

	if _, _, err := db.SetMemberColor(ctx, "mem-nobody", "#123456"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetMemberColor of nobody = %v, want ErrNotFound", err)
	}
}

// The migration keeps a color outside the old palette as chosen on both
// themes and draws, in join order, everyone else's around it; a merged
// member keeps its row as it was, and a restart moves nothing.
func TestMemberColorsMigration(t *testing.T) {
	t.Parallel()
	const previous = memberColorsMigration - 1
	path := filepath.Join(t.TempDir(), "aether.db")
	raw := openLegacy(t, path, previous)
	for _, row := range [][]string{
		{"m-c", "#3CB44B", "3", ""}, {"m-a", "#e6194b", "1", ""}, {"m-b", "#123456", "2", ""},
		{"m-d", "#ABCDEF", "4", ""}, {"m-e", "red", "5", ""}, {"m-x", "#ffe119", "6", "m-a"},
	} {
		if _, err := raw.Exec(`INSERT INTO members (id, display_name, public_key, color, role, created_at, merged_into)
			VALUES (?, ?, ?, ?, 'collaborator', ?, ?)`, row[0], row[0], testKey(t, ""), row[1], row[2], row[3]); err != nil {
			t.Fatalf("seed %s: %v", row[0], err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v%d): %v", previous, err)
	}
	got := colorsOf(t, db)
	for id, color := range map[domain.MemberID]string{"m-b": "#123456", "m-d": "#abcdef"} {
		if got[id] != (look{color, color, true}) {
			t.Errorf("%s = %+v, want %s chosen on both themes", id, got[id], color)
		}
	}
	inputs := []attribution.MemberInput{{ID: "m-a"}, {ID: "m-b", Fixed: "#123456"}, {ID: "m-c"}, {ID: "m-d", Fixed: "#abcdef"}, {ID: "m-e"}}
	dark, light := attribution.Assign(inputs, attribution.Dark), attribution.Assign(inputs, attribution.Light)
	for i, id := range []domain.MemberID{"m-a", "m-b", "m-c", "m-d", "m-e"} {
		if inputs[i].Fixed == "" && got[id] != (look{dark[i], light[i], false}) {
			t.Errorf("%s = %+v, want drawn %s and %s", id, got[id], dark[i], light[i])
		}
	}
	var color, colorLight string
	var chosen bool
	if err := db.db.QueryRow(`SELECT color, color_light, color_chosen FROM members WHERE id = 'm-x'`).Scan(&color, &colorLight, &chosen); err != nil {
		t.Fatal(err)
	}
	if color != "#ffe119" || colorLight != "" || chosen {
		t.Errorf("merged member = %s %q %v, want its row as it was", color, colorLight, chosen)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if again := colorsOf(t, db); fmt.Sprint(again) != fmt.Sprint(got) {
		t.Errorf("after a restart = %v, want %v", again, got)
	}
}
