package contextlevel

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestLevelOnlyDrops(t *testing.T) {
	t.Parallel()
	inputs := []Seen{
		{Level: Server, Method: "server.info"},
		{Level: Own, Trees: []domain.RunID{"run-a"}, Method: "run.get"},
		{Level: Person, Method: "prompt:door", Prompt: true},
		{Level: Server, Method: "workspace.list"},
		{Level: Team, Method: "coord.messages.list"},
		{Level: Own, Trees: []domain.RunID{"run-a"}, Method: "run.get"},
		{Level: Server, Method: "agent.list"},
		{Level: Outside, Method: "terminal.history"},
		{Level: Person, Method: "assistant.preferences"},
	}
	cur := Start(Seen{Level: Server, Method: "start"})
	for i, in := range inputs {
		next := Combine(cur, in)
		if next.Level > cur.Level || next.ReadLevel > cur.ReadLevel {
			t.Fatalf("input %d (%s at %s) raised %v to %v", i, in.Method, in.Level, cur, next)
		}
		if next.Level > in.Level {
			t.Fatalf("input %d (%s at %s) left the context at %s", i, in.Method, in.Level, next.Level)
		}
		cur = next
	}
	if cur.Level != Outside || cur.ReadLevel != Outside || cur.Trees != nil {
		t.Fatalf("after an outside read the context is %+v; want outside with no trees", cur)
	}
	if got := Combine(cur, Seen{Level: 0}); got.Level != Outside {
		t.Fatalf("an input with no level left %s; want outside", got.Level)
	}
}

func TestPromptLowersLevelButNotReadLevel(t *testing.T) {
	t.Parallel()
	cur := Start(Seen{Level: Server, Method: "start"})
	cur = Combine(cur, Seen{Level: Outside, Method: "prompt:connector", Prompt: true})
	if cur.Level != Outside || cur.ReadLevel != Server {
		t.Fatalf("after a connector prompt the context is %+v; want level outside, read level server", cur)
	}
	cur = Combine(cur, Seen{Level: Team, Method: "coord.messages.list"})
	if cur.ReadLevel != Team {
		t.Fatalf("after a teammate's mail the read level is %s; want team", cur.ReadLevel)
	}
}

func TestTwoTreesCountAsSeveral(t *testing.T) {
	t.Parallel()
	cur := Start(Seen{Level: Server, Method: "start"})
	cur = Combine(cur, Seen{Level: Own, Trees: []domain.RunID{"run-a"}, Method: "run.get"})
	if tree, ok := cur.OneTree(); !ok || tree != "run-a" {
		t.Fatalf("after one tree OneTree = %q, %v; want run-a", tree, ok)
	}
	cur = Combine(cur, Seen{Level: Own, Trees: []domain.RunID{"run-a"}, Method: "run.acp.history"})
	if _, ok := cur.OneTree(); !ok {
		t.Fatalf("a second read of the same tree made the context several: %+v", cur)
	}
	cur = Combine(cur, Seen{Level: Server, Method: "workspace.list"})
	cur = Combine(cur, Seen{Level: Own, Trees: []domain.RunID{"run-b"}, Method: "run.get"})
	if _, ok := cur.OneTree(); ok || !cur.Several || !slices.Equal(cur.Trees, []domain.RunID{"run-a", "run-b"}) {
		t.Fatalf("after two trees the context is %+v; want several, trees [run-a run-b]", cur)
	}

	noTree := Combine(Start(Seen{Level: Server}), Seen{Level: Own, Method: "memory.show"})
	if _, ok := noTree.OneTree(); ok || !noTree.Several {
		t.Fatalf("own text of no known tree gave %+v; want several", noTree)
	}

	many := Start(Seen{Level: Server})
	for i := range MaxTrees + 5 {
		many = Combine(many, Seen{Level: Own, Trees: []domain.RunID{domain.RunID("run-" + string(rune('a'+i)))}})
	}
	if len(many.Trees) != MaxTrees || !many.Several {
		t.Fatalf("after %d trees the context keeps %d, several %v; want %d and several", MaxTrees+5, len(many.Trees), many.Several, MaxTrees)
	}

	dropped := Combine(cur, Seen{Level: Team, Method: "coord.messages.list"})
	if dropped.Trees != nil || dropped.Several {
		t.Fatalf("a team context kept trees: %+v", dropped)
	}
}

func TestLevelTextForm(t *testing.T) {
	t.Parallel()
	for l := Outside; l <= Person; l++ {
		got, err := ParseLevel(l.String())
		if err != nil || got != l {
			t.Fatalf("ParseLevel(%q) = %v, %v", l.String(), got, err)
		}
	}
	if _, err := ParseLevel("trusted"); err == nil {
		t.Fatal("an unknown level parsed")
	}
}

func TestRefNamesOneContext(t *testing.T) {
	t.Parallel()
	good := []Ref{
		{Member: "m-1", Kind: KindConversation, Generation: 0},
		{Member: "m-1", Kind: KindConversation, Generation: 3},
		{Member: "m-1", Kind: KindWake, Wake: "wb-1"},
	}
	for _, r := range good {
		if err := r.Validate(); err != nil {
			t.Fatalf("%+v: %v", r, err)
		}
	}
	bad := []Ref{
		{Kind: KindConversation},
		{Member: "m-1", Kind: KindWake},
		{Member: "m-1", Kind: KindConversation, Wake: "wb-1"},
		{Member: "m-1", Kind: KindWake, Wake: "wb-1", Generation: 2},
		{Member: "m-1", Kind: "turn"},
	}
	for _, r := range bad {
		if err := r.Validate(); err == nil {
			t.Fatalf("%+v validated", r)
		}
	}
}
