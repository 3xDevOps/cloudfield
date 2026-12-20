package memstore

import (
	"errors"
	"strings"
	"testing"
)

func TestMemoryParsePath(t *testing.T) {
	t.Parallel()
	good := map[string]struct {
		kind Kind
		slug string
	}{
		"rules/ask-before-migrations.md":             {KindRule, "ask-before-migrations"},
		"decisions/a.md":                             {KindDecision, "a"},
		"lessons/flaky-ci-2.md":                      {KindLesson, "flaky-ci-2"},
		"procedures/deploy.md":                       {KindProcedure, "deploy"},
		"context/shop.md":                            {KindContext, "shop"},
		"promises/send-report.md":                    {KindPromise, "send-report"},
		"private/notes.md":                           {KindPrivate, "notes"},
		"lessons/" + strings.Repeat("a", 48) + ".md": {KindLesson, strings.Repeat("a", 48)},
	}
	for path, want := range good {
		k, slug, err := ParsePath(path)
		if err != nil || k != want.kind || slug != want.slug {
			t.Errorf("ParsePath(%q) = %q, %q, %v; want %q, %q", path, k, slug, err, want.kind, want.slug)
		}
		if got := Path(k, slug); got != path {
			t.Errorf("Path(%q, %q) = %q, want %q", k, slug, got, path)
		}
	}
	for _, path := range []string{
		"", "lessons/", "lessons/.md", "lessons/A.md", "lessons/-a.md", "lessons/a-.md", "lessons/a--b.md",
		"lessons/a_b.md", "lessons/a", "lessons/a.txt", "notes/a.md", "lessons/x/a.md", "/lessons/a.md",
		"lessons/" + strings.Repeat("a", 49) + ".md", "../lessons/a.md",
	} {
		var pe *PathError
		if _, _, err := ParsePath(path); !errors.As(err, &pe) {
			t.Errorf("ParsePath(%q) = %v, want the path refusal", path, err)
		}
	}
	for _, path := range []string{"log/2026-12-01.md", "team/ws-shop/notes.md"} {
		if _, _, err := ParsePath(path); !errors.Is(err, ErrReadOnlyFolder) {
			t.Errorf("ParsePath(%q) = %v, want the read-only refusal", path, err)
		}
	}
}

func TestMemoryStateOnWriteFailsClosed(t *testing.T) {
	t.Parallel()
	for level, want := range map[Level]State{
		LevelPerson: StateActive, LevelServer: StateActive, LevelOwn: StateActive,
		LevelTeam: StateQuarantined, LevelOutside: StateQuarantined, "": StateQuarantined, "unknown": StateQuarantined,
	} {
		if got := StateOnWrite(level); got != want {
			t.Errorf("StateOnWrite(%q) = %s, want %s", level, got, want)
		}
	}
}

func TestMemoryNeverShareable(t *testing.T) {
	t.Parallel()
	ok := Entry{Kind: KindLesson, State: StateActive, WorkspaceID: "ws-shop", Share: ShareMine}
	if err := NeverShareable(ok); err != nil {
		t.Fatalf("a scoped active lesson: %v", err)
	}
	for name, e := range map[string]Entry{
		"private":     {Kind: KindPrivate, State: StateActive, WorkspaceID: "ws-shop"},
		"touched":     {Kind: KindLesson, State: StateActive, WorkspaceID: "ws-shop", TouchedPrivate: true},
		"quarantined": {Kind: KindLesson, State: StateQuarantined, WorkspaceID: "ws-shop"},
		"person-only": {Kind: KindLesson, State: StateActive, WorkspaceID: "ws-shop", PersonOnly: true},
		"all":         {Kind: KindLesson, State: StateActive},
		"retired":     {Kind: KindLesson, State: StateRetired, WorkspaceID: "ws-shop"},
	} {
		if NeverShareable(e) == nil {
			t.Errorf("%s entry may be shared", name)
		}
	}
}
