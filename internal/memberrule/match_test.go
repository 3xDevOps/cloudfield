package memberrule

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func shopRun() *domain.Run {
	return &domain.Run{
		ID: "run-child", WorkspaceID: "ws-shop", MemberID: "member-a", RootRunID: "run-root",
		Branch: "cloudfield/fix", BaseBranch: "main",
		Extras: []domain.RunRepo{{WorkspaceID: "ws-billing", Branch: "cloudfield/fix", BaseBranch: "develop"}},
	}
}

func params(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func rule(p protocol.MemberRulePredicate) Rule { return Rule{Predicate: p} }

func TestMatchFacts(t *testing.T) {
	migrations := Paths{Files: []string{"db/migrations/0002.sql"}}
	sessionCalls := []string{
		protocol.MethodQuestionAnswer, protocol.MethodRunInputRespond, protocol.MethodRunInject, protocol.MethodRunKill,
		protocol.MethodRunClose, protocol.MethodRunArchive, protocol.MethodRunRelaunch, protocol.MethodRunModeSwitch,
		protocol.MethodRunPause, protocol.MethodRunResume, protocol.MethodRunRoomPost, protocol.MethodWatchCreate,
		protocol.MethodWatchUpdate,
	}
	for _, method := range sessionCalls {
		f, err := FactsFor(method, true, params(t, map[string]string{"run_id": "run-child"}), Input{Run: shopRun(), Paths: migrations})
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		for name, r := range map[string]Rule{
			"empty":       rule(protocol.MemberRulePredicate{}),
			"capability":  rule(protocol.MemberRulePredicate{Capability: f.Capability}),
			"repo":        rule(protocol.MemberRulePredicate{Repo: "ws-shop"}),
			"extra repo":  rule(protocol.MemberRulePredicate{Repo: "ws-billing"}),
			"branch":      rule(protocol.MemberRulePredicate{Branch: "cloudfield/*"}),
			"base branch": rule(protocol.MemberRulePredicate{Branch: "main"}),
			"path":        rule(protocol.MemberRulePredicate{PathGlob: []string{"**/migrations/**"}}),
			"workspace":   {Workspace: "ws-shop"},
			"tree":        {WorkID: "run-root"},
		} {
			if !Match(r, f) {
				t.Fatalf("%s: rule %s does not match %+v", method, name, f)
			}
		}
		for name, r := range map[string]Rule{
			"other repo":   rule(protocol.MemberRulePredicate{Repo: "ws-docs"}),
			"other branch": rule(protocol.MemberRulePredicate{Branch: "release/*"}),
			"other path":   rule(protocol.MemberRulePredicate{PathGlob: []string{"web/**"}}),
			"other ws":     {Workspace: "ws-docs"},
			"other tree":   {WorkID: "run-other"},
		} {
			if Match(r, f) {
				t.Fatalf("%s: rule %s matches %+v", method, name, f)
			}
		}
	}

	cases := []struct {
		name   string
		method string
		params any
		in     Input
		match  []protocol.MemberRulePredicate
		miss   []protocol.MemberRulePredicate
	}{
		{
			name: "pr create target base", method: protocol.MethodRunPRCreate,
			params: protocol.RunPRCreateParams{RunID: "run-child", Target: protocol.RunPRTarget{BaseBranch: "release/2026"}},
			in:     Input{Run: shopRun(), Paths: migrations},
			match:  []protocol.MemberRulePredicate{{Capability: "act.pr_create", Branch: "release/*"}, {Branch: "cloudfield/fix"}},
			miss:   []protocol.MemberRulePredicate{{Branch: "main"}},
		},
		{
			name: "pr create default base", method: protocol.MethodRunPRCreate,
			params: protocol.RunPRCreateParams{RunID: "run-child"},
			in:     Input{Run: shopRun(), Paths: migrations},
			match:  []protocol.MemberRulePredicate{{Branch: "main"}},
		},
		{
			name: "merge expected base", method: protocol.MethodRunPRMerge,
			params: protocol.RunPRMergeParams{RunID: "run-child", ExpectedBase: "release/2026"},
			in:     Input{Run: shopRun(), Paths: migrations},
			match:  []protocol.MemberRulePredicate{{Capability: "merge.when", Branch: "release/*"}},
			miss:   []protocol.MemberRulePredicate{{Branch: "main"}, {Capability: "act.pr_create"}},
		},
		{
			name: "launch", method: protocol.MethodRunLaunch,
			params: protocol.RunLaunchParams{WorkspaceID: "ws-shop", ExtraWorkspaceIDs: []string{"ws-billing"}, Branch: "cloudfield/spike"},
			in:     Input{LaunchBase: "main"},
			match: []protocol.MemberRulePredicate{
				{Capability: "act.launch", Repo: "ws-billing"}, {Branch: "cloudfield/spike"}, {Branch: "main"},
			},
			miss: []protocol.MemberRulePredicate{{PathGlob: []string{"**"}}, {Repo: "ws-docs"}, {Capability: "act.message"}},
		},
		{
			name: "template launch", method: protocol.MethodTemplateLaunch,
			params: protocol.TemplateLaunchParams{WorkspaceID: "ws-shop", Name: "nightly"},
			in:     Input{LaunchBase: "main"},
			match:  []protocol.MemberRulePredicate{{Capability: "act.launch", Repo: "ws-shop", Branch: "main"}},
			miss:   []protocol.MemberRulePredicate{{PathGlob: []string{"**"}}},
		},
	}
	for _, tc := range cases {
		f, err := FactsFor(tc.method, true, params(t, tc.params), tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for _, p := range tc.match {
			if !Match(rule(p), f) {
				t.Fatalf("%s: %+v does not match %+v", tc.name, p, f)
			}
		}
		for _, p := range tc.miss {
			if Match(rule(p), f) {
				t.Fatalf("%s: %+v matches %+v", tc.name, p, f)
			}
		}
	}

	f, err := FactsFor(protocol.MethodRunLaunch, true, params(t, protocol.RunLaunchParams{WorkspaceID: "ws-shop"}), Input{LaunchBase: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if Match(Rule{WorkID: "run-root"}, f) {
		t.Fatal("a launch matches a session-tree rule")
	}
	if !Match(Rule{Workspace: "ws-shop"}, f) || Match(Rule{Workspace: "ws-billing"}, f) {
		t.Fatal("a launch's workspace scope")
	}
	root := shopRun()
	root.ID, root.RootRunID = "run-root", ""
	f, _ = FactsFor(protocol.MethodRunInject, true, params(t, map[string]string{}), Input{Run: root})
	if !Match(Rule{WorkID: "run-root"}, f) {
		t.Fatal("a root session is in its own tree")
	}
	if _, err := FactsFor(protocol.MethodRunPause, false, nil, Input{Run: shopRun()}); !errors.Is(err, ErrNotGated) {
		t.Fatalf("the member's own pause: %v", err)
	}
	if f, err := FactsFor(protocol.MethodWatchCreate, true, nil, Input{Run: shopRun()}); err != nil || f.Capability != "act.message" {
		t.Fatalf("relaying watch: %+v %v", f, err)
	}
}

func TestMatchFailsClosed(t *testing.T) {
	path := rule(protocol.MemberRulePredicate{PathGlob: []string{"**/migrations/**"}})
	for name, paths := range map[string]Paths{
		"read error": {Err: errors.New("checkout /workspace: timed out")},
		"truncated":  {Files: []string{"README.md"}, Truncated: true},
	} {
		f, err := FactsFor(protocol.MethodRunInject, true, nil, Input{Run: shopRun(), Paths: paths})
		if err != nil {
			t.Fatal(err)
		}
		if !Match(path, f) {
			t.Fatalf("%s does not match", name)
		}
	}
	committed := shopRun()
	committed.LastCommit = "abc123"
	f, _ := FactsFor(protocol.MethodRunInject, true, nil, Input{Run: committed, Paths: Paths{Missing: true}})
	if !Match(path, f) {
		t.Fatal("commits without a snapshot do not match")
	}
	f, _ = FactsFor(protocol.MethodRunInject, true, nil, Input{Run: shopRun(), Paths: Paths{Missing: true}})
	if Match(path, f) {
		t.Fatal("a session with no commits and no snapshot has changed nothing")
	}
	f, _ = FactsFor(protocol.MethodRunPRMerge, true, params(t, protocol.RunPRMergeParams{RunID: "run-child"}), Input{Run: shopRun()})
	if !Match(rule(protocol.MemberRulePredicate{Branch: "release/*"}), f) {
		t.Fatal("a merge with no expected base does not match a branch rule")
	}
	if Match(Rule{Predicate: protocol.MemberRulePredicate{Repo: "ws-docs"}}, f) {
		t.Fatal("an unknown base widens the repo fact")
	}
}
