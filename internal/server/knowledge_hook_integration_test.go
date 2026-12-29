//go:build integration

package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// The server as it is assembled answers a session-start hook's status
// call with the pack the session was given, while the knowledge switch is
// on.
func TestIntegrationTheHookGetsTheSessionsContextPack(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	t.Setenv("CLOUDFIELD_FAKE_AGENT", "fake-agent {task}")
	e := &coordEnv{
		rt:      newE2ERuntime(),
		image:   "e2e/fake",
		dataDir: filepath.Join(shortTempDir(t), "data"),
	}
	srv := e.seed(ctx, t, false)
	if err := srv.srv.Store().SetWorkspaceKnowledge(ctx, e.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	ctrl, client := srv.control(t, e.ada.key)
	defer func() { _ = client.Close() }()
	const pin = "Use bun in web/; never npm."
	var added protocol.MemoryAddResult
	if err := ctrl.Call(protocol.MethodMemoryAdd, protocol.MemoryAddParams{WorkspaceID: string(e.ws.ID), Kind: "convention", Text: pin, Pin: true}, &added); err != nil {
		t.Fatalf("memory.add: %v", err)
	}
	release := make(chan struct{})
	defer close(release)
	const task = "context pack for the hook"
	e.e2e(t).script(task, func(c *e2eContainer) {
		coordAgent{release: release}.run(ctx, c)
	})
	run := e.launch(t, ctrl, task, "fake")
	socket := waitCoordSocket(t, e.coordDir(run.ID))
	// The socket listens before the launch records its pack written, and
	// the server gives a pack only once it is.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var status protocol.CoordStatusResult
		err := coordtransport.Call(ctx, socket, protocol.MethodCoordHookStatus, protocol.CoordHookStatusParams{Context: true}, &status)
		if err == nil && strings.Contains(status.ContextPack, pin) && status.ContextPackError == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("coord.hook.status with context gave pack %q, error %q (%v); want the session's pack with the pinned note", status.ContextPack, status.ContextPackError, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The server as it is assembled takes a pack out of a running session's
// context file when a note it holds is removed, and when the workspace's
// knowledge switch is turned off.
func TestIntegrationAWithdrawnPackLeavesTheContextFile(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	t.Setenv("CLOUDFIELD_FAKE_AGENT", "fake-agent {task}")
	e := &coordEnv{
		rt:      newE2ERuntime(),
		image:   "e2e/fake",
		dataDir: filepath.Join(shortTempDir(t), "data"),
	}
	srv := e.seed(ctx, t, false)
	if err := srv.srv.Store().SetWorkspaceKnowledge(ctx, e.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	ctrl, client := srv.control(t, e.ada.key)
	defer func() { _ = client.Close() }()
	release := make(chan struct{})
	defer close(release)
	launch := func(t *testing.T, pin, task string) (string, string) {
		t.Helper()
		var added protocol.MemoryAddResult
		if err := ctrl.Call(protocol.MethodMemoryAdd, protocol.MemoryAddParams{WorkspaceID: string(e.ws.ID), Kind: "convention", Text: pin, Pin: true}, &added); err != nil {
			t.Fatalf("memory.add: %v", err)
		}
		e.e2e(t).script(task, func(c *e2eContainer) {
			coordAgent{release: release}.run(ctx, c)
		})
		run := e.launch(t, ctrl, task, "fake")
		file := filepath.Join(e.coordDir(run.ID), coordtransport.ContextName)
		waitFile(t, file, pin)
		return added.Item.ID, file
	}
	t.Run("note removed", func(t *testing.T) {
		const pin = "Use bun in web/; never npm."
		note, file := launch(t, pin, "pack purged")
		var removed protocol.MemoryRmResult
		if err := ctrl.Call(protocol.MethodMemoryRm, protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: note}, &removed); err != nil {
			t.Fatalf("memory.rm: %v", err)
		}
		if body, err := os.ReadFile(file); err == nil {
			t.Fatalf("context file after the note was removed %q; want it taken out", body)
		}
	})
	t.Run("switch off", func(t *testing.T) {
		const pin = "Keep migrations reversible."
		_, file := launch(t, pin, "switch turned off")
		if err := ctrl.Call(protocol.MethodWorkspaceSettings, protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), Knowledge: new(false)}, nil); err != nil {
			t.Fatalf("workspace.settings: %v", err)
		}
		if body, err := os.ReadFile(file); err == nil {
			t.Fatalf("context file after the switch-off %q; want it taken out", body)
		}
		if ws, err := srv.srv.Store().GetWorkspace(ctx, e.ws.ID); err != nil || ws.Knowledge {
			t.Fatalf("workspace after the switch-off %+v, %v; want knowledge off", ws, err)
		}
	})
}

// waitFile waits until file holds want.
func waitFile(t *testing.T, file, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		body, err := os.ReadFile(file)
		if err == nil && strings.Contains(string(body), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s holds %q (%v); want %q", file, body, err, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
