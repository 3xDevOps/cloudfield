package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// --questions sends the workspace's steer_others along, so a server
// without the setting keeps who may steer; one whose workspaces carry no
// questions field is refused before anything is sent.
func TestWorkspaceSettingsQuestionsKeepsSteerOthers(t *testing.T) {
	old := map[string]any{"workspaces": []map[string]any{{"id": "ws-1", "name": "app", "steer_others": domain.SteerOthersAdminsOnly}}}
	settings := &fakeReply{result: map[string]any{"workspace": map[string]any{"id": "ws-1", "name": "app"}}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList:     {result: old},
		protocol.MethodWorkspaceSettings: settings,
	})
	if err := workspaceSettings([]string{"--questions", "on"}); !errors.Is(err, errNoQuestionsSetting) || settings.params() != nil {
		t.Fatalf("--questions on an older server = %v, sent %s; want errNoQuestionsSetting and nothing sent", err, settings.params())
	}

	current := protocol.Workspace{ID: "ws-1", Name: "app", SteerOthers: domain.SteerOthersAdminsOnly}
	on := current
	on.Questions = true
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
	var sent protocol.WorkspaceSettingsParams
	if err := json.Unmarshal(settings.params(), &sent); err != nil || sent.SteerOthers != domain.SteerOthersAdminsOnly || sent.Questions == nil || !*sent.Questions {
		t.Fatalf("workspace.settings params = %s, %v; want steer_others kept and questions on", settings.params(), err)
	}
	if !strings.Contains(out, "questions       on") {
		t.Fatalf("output = %q, want questions on", out)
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
