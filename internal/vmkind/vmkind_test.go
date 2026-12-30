package vmkind

import (
	"strings"
	"testing"
	"time"
)

func TestOnlyAnOpaqueNameIsASignIns(t *testing.T) {
	for name, want := range map[string]bool{
		"0123456789abcdefghijklmnopqrstuv":  true,
		"0123456789abcdefghijklmnopqrstu":   false,
		"0123456789abcdefghijklmnopqrstuvw": false,
		"0123456789ABCDEFGHIJKLMNOPQRSTUV":  false,
		"run-456789abcdefghijklmnopqrstuv":  false,
		"lgn-456789abcdefghijklmnopqrstuv":  false,
		"":                                  false,
	} {
		if IsSignIn(name) != want {
			t.Errorf("IsSignIn(%q) = %v", name, !want)
		}
	}
}

func TestWorkerSandboxNames(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	for name, want := range map[string]Kind{
		"terminal-" + id: Terminal, "assistant-" + id: Assistant,
		id: "", "run-" + id: "", "assistant-next-" + id: "", "terminal-" + id[:31]: "",
		"assistant-" + id + "0": "", "terminal-" + strings.ToUpper(id): "", "assistant-../" + id: "",
	} {
		if got, ok := WorkerSandbox(name); got != want || ok != (want != "") {
			t.Errorf("WorkerSandbox(%q) = %q, %v", name, got, ok)
		}
	}
}

func TestTableListsWhatEachKindHas(t *testing.T) {
	type has struct {
		agent, home, login, coord bool
		ladder                    Ladder
		lifetime                  time.Duration
	}
	want := map[Kind]has{
		Session:          {true, true, true, true, LadderSession, 0},
		Terminal:         {false, true, true, true, LadderOwner, 0},
		Assistant:        {true, true, true, true, LadderOwner, 0},
		AssistantNext:    {true, true, true, true, LadderOwner, 0},
		AssistantInstall: {false, false, false, false, LadderOwner, 0},
		AgentUpdate:      {false, true, false, false, LadderLifetime, 20 * time.Minute},
		SignIn:           {false, true, true, false, LadderLifetime, 35 * time.Minute},
		ImageCheck:       {false, false, false, false, LadderLifetime, 10 * time.Minute},
		Dictation:        {false, false, false, false, LadderOwner, 0},
		Bare:             {false, false, false, false, LadderLifetime, 0},
		Rescue:           {false, false, false, false, LadderLifetime, 10 * time.Minute},
	}
	all := All()
	if len(all) != len(want) {
		t.Fatalf("the table has %d rows, want %d", len(all), len(want))
	}
	for _, e := range all {
		w, ok := want[e.Kind]
		if !ok {
			t.Errorf("the table lists %q, which this test does not", e.Kind)
			continue
		}
		if got := (has{e.Agent, e.Home, e.Login, e.CoordSocket, e.Ladder, e.Lifetime}); got != w {
			t.Errorf("%s: %+v, want %+v", e.Kind, got, w)
		}
		if got, ok := Of(e.Kind); !ok || got != e {
			t.Errorf("Of(%q) = %+v, %v", e.Kind, got, ok)
		}
	}
}

func TestAKindTheTableDoesNotListHasNothing(t *testing.T) {
	for _, kind := range []Kind{"", "sesion", "Session"} {
		if e, ok := Of(kind); ok || e != (Entry{}) {
			t.Errorf("Of(%q) = %+v, %v", kind, e, ok)
		}
	}
}

func TestByCreationKey(t *testing.T) {
	for key, want := range map[string]struct {
		kind Kind
		name string
	}{
		"terminal:m1":              {Terminal, "terminal-m1"},
		"assistant:m1":             {Assistant, "assistant-m1"},
		"assistant-install:m1":     {AssistantInstall, "assistant-install-m1"},
		"assistant-next:m1":        {AssistantNext, "assistant-next-m1"},
		"harness-update-m1-claude": {AgentUpdate, "harness-update-m1-claude"},
		"login-signin-lgn-a":       {SignIn, "login-signin-lgn-a"},
		"run-a":                    {},
		"":                         {},
		"check-0a":                 {},
		"dictation-m1":             {},
		"bare-tlocal-a":            {},
	} {
		e, name, ok := ByCreationKey(key)
		if e.Kind != want.kind || name != want.name || ok != (want.kind != "") {
			t.Errorf("ByCreationKey(%q) = %q, %q, %v, want %q, %q", key, e.Kind, name, ok, want.kind, want.name)
		}
	}
}

func TestNoPrefixStartsAnother(t *testing.T) {
	for _, a := range All() {
		for _, b := range All() {
			if a.Kind == b.Kind {
				continue
			}
			if a.CreationPrefix != "" && strings.HasPrefix(b.CreationPrefix, a.CreationPrefix) {
				t.Errorf("%s's creation prefix %q starts %s's %q", a.Kind, a.CreationPrefix, b.Kind, b.CreationPrefix)
			}
		}
	}
}
