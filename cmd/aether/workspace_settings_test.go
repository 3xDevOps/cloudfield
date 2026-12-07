package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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
