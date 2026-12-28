package contextlevel

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestMatrixCells(t *testing.T) {
	t.Parallel()
	ownOne := State{Level: Own, ReadLevel: Own, Trees: []domain.RunID{"run-a"}}
	ownSeveral := State{Level: Own, ReadLevel: Own, Trees: []domain.RunID{"run-a", "run-b"}, Several: true}
	rows := []struct {
		name  string
		state State
	}{
		{"person", State{Level: Person, ReadLevel: Person}},
		{"server", State{Level: Server, ReadLevel: Server}},
		{"own one tree", ownOne},
		{"own several", ownSeveral},
		{"team", State{Level: Team, ReadLevel: Team}},
		{"outside", State{Level: Outside, ReadLevel: Outside}},
	}
	type cell struct {
		name       string
		class      string
		ownCarried bool
		texts      []AudienceOf
		named      bool
	}
	cols := []cell{
		{name: "typed"},
		{name: "typed plain on own carried", class: ClassPlain, ownCarried: true},
		{name: "typed plain not carried", class: ClassPlain},
		{name: "to member", texts: []AudienceOf{{Param: "reason", Audience: ToMember}}},
		{name: "to own tree same", texts: []AudienceOf{{Param: "message", Audience: ToOwnTree, Tree: "run-a"}}},
		{name: "to own tree other", texts: []AudienceOf{{Param: "message", Audience: ToOwnTree, Tree: "run-c"}}},
		{name: "to own any", texts: []AudienceOf{{Param: "text", Audience: ToOwnAny}}},
		{name: "to team", texts: []AudienceOf{{Param: "body", Audience: ToTeam}}},
		{name: "to team named", texts: []AudienceOf{{Param: "body", Audience: ToTeam}}, named: true},
		{name: "outward", texts: []AudienceOf{{Param: "body", Audience: Outward}}},
		{name: "outward named", texts: []AudienceOf{{Param: "body", Audience: Outward}}, named: true},
		{name: "member and outward", texts: []AudienceOf{{Param: "reason", Audience: ToMember}, {Param: "title", Audience: Outward}}},
	}
	N, C := None, Card
	want := map[string][]Verdict{
		//             typed plainC plainN member same other any team named out outN mix
		"person":       {N, N, N, N, N, N, N, N, N, N, N, N},
		"server":       {N, N, N, N, N, N, N, N, N, N, N, N},
		"own one tree": {N, N, N, N, N, C, C, C, N, C, C, C},
		"own several":  {N, N, N, N, C, C, C, C, N, C, C, C},
		"team":         {C, N, C, C, C, C, C, C, C, C, C, C},
		"outside":      {C, N, C, C, C, C, C, C, C, C, C, C},
	}
	for _, row := range rows {
		for i, col := range cols {
			named := func(AudienceOf) bool { return col.named }
			got, note := Decide(row.state, col.class, col.ownCarried, col.texts, named)
			if got != want[row.name][i] {
				t.Errorf("%s / %s = %v; want %v", row.name, col.name, got, want[row.name][i])
			}
			if (got == Card) != (note != "") {
				t.Errorf("%s / %s: verdict %v with note %q", row.name, col.name, got, note)
			}
		}
	}
}

func TestUnknownStateAndAudienceAreCards(t *testing.T) {
	t.Parallel()
	never := func(AudienceOf) bool { return false }
	if v, _ := Decide(State{}, "", false, nil, never); v != Card {
		t.Fatalf("a state with no level = %v; want a card", v)
	}
	if v, _ := Decide(State{Level: Own, Trees: []domain.RunID{"run-a"}}, "", false, []AudienceOf{{Param: "x", Audience: 0}}, never); v != Card {
		t.Fatalf("a text with no audience from own = %v; want a card", v)
	}
	if v, _ := Decide(State{Level: Own, Trees: []domain.RunID{"run-a"}}, "", false, []AudienceOf{{Param: "x", Audience: ToOwnTree}}, never); v != Card {
		t.Fatalf("own-tree words with no tree = %v; want a card", v)
	}
	if v, _ := Decide(State{Level: Server}, "", false, []AudienceOf{{Param: "x", Audience: 0}}, never); v != Card {
		t.Fatalf("a text with no audience from server = %v; want a card", v)
	}
	for _, l := range []Level{0, -1, Person + 1} {
		if v, _ := Decide(State{Level: l, ReadLevel: l}, ClassPlain, true, nil, never); v != Card {
			t.Errorf("a plain carried call from level %d = %v; want a card", l, v)
		}
	}
	if v, _ := Decide(State{Level: Outside, ReadLevel: Outside}, ClassPlain, true, nil, never); v != None {
		t.Errorf("a plain carried call from outside = %v; want none", v)
	}
}

func TestCardNotesSayWhy(t *testing.T) {
	t.Parallel()
	never := func(AudienceOf) bool { return false }
	team := []AudienceOf{{Param: "body", Audience: ToTeam}}
	after := func(causes ...Cause) State {
		st := Start(Seen{Level: Team})
		for _, c := range causes {
			st = Combine(st, Seen{Level: Outside, Cause: c})
		}
		return st
	}
	cases := []struct {
		state State
		want  string
	}{
		{State{Level: Outside}, "Asked because this conversation has read text from outside your team."},
		{after(CauseError, ""), "Asked because an earlier action failed and its error message came from outside your team."},
		{after("", CauseError), "Asked because this conversation has read text from outside your team."},
		{State{Level: Team}, "Asked because this conversation has read a teammate's words."},
		{State{Level: Own, Trees: []domain.RunID{"run-a", "run-b"}, Several: true}, "Asked because this conversation has read more than one of your sessions, and these words would go to another."},
		{State{Level: Own, Trees: []domain.RunID{"run-a"}}, "Asked because this conversation would send words from one session to another."},
	}
	for _, c := range cases {
		_, note := Decide(c.state, "", false, team, never)
		if note != c.want {
			t.Errorf("%s: note %q; want %q", c.state.Level, note, c.want)
		}
		wake := WakeNote(note)
		if wake != strings.Replace(c.want, "this conversation", "this turn your Assistant started on its own", 1) || strings.Contains(wake, "wake") {
			t.Errorf("wake note %q", wake)
		}
	}
}
