package main

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// --questions never sends steer_others, so the policy the server holds when
// the write lands stays, even one another admin set after this command
// read the list; a server whose workspaces carry no questions field, which
// would read the missing steer_others as "everyone", is refused before
// anything is sent.
func TestWorkspaceSettingsQuestionsKeepsSteerOthers(t *testing.T) {
	old := map[string]any{"workspaces": []map[string]any{{"id": "ws-1", "name": "app", "steer_others": domain.SteerOthersAdminsOnly}}}
	settings := &fakeReply{result: map[string]any{"workspace": map[string]any{"id": "ws-1", "name": "app"}}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList:     {result: old},
		protocol.MethodWorkspaceSettings: settings,
	})
	if err := workspaceSettings([]string{"--questions", "on"}); !errors.Is(err, errNoQuestionsSetting) || settings.params() != nil ||
		!strings.HasSuffix(err.Error(), "; update the server with cloudfield server update") {
		t.Fatalf("--questions on an older server = %v, sent %s; want errNoQuestionsSetting naming cloudfield server update for the super admin, and nothing sent", err, settings.params())
	}

	// The list still says everyone; another admin has since set admins-only.
	current := protocol.Workspace{ID: "ws-1", Name: "app"}
	on := current
	on.Questions, on.SteerOthers = true, domain.SteerOthersAdminsOnly
	settings = &fakeReply{result: protocol.WorkspaceSettingsResult{Workspace: on}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList:        {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{current}}},
		protocol.MethodWorkspaceSettings:    settings,
		protocol.MethodWorkspaceChildLimits: {result: protocol.ChildLimits{MaxLive: 4}},
	})
	out, err := captureStdout(t, func() error { return workspaceSettings([]string{"--questions", "on"}) })
	if err != nil {
		t.Fatal(err)
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(settings.params(), &sent); err != nil || sent["steer_others"] != nil || string(sent["questions"]) != "true" {
		t.Fatalf("workspace.settings params = %s, %v; want questions on and no steer_others", settings.params(), err)
	}
	if !strings.Contains(out, "questions       on") || !strings.Contains(out, "admins-only") {
		t.Fatalf("output = %q, want questions on and the server's admins-only", out)
	}
}

// --message-others everyone sends the permissive policy as an explicit
// empty steer_others, which the server tells from a missing key.
func TestWorkspaceSettingsEveryoneSendsSteerOthers(t *testing.T) {
	ws := protocol.Workspace{ID: "ws-1", Name: "app", SteerOthers: domain.SteerOthersAdminsOnly}
	settings := &fakeReply{result: protocol.WorkspaceSettingsResult{Workspace: protocol.Workspace{ID: "ws-1", Name: "app"}}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList:        {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{ws}}},
		protocol.MethodWorkspaceSettings:    settings,
		protocol.MethodWorkspaceChildLimits: {result: protocol.ChildLimits{MaxLive: 4}},
	})
	if _, err := captureStdout(t, func() error { return workspaceSettings([]string{"--message-others", "everyone"}) }); err != nil {
		t.Fatal(err)
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(settings.params(), &sent); err != nil || string(sent["steer_others"]) != `""` {
		t.Fatalf("workspace.settings params = %s, %v; want steer_others \"\"", settings.params(), err)
	}
}

// --branch-prefix sends branch_prefix, "" included, and no steer_others;
// the settings show the prefix; a refusal is the server's own words; a
// server without the setting is refused before anything is sent.
func TestWorkspaceSettingsBranchPrefix(t *testing.T) {
	prefix := func(p string) *string { return &p }
	for _, tc := range []struct {
		arg, line string
	}{
		{"team/", "branch prefix   team/ (new sessions' branches are named team/<name>)"},
		{"", "branch prefix   none (new sessions' branches are named <name>, with no prefix)"},
	} {
		current := protocol.Workspace{ID: "ws-1", Name: "app", BranchPrefix: prefix("cloudfield/")}
		set := current
		set.BranchPrefix = prefix(tc.arg)
		settings := &fakeReply{result: protocol.WorkspaceSettingsResult{Workspace: set}}
		fakeLinkedServer(t, map[string]*fakeReply{
			protocol.MethodWorkspaceList:        {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{current}}},
			protocol.MethodWorkspaceSettings:    settings,
			protocol.MethodWorkspaceChildLimits: {result: protocol.ChildLimits{MaxLive: 4}},
		})
		out, err := captureStdout(t, func() error { return workspaceSettings([]string{"--branch-prefix", tc.arg}) })
		if err != nil {
			t.Fatal(err)
		}
		var sent map[string]json.RawMessage
		if err := json.Unmarshal(settings.params(), &sent); err != nil || sent["steer_others"] != nil || string(sent["branch_prefix"]) != strconv.Quote(tc.arg) {
			t.Fatalf("--branch-prefix %q sent %s, %v; want branch_prefix %q and no steer_others", tc.arg, settings.params(), err, tc.arg)
		}
		if !strings.Contains(out, tc.line+"\n") {
			t.Fatalf("output = %q, want line %q", out, tc.line)
		}
	}

	shown := protocol.Workspace{ID: "ws-1", Name: "app", BranchPrefix: prefix("cloudfield/")}
	settings := &fakeReply{result: protocol.WorkspaceSettingsResult{Workspace: shown}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList:        {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{shown}}},
		protocol.MethodWorkspaceSettings:    settings,
		protocol.MethodWorkspaceChildLimits: {result: protocol.ChildLimits{MaxLive: 4}},
	})
	out, err := captureStdout(t, func() error { return workspaceSettings(nil) })
	if err != nil || settings.params() != nil || !strings.Contains(out, "branch prefix   cloudfield/ (new sessions' branches are named cloudfield/<name>)\n") {
		t.Fatalf("workspace settings = %q, %v, sent %s; want the cloudfield/ line and nothing sent", out, err, settings.params())
	}

	refusal := `invalid session branch prefix "team": it must end in / or -`
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList:     {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{shown}}},
		protocol.MethodWorkspaceSettings: {err: &protocol.Error{Code: protocol.CodeInvalidParams, Message: refusal}},
	})
	if err := workspaceSettings([]string{"--branch-prefix", "team"}); err == nil || !strings.Contains(err.Error(), refusal) {
		t.Fatalf("refused --branch-prefix = %v, want the server's %q", err, refusal)
	}

	settings = &fakeReply{result: map[string]any{"workspace": map[string]any{"id": "ws-1", "name": "app"}}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList:     {result: map[string]any{"workspaces": []map[string]any{{"id": "ws-1", "name": "app"}}}},
		protocol.MethodWorkspaceSettings: settings,
	})
	if err := workspaceSettings([]string{"--branch-prefix", "team/"}); !errors.Is(err, errNoBranchPrefixSetting) || settings.params() != nil {
		t.Fatalf("--branch-prefix on an older server = %v, sent %s; want errNoBranchPrefixSetting and nothing sent", err, settings.params())
	}
}

func TestParseMessageOthers(t *testing.T) {
	for in, want := range map[string]string{
		"":                           "",
		"everyone":                   "",
		"admins-only":                domain.SteerOthersAdminsOnly,
		domain.SteerOthersAdminsOnly: domain.SteerOthersAdminsOnly,
	} {
		got, err := parseMessageOthers(in)
		if err != nil || got != want {
			t.Errorf("parseMessageOthers(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	if _, err := parseMessageOthers("nobody"); err == nil {
		t.Error("parseMessageOthers(nobody) accepted an undefined policy")
	}
}

// Every wire value reads back as a spelling the flag accepts, so the
// output of `workspace settings` can be typed straight back in.
func TestDescribeMessageOthersRoundTrips(t *testing.T) {
	for _, wire := range []string{"", domain.SteerOthersAdminsOnly} {
		desc := describeMessageOthers(wire)
		word := desc[:len(desc)-len(" (")-len(desc[strings.Index(desc, " (")+2:])]
		if got, err := parseMessageOthers(word); err != nil || got != wire {
			t.Errorf("describe(%q) = %q; parse(%q) = (%q, %v), want %q", wire, desc, word, got, err, wire)
		}
	}
}
