package sshd

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/preference"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

var memoryFolderMethods = map[string]any{
	protocol.MethodMemoryExportFolder: protocol.MemoryExportParams{},
	protocol.MethodMemoryPush:         protocol.MemoryPushParams{DryRun: true},
}

func newMemoryFolderEnv(t *testing.T, memory, actions bool) *testEnv {
	t.Helper()
	return newTestEnv(t, func(c *Config) {
		db, ok := testDBOK(c.Store)
		if !ok {
			t.Fatalf("store is %T, want *store.DB", c.Store)
		}
		c.AssistantMemory, c.AssistantActions = memory, actions
		db.SetAssistantMemory(memory)
		c.Services.Preferences = preference.New(db, filepath.Join(t.TempDir(), "preference-tombstones"))
	})
}

func TestMemoryFolderRefusesConnectorSessionAndAssistant(t *testing.T) {
	t.Parallel()
	e := newMemoryFolderEnv(t, true, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: a.ID, Device: "dev-a"}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	device := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: a.ID, device: "dev-a"})
	for method, params := range memoryFolderMethods {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := connectorMethodScopes[method]; ok {
			t.Errorf("%s has connector scopes", method)
		}
		if _, perr := connector.Call(t.Context(), method, raw); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("%s from a connector = %v", method, perr)
		}
		if _, perr := e.srv.dispatch(domain.WithVia(device, "Slack"), a.ID, method, raw); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != memstore.ErrConnector.Error() {
			t.Errorf("%s relayed for a session = %v", method, perr)
		}
		for name, l := range map[string]*Local{"the Assistant": e.srv.AssistantLocal(a.ID), "an in-process caller": e.srv.Local(a.ID)} {
			if _, perr := l.Call(t.Context(), method, raw); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != memstore.ErrNoDevice.Error() {
				t.Errorf("%s from %s = %v", method, name, perr)
			}
		}
	}
}

func TestMemoryFolderNeedsADevice(t *testing.T) {
	t.Parallel()
	e := newMemoryFolderEnv(t, true, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	for method, params := range memoryFolderMethods {
		if perr := memoryCaller(t, e, a.ID, "")(method, params, nil); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != memstore.ErrNoDevice.Error() {
			t.Errorf("%s with no device = %v", method, perr)
		}
	}
	call := memoryCaller(t, e, a.ID, "dev-a")
	addEntry(t, call, "lessons/flaky-ci.md", "retry once")
	addEntry(t, call, "private/diary.md", "a private note")
	var out protocol.MemoryExportResult
	if perr := call(protocol.MethodMemoryExportFolder, protocol.MemoryExportParams{}, &out); perr != nil || len(out.Files) != 1 || out.Private || out.At == "" {
		t.Fatalf("export = %+v, %v", out, perr)
	}
	if perr := call(protocol.MethodMemoryExportFolder, protocol.MemoryExportParams{Private: true}, &out); perr != nil || len(out.Files) != 2 || !out.Private {
		t.Fatalf("export with private = %+v, %v", out, perr)
	}
	out.Files[0].Content = strings.Replace(out.Files[0].Content, "\n---\nretry once", "\n---\nretry twice", 1)
	var plan protocol.MemoryPushResult
	if perr := call(protocol.MethodMemoryPush, protocol.MemoryPushParams{Files: out.Files, DryRun: true}, &plan); perr != nil || plan.Written ||
		plan.Items[0].Outcome != protocol.MemoryPushEdit || plan.Items[1].Outcome != protocol.MemoryPushUnchanged {
		t.Fatalf("preview = %+v, %v", plan, perr)
	}
	if perr := call(protocol.MethodMemoryPush, protocol.MemoryPushParams{Files: out.Files, Plan: "stale"}, nil); perr == nil || perr.Code != protocol.CodeConflict ||
		perr.Message != "assistant.memory.push: your memory or the folder changed since the preview; preview again" {
		t.Fatalf("stale plan = %v", perr)
	}
	var written protocol.MemoryPushResult
	if perr := call(protocol.MethodMemoryPush, protocol.MemoryPushParams{Files: out.Files, Plan: plan.Plan}, &written); perr != nil || !written.Written {
		t.Fatalf("push = %+v, %v", written, perr)
	}
	v, err := e.srv.cfg.Store.MemoryVersions(t.Context(), a.ID, plan.Items[0].ID)
	if err != nil || v[0].Device != "dev-a" || v[0].SourceKind != memstore.SourceImport {
		t.Fatalf("the edit's version = %+v, %v", v, err)
	}
	many := make([]protocol.MemoryFile, protocol.MemoryPushMaxFiles+1)
	if perr := call(protocol.MethodMemoryPush, protocol.MemoryPushParams{Files: many, DryRun: true}, nil); perr == nil || perr.Code != protocol.CodeInvalidParams ||
		perr.Message != "assistant.memory.push: a push takes at most 1,050 files and 4 MiB" {
		t.Fatalf("1,051 files = %v", perr)
	}
	big := []protocol.MemoryFile{{Path: "context/big.md", Content: strings.Repeat("x", protocol.MemoryPushMaxBytes+1)}}
	if perr := call(protocol.MethodMemoryPush, protocol.MemoryPushParams{Files: big, DryRun: true}, nil); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("over 4 MiB = %v", perr)
	}
}

func TestMemoryFolderFollowsBothSwitches(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name            string
		memory, actions bool
		code            int
		message         string
	}{
		{"memory off", false, true, protocol.CodeUnavailable, memstore.ErrSwitchOff.Error()},
		{"actions off", true, false, protocol.CodeMethodNotFound, "method not found: "},
		{"both off", false, false, protocol.CodeMethodNotFound, "method not found: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newMemoryFolderEnv(t, c.memory, c.actions)
			_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
			call := memoryCaller(t, e, a.ID, "dev-a")
			for method, params := range memoryFolderMethods {
				want := c.message
				if c.code == protocol.CodeMethodNotFound {
					want += method
				}
				if perr := call(method, params, nil); perr == nil || perr.Code != c.code || perr.Message != want {
					t.Errorf("%s = %v, want %d %q", method, perr, c.code, want)
				}
			}
		})
	}
}

func TestMemoryPushIsForTheSignedInMember(t *testing.T) {
	t.Parallel()
	e := newMemoryFolderEnv(t, true, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	call := memoryCaller(t, e, a.ID, "dev-a")
	files := []protocol.MemoryFile{{Path: "context/new.md", Content: "new words"}}
	var plan protocol.MemoryPushResult
	if perr := call(protocol.MethodMemoryPush, protocol.MemoryPushParams{Files: files, DryRun: true, ExpectedMemberID: string(a.ID)}, &plan); perr != nil {
		t.Fatalf("preview as the signed-in member = %v", perr)
	}
	for name, p := range map[string]protocol.MemoryPushParams{
		"preview": {Files: files, DryRun: true, ExpectedMemberID: "mem-someone-else"},
		"write":   {Files: files, Plan: plan.Plan, ExpectedMemberID: "mem-someone-else"},
	} {
		if perr := call(protocol.MethodMemoryPush, p, nil); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != "signed in as a different member" {
			t.Errorf("%s for another member = %v", name, perr)
		}
	}
	if n, err := e.srv.cfg.Store.MemoryExportEntries(t.Context(), a.ID, true); err != nil || len(n) != 0 {
		t.Fatalf("entries after refused pushes = %d, %v", len(n), err)
	}
}

func TestMemoryUntilWithNoSessionIDIsInvalidParams(t *testing.T) {
	t.Parallel()
	e := newMemoryFolderEnv(t, true, true)
	_, a := addMember(t, e, "Member A", domain.RoleCollaborator, false)
	call := memoryCaller(t, e, a.ID, "dev-a")
	perr := call(protocol.MethodAssistantMemoryEdit, protocol.AssistantMemoryEditParams{Path: "lessons/flaky-ci.md", Body: "retry once", Until: "session_ended:not a run"}, nil)
	if perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != "until session_ended:not a run does not name a session id" {
		t.Fatalf("page edit with no session id = %v", perr)
	}
}
