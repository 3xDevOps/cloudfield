package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// grant set writes on the version grant show read and prints the version
// the server wrote; ceiling --set does the same for the ceiling; a refusal
// shows the server's message.
func TestGrantCommands(t *testing.T) {
	list := &fakeReply{result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws-1", Name: "app"}}}}
	current := protocol.Grant{ID: "grant-1", WorkspaceID: "ws-1", Version: 2, Capabilities: []string{"observe"}}
	set := &fakeReply{result: protocol.GrantResult{Grant: protocol.Grant{ID: "grant-1", WorkspaceID: "ws-1", Version: 3,
		Capabilities: []string{"answer.questions", "observe"}}}}
	ceilingSet := &fakeReply{result: protocol.CeilingResult{Ceiling: protocol.GrantCeiling{WorkspaceID: "ws-1", Version: 1, Capabilities: []string{"observe"}}}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList: list,
		protocol.MethodGrantGet: {result: protocol.GrantGetResult{Grant: &current,
			Ceiling: protocol.GrantCeiling{WorkspaceID: "ws-1", Capabilities: []string{"answer.questions", "observe"}}}},
		protocol.MethodGrantSet:    set,
		protocol.MethodGrantRevoke: {result: protocol.GrantResult{Grant: protocol.Grant{ID: "grant-1", WorkspaceID: "ws-1", Version: 4, Revoked: true}}},
		protocol.MethodCeilingGet:  {result: protocol.CeilingResult{Ceiling: protocol.GrantCeiling{WorkspaceID: "ws-1", Capabilities: []string{"observe"}}}},
		protocol.MethodCeilingSet:  ceilingSet,
		protocol.MethodDelegatePause: {result: protocol.DelegatePauseResult{Pause: protocol.DelegatePause{
			PausedAt: time.Date(2026, 12, 5, 3, 20, 0, 0, time.UTC), Via: "cli"}}},
		protocol.MethodDelegateResume: {result: protocol.DelegateResumeResult{Resumed: true}},
	})

	out, err := captureStdout(t, func() error { return runGrant([]string{"show"}) })
	if err != nil || !strings.Contains(out, "grant      v2 observe") || !strings.Contains(out, "ceiling    v0 (default) answer.questions, observe") ||
		!strings.Contains(out, "my pause   off") {
		t.Fatalf("grant show = %q, %v", out, err)
	}

	out, err = captureStdout(t, func() error {
		return runGrant([]string{"set", "--workspace", "app", "--allow", "observe, answer.questions", "--expires", "72h"})
	})
	if err != nil || out != "grant in ws-1: v3 answer.questions, observe\n" {
		t.Fatalf("grant set = %q, %v", out, err)
	}
	var sent protocol.GrantSetParams
	if jerr := json.Unmarshal(set.params(), &sent); jerr != nil || sent.WorkspaceID != "ws-1" || sent.BaseVersion != 2 ||
		strings.Join(sent.Capabilities, ",") != "observe,answer.questions" || sent.ExpiresAt == nil ||
		time.Until(*sent.ExpiresAt) < 71*time.Hour {
		t.Fatalf("grant.set params = %s, %v", set.params(), jerr)
	}
	set.mu.Lock()
	set.err = &protocol.Error{Code: protocol.CodeConflict, Message: "store: set grant: store: conflict: the grant is at version 3, not 2"}
	set.mu.Unlock()
	if err = runGrant([]string{"set", "--workspace", "app", "--allow", "observe"}); err == nil || !strings.Contains(err.Error(), "the grant is at version 3, not 2") {
		t.Fatalf("grant set on a stale version = %v, want the server's message", err)
	}

	out, err = captureStdout(t, func() error { return runGrant([]string{"revoke", "--workspace", "app"}) })
	if err != nil || out != "grant in ws-1: v4 revoked\n" {
		t.Fatalf("grant revoke = %q, %v", out, err)
	}

	out, err = captureStdout(t, func() error { return runGrant([]string{"ceiling", "--set", "observe"}) })
	var ceiling protocol.CeilingSetParams
	if err != nil || out != "ceiling in ws-1: v1 observe\n" || json.Unmarshal(ceilingSet.params(), &ceiling) != nil || ceiling.BaseVersion != 0 {
		t.Fatalf("grant ceiling --set = %q, %v, sent %s", out, err, ceilingSet.params())
	}

	out, err = captureStdout(t, func() error { return runGrant([]string{"pause"}) })
	if err != nil || !strings.HasPrefix(out, "paused since ") {
		t.Fatalf("grant pause = %q, %v", out, err)
	}
	out, err = captureStdout(t, func() error { return runGrant([]string{"resume"}) })
	if err != nil || out != "resumed: your grants apply again\n" {
		t.Fatalf("grant resume = %q, %v", out, err)
	}
}

// grant show prints the level and the workspace's Pause; ceiling --level
// caps at a level; pause and resume take a workspace or the server.
func TestGrantLevelAndScopeCommands(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 2, 0, 0, time.Local)
	list := &fakeReply{result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws-1", Name: "shop"}}}}
	current := protocol.Grant{ID: "grant-1", WorkspaceID: "ws-1", Version: 3, Capabilities: []string{"observe"}, Level: "carry", LevelVersion: 3}
	capped := protocol.GrantCeiling{WorkspaceID: "ws-1", Version: 4, Level: "answer_routine", WrittenBy: "mem-ada", UpdatedAt: at,
		Capabilities: []string{"answer.permissions", "answer.questions", "observe"}}
	pause := protocol.DelegateScopePause{WorkspaceID: "ws-1", PausedAt: at, PausedBy: "mem-ada", Via: "dashboard"}
	server := protocol.DelegateScopePause{Server: true, PausedAt: at, PausedBy: "mem-root", Via: "cli"}
	ceilingSet := &fakeReply{result: protocol.CeilingResult{Ceiling: capped}}
	scopePause := &fakeReply{result: protocol.DelegateScopePauseResult{Pause: pause}}
	scopeResume := &fakeReply{result: protocol.DelegateResumeResult{Resumed: true}}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList: list,
		protocol.MethodGrantGet:      {result: protocol.GrantGetResult{Grant: &current, Ceiling: capped}},
		protocol.MethodAssistantLevelGet: {result: protocol.AssistantLevelGetResult{
			Level:      &protocol.AssistantLevel{Level: "carry", Version: 3},
			Workspaces: []protocol.AssistantLevelWorkspace{{WorkspaceID: "ws-1", Effective: "answer_routine"}},
			Changes:    []protocol.AssistantLevelChange{{Version: 3, SourceRef: "setup:v1:q2", At: at}}}},
		protocol.MethodCeilingGet:          {result: protocol.CeilingResult{Ceiling: capped, Pause: &pause, ServerPause: &server}},
		protocol.MethodCeilingSet:          ceilingSet,
		protocol.MethodDelegateScopePause:  scopePause,
		protocol.MethodDelegateScopeResume: scopeResume,
	})

	out, err := captureStdout(t, func() error { return runGrant([]string{"show"}) })
	for _, want := range []string{
		"level      carry (v3, setup 2026-12-20) effective answer_routine (capped)\n",
		"ceiling    v4 answer_routine (by mem-ada 2026-12-20) answer.permissions, answer.questions, observe\n",
		"paused     workspace ws-1 since 2026-12-20 10:02 by mem-ada via dashboard\n",
		"paused     server since 2026-12-20 10:02 by mem-root via cli\n",
		"my pause   off\n",
	} {
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("grant show = %q, %v; want %q", out, err, want)
		}
	}

	if _, err = captureStdout(t, func() error { return runGrant([]string{"ceiling", "--workspace", "shop", "--level", "answer_routine"}) }); err != nil {
		t.Fatal(err)
	}
	var ceiling protocol.CeilingSetParams
	if json.Unmarshal(ceilingSet.params(), &ceiling) != nil || ceiling.Level != "answer_routine" || ceiling.Capabilities != nil || ceiling.BaseVersion != 4 {
		t.Fatalf("ceiling.set params = %s", ceilingSet.params())
	}
	if err = runGrant([]string{"ceiling", "--level", "carry", "--set", "observe"}); err == nil {
		t.Fatal("grant ceiling took --set and --level")
	}

	out, err = captureStdout(t, func() error { return runGrant([]string{"pause", "--workspace", "shop"}) })
	var scope protocol.DelegateScopeParams
	if err != nil || !strings.HasPrefix(out, "paused workspace ws-1 since ") || json.Unmarshal(scopePause.params(), &scope) != nil ||
		scope.WorkspaceID != "ws-1" || scope.Server {
		t.Fatalf("grant pause --workspace = %q, %v, sent %s", out, err, scopePause.params())
	}
	out, err = captureStdout(t, func() error { return runGrant([]string{"resume", "--server"}) })
	if err != nil || out != "resumed: the Assistants' grants apply again\n" || json.Unmarshal(scopeResume.params(), &scope) != nil || !scope.Server {
		t.Fatalf("grant resume --server = %q, %v, sent %s", out, err, scopeResume.params())
	}
	if err = runGrant([]string{"pause", "--workspace", "shop", "--server"}); err == nil {
		t.Fatal("grant pause took --workspace and --server")
	}
	for _, verb := range []string{"pause", "resume"} {
		if err = runGrant([]string{verb, "--workspace", ""}); err == nil || !strings.Contains(err.Error(), "usage: ") {
			t.Fatalf("grant %s --workspace with an empty name = %v; want the usage, with nothing sent", verb, err)
		}
	}
}

// TestGrantShowWithCarryingOff: where the server refuses the level as
// unavailable, grant show prints that refusal on the level line and goes on.
func TestGrantShowWithCarryingOff(t *testing.T) {
	off := "assistant.level.get: carrying is not switched on on this server (assistant-carry-answers)"
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList: {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws-1", Name: "shop"}}}},
		protocol.MethodGrantGet: {result: protocol.GrantGetResult{Grant: &protocol.Grant{ID: "grant-1", WorkspaceID: "ws-1", Version: 3,
			Capabilities: []string{"observe"}, Level: "carry", LevelVersion: 3}}},
		protocol.MethodAssistantLevelGet: {err: &protocol.Error{Code: protocol.CodeUnavailable, Message: off}},
		protocol.MethodCeilingGet:        {result: protocol.CeilingResult{}},
	})
	out, err := captureStdout(t, func() error { return runGrant([]string{"show"}) })
	for _, want := range []string{"level      " + off + "\n", "my pause   off\n"} {
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("grant show = %q, %v; want %q", out, err, want)
		}
	}
}

func TestDescribeLevelNamesAGrantSetByCapabilities(t *testing.T) {
	l := protocol.AssistantLevelGetResult{Level: &protocol.AssistantLevel{Level: "carry", Version: 2},
		Workspaces: []protocol.AssistantLevelWorkspace{{WorkspaceID: "ws-1", Effective: "capabilities"}, {WorkspaceID: "ws-2", Effective: "carry"}}}
	if got := describeLevel(l, "ws-1"); got != "carry (v2); the grant here is set by capabilities" {
		t.Fatalf("describeLevel ws-1 = %q", got)
	}
	if got := describeLevel(l, "ws-2"); got != "carry (v2) effective carry" {
		t.Fatalf("describeLevel ws-2 = %q", got)
	}
}
