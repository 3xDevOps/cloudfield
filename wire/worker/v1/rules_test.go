package workerv1

import (
	"strings"
	"testing"
)

const testImage = "registry.example/tools/base@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestCheckSpec(t *testing.T) {
	good := func() *VMSpec {
		return &VMSpec{Kind: Kind_KIND_BARE, Image: testImage, CpuMillis: 500, MemoryBytes: 1 << 29, LifetimeSeconds: 60}
	}
	if err := CheckSpec(good()); err != nil {
		t.Fatalf("a whole spec is refused: %v", err)
	}
	for name, edit := range map[string]func(*VMSpec){
		"a tag":                  func(s *VMSpec) { s.Image = "registry.example/tools/base:1.2" },
		"a tag and a digest cut": func(s *VMSpec) { s.Image = testImage[:len(testImage)-1] },
		"an upper-case digest":   func(s *VMSpec) { s.Image = strings.ToUpper(testImage) },
		"no kind":                func(s *VMSpec) { s.Kind = Kind_KIND_UNSPECIFIED },
		"no cpu":                 func(s *VMSpec) { s.CpuMillis = 0 },
		"negative memory":        func(s *VMSpec) { s.MemoryBytes = -1 },
		"no lifetime":            func(s *VMSpec) { s.LifetimeSeconds = 0 },
		"a lifetime too long":    func(s *VMSpec) { s.LifetimeSeconds = MaxLifetimeSeconds + 1 },
	} {
		s := good()
		edit(s)
		if CheckSpec(s) == nil {
			t.Errorf("a spec with %s is accepted", name)
		}
	}
	if CheckSpec(nil) == nil {
		t.Error("no spec is accepted")
	}
}

func TestCheckIDTeamAndVersion(t *testing.T) {
	for id, ok := range map[string]bool{"a": true, "job7": true, strings.Repeat("z", 32): true, "": false, "Job": false, "a-b": false, "a/b": false, strings.Repeat("z", 33): false} {
		if (CheckID(id) == nil) != ok {
			t.Errorf("CheckID(%q) accepted: %v, want %v", id, !ok, ok)
		}
	}
	for team, ok := range map[string]bool{TeamLocal: true, "tabcdefgh2347": true, "t1": false, "tabcdefgh2341": false, "tabcdefgh23456": false, "t": false, "local": false, "tlocal2": false, "Tabcdefgh2347": false} {
		if (CheckTeam(team) == nil) != ok {
			t.Errorf("CheckTeam(%q) accepted: %v, want %v", team, !ok, ok)
		}
	}
	for _, c := range []struct {
		version, min uint32
		ok           bool
	}{{1, 1, true}, {2, 1, true}, {2, 2, false}, {0, 0, false}} {
		if (Compatible(c.version, c.min) == nil) != c.ok {
			t.Errorf("Compatible(%d, %d) accepted: %v, want %v", c.version, c.min, !c.ok, c.ok)
		}
	}
}

func TestCheckStart(t *testing.T) {
	for name, c := range map[string]struct {
		req *StartRequest
		ok  bool
	}{
		"a program":       {&StartRequest{Argv: []string{"/bin/true"}}, true},
		"a user and dir":  {&StartRequest{Argv: []string{"true"}, Dir: "/tmp", User: "1000:1000"}, true},
		"no argv":         {&StartRequest{}, false},
		"an empty argv 0": {&StartRequest{Argv: []string{""}}, false},
		"a relative dir":  {&StartRequest{Argv: []string{"true"}, Dir: "tmp"}, false},
		"a user name":     {&StartRequest{Argv: []string{"true"}, User: "root"}, false},
		"a uid alone":     {&StartRequest{Argv: []string{"true"}, User: "0"}, false},
		"too many bytes":  {&StartRequest{Argv: []string{"true", strings.Repeat("x", MaxArgBytes)}}, false},
	} {
		if (CheckStart(c.req) == nil) != c.ok {
			t.Errorf("a start with %s accepted: %v, want %v", name, !c.ok, c.ok)
		}
	}
}
