package setup

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/memberrule"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestChipPredicatesValidate: every enforced chip's globs are a valid rule
// predicate and match the files the chip names; a judged chip has none.
func TestChipPredicatesValidate(t *testing.T) {
	t.Parallel()
	hits := map[string][]string{
		"migrations":   {"internal/store/migrations/0001_init.sql", "db/migrations/2026/x.sql"},
		"dependencies": {"go.mod", "web/package.json", "web/bun.lock", "api/requirements-dev.txt", "svc/Cargo.toml", "pyproject.toml"},
		"ci":           {".github/workflows/ci.yml", ".gitlab-ci.yml", ".circleci/config.yml", "Jenkinsfile"},
	}
	misses := []string{"README.md", "internal/store/store.go", "docs/ci.md"}
	for _, c := range Chips {
		if c.ID == "public_api" {
			if len(c.Globs) != 0 {
				t.Errorf("public_api globs = %v, want none: it is judged", c.Globs)
			}
			continue
		}
		for _, g := range c.Globs {
			if !doublestar.ValidatePattern(g) {
				t.Errorf("chip %s: glob %q does not parse", c.ID, g)
			}
		}
		if err := memberrule.Validate(protocol.MemberRulePredicate{PathGlob: c.Globs}); err != nil {
			t.Errorf("chip %s: not a rule predicate: %v", c.ID, err)
		}
		match := func(p string) bool {
			return slices.ContainsFunc(c.Globs, func(g string) bool { ok, _ := doublestar.Match(g, p); return ok })
		}
		for _, p := range hits[c.ID] {
			if !match(p) {
				t.Errorf("chip %s does not match %s", c.ID, p)
			}
		}
		for _, p := range misses {
			if match(p) {
				t.Errorf("chip %s matches %s", c.ID, p)
			}
		}
	}
}

// TestOpeningLinesFollowSteps: the form describes only the steps switched
// on, and a step this release does not know adds nothing.
func TestOpeningLinesFollowSteps(t *testing.T) {
	t.Parallel()
	one := Build(Facts{Steps: []int{1}})
	if len(one.Opening) != 1 || !strings.HasPrefix(one.Opening[0], "I answer your sessions' routine questions") {
		t.Fatalf("opening with step 1 = %q", one.Opening)
	}
	if later := Build(Facts{Steps: []int{1, 2}}); !slices.Equal(later.Opening, one.Opening) || !slices.Equal(later.Steps, []int{1, 2}) {
		t.Fatalf("opening with an unknown step 2 = %q, steps %v; want step 1's lines alone", later.Opening, later.Steps)
	}
	if off := Build(Facts{}); len(off.Opening) != 0 {
		t.Fatalf("opening with no step = %q, want none", off.Opening)
	}
	q := one.Questions[0]
	if q.ID != "q2" || q.Options[0].ID != LevelCarry || q.Options[0].Tag != "Default" || len(q.Options) != 4 {
		t.Fatalf("q2 = %+v; want carry first, tagged Default", q)
	}
}

// TestFormDigestChangesWithCap: a cap set while the form is open changes
// its digest, and a cap below an option in every workspace disables it.
func TestFormDigestChangesWithCap(t *testing.T) {
	t.Parallel()
	free := Build(Facts{Steps: []int{1}, Workspaces: 2})
	if free.Digest == "" || free.Digest != Build(Facts{Steps: []int{1}, Workspaces: 2}).Digest {
		t.Fatal("digest is not stable for the same facts")
	}
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	one := WorkspaceCap{Workspace: "web", Level: LevelRoutine, By: "Mara", At: at, Admins: []string{"Mara"}}
	capped := Build(Facts{Steps: []int{1}, Workspaces: 2, Caps: []WorkspaceCap{one}})
	if capped.Digest == free.Digest {
		t.Fatal("digest unchanged by a cap")
	}
	if Disabled(capped, LevelCarry) {
		t.Fatal("carry disabled by a cap in one of two workspaces")
	}
	carry := capped.Questions[0].Options[0]
	if carry.Cap == nil || carry.Cap.Reason != "Your team allows up to Answer the routine in web; I work at that there." {
		t.Fatalf("carry cap = %+v", carry.Cap)
	}
	two := WorkspaceCap{Workspace: "api", Level: LevelAsk, By: "Jon", At: at, Admins: []string{"Jon", "Mara"}}
	every := Build(Facts{Steps: []int{1}, Workspaces: 2, Caps: []WorkspaceCap{one, two}})
	if !Disabled(every, LevelCarry) || !Disabled(every, LevelMoving) || Disabled(every, LevelAsk) {
		t.Fatal("want carry and moving disabled by caps in both workspaces, ask open")
	}
	for i, want := range []string{"Team limit: Answer the routine", "Team limit: Answer the routine", "", ""} {
		if o := every.Questions[0].Options[i]; o.Tag != want {
			t.Fatalf("option %s tag = %q, want %q", o.ID, o.Tag, want)
		}
	}
	c := every.Questions[0].Options[0].Cap
	if !slices.Equal(c.Admins, []string{"Mara", "Jon"}) || !slices.Equal(c.Workspaces, []string{"web", "api"}) ||
		c.Request != "Please let Assistants work at Carry it end to end in web and api (workspace settings → Assistants)." {
		t.Fatalf("cap = %+v", c)
	}
	if want := "Your team allows up to Answer the routine in web (set by Mara, 1 Dec 2026); up to Ask me everything in api (set by Jon, 1 Dec 2026)."; c.Reason != want {
		t.Fatalf("reason = %q, want %q", c.Reason, want)
	}
}

// TestCapWordingStaysBounded: a large team capped everywhere names a few
// workspaces and admins, so the stored wording fits its column.
func TestCapWordingStaysBounded(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var caps []WorkspaceCap
	for i := range 50 {
		name := fmt.Sprintf("%s-%02d", strings.Repeat("w", 200), i)
		caps = append(caps, WorkspaceCap{Workspace: name, Level: LevelAsk, By: strings.Repeat("a", 200) + fmt.Sprint(i), At: at.Add(time.Duration(i) * time.Hour),
			Admins: []string{strings.Repeat("b", 200) + fmt.Sprint(i)}})
	}
	f := Build(Facts{Steps: []int{1}, Workspaces: 50, Caps: caps})
	if !Disabled(f, LevelRoutine) {
		t.Fatal("routine open under a cap at ask everywhere")
	}
	if n := len(Wording(f)); n > 8192 {
		t.Fatalf("wording is %d bytes, over the 8192 the record holds", n)
	}
	c := f.Questions[0].Options[0].Cap
	if len(c.Workspaces) != 4 || c.Workspaces[3] != "47 more" || len(c.Admins) != 4 || !strings.Contains(c.Reason, "less in 47 more workspaces") {
		t.Fatalf("cap = %+v", c)
	}
}

// TestNoStepRegisteredInC1: nothing registers a later step yet, so a
// save accepts step 1 alone.
func TestNoStepRegisteredInC1(t *testing.T) {
	t.Parallel()
	if got := Registered(); len(got) != 0 {
		t.Fatalf("registered steps = %+v, want none", got)
	}
}

// TestSetupAcceptsOnlyStepsOn: a save with step 1 on passes StepsOn and
// Accept of [1]; a step not switched on is in neither.
func TestSetupAcceptsOnlyStepsOn(t *testing.T) {
	t.Parallel()
	l := Level(LevelCarry, 3, []int{1}, "setup", "setup:v1:q2")
	if !slices.Equal(l.StepsOn, []int{1}) || !slices.Equal(l.Accept, []int{1}) || l.BaseVersion != 3 {
		t.Fatalf("level = %+v", l)
	}
}

// genericSecret is the gitleaks generic-api-key sample internal/secretscan
// tests with.
const genericSecret = "QmFzZTY0c2VjcmV0LWNsb3VkZmllbGQtdGVzdC00Mg=="

// TestSetupRulesRefuseUnknownAndSecrets: the third question's answers
// are checked before anything is written.
func TestSetupRulesRefuseUnknownAndSecrets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		a    protocol.SetupAnswers
		want string
	}{
		{"unknown level", protocol.SetupAnswers{Level: "all"}, "unknown option all for question q2"},
		{"unknown chip", protocol.SetupAnswers{Level: LevelAsk, Chips: []string{"docs"}}, "unknown option docs for question q3"},
		{"long line", protocol.SetupAnswers{Level: LevelAsk, Typed: strings.Repeat("a", TypedMax+1)}, "1 to 500 characters"},
		{"secret", protocol.SetupAnswers{Level: LevelAsk, Typed: "api_key = " + genericSecret}, "looks like a secret"},
	} {
		if _, err := Rules(tc.a); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
	rules, err := Rules(protocol.SetupAnswers{Level: LevelCarry, Chips: []string{"ci", "public_api", "ci"}, Typed: " ask before renaming flags "})
	if err != nil || len(rules) != 3 || rules[0].Key != "ci" || len(rules[0].PathGlobs) == 0 || len(rules[1].PathGlobs) != 0 ||
		rules[2].Key != TypedKey || rules[2].Words != "ask before renaming flags" || rules[2].SourceRef != "setup:v1:q3:typed" {
		t.Fatalf("rules = %+v, %v", rules, err)
	}
}

// TestOrdinaryLine: the line names the agent and the reason in its words,
// with the detail beside it; a failed check says so with its error.
func TestOrdinaryLine(t *testing.T) {
	t.Parallel()
	l := OrdinaryLine("claude", "Claude Code", reason.HomeLinks, "File: ~/.claude/.credentials.json", nil)
	if l.Reason != "home_links" ||
		l.Line != "Sessions with Claude Code start as ordinary sessions, with your GitHub login: a login file of its agent is a link." ||
		l.Detail != "File: ~/.claude/.credentials.json" {
		t.Fatalf("line = %+v", l)
	}
	l = OrdinaryLine("codex", "Codex", "", "", errors.New("read ~/.codex/auth.json: file too large"))
	if l.Reason != "" || l.Line != "Could not check whether sessions with Codex start as carried sessions: read ~/.codex/auth.json: file too large" {
		t.Fatalf("line = %+v", l)
	}
}

// TestRulesRefuseAChipWithABadGlob: a chip whose paths are not a valid rule
// predicate refuses the answers, so the save writes nothing. It swaps the
// chips, so it does not run in parallel.
func TestRulesRefuseAChipWithABadGlob(t *testing.T) {
	saved := Chips
	t.Cleanup(func() { Chips = saved })
	Chips = append(slices.Clone(saved), Chip{ID: "bad", Label: "Bad", Words: "Ask me first about bad paths", Globs: []string{"/etc/**"}})
	_, err := Rules(protocol.SetupAnswers{Level: LevelCarry, Chips: []string{"ci", "bad"}})
	if err == nil || !strings.Contains(err.Error(), "chip bad") || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("rules with a bad glob = %v; want refused naming the chip", err)
	}
}
