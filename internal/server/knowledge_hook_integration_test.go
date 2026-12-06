//go:build integration

package server

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// The server as it is assembled answers a session-start hook's status
// call with the pack the session was given, while the knowledge switch is
// on.
func TestIntegrationTheHookGetsTheSessionsContextPack(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	t.Setenv("AETHER_FAKE_AGENT", "fake-agent {task}")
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
