//go:build integration

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// An Enhanced agent reads a peer's message with inbox --wait inside its
// turn, which then ends normally: that mail does not wake it again, at the
// turn's end or by the sweep. A second message does, counting both.
func TestIntegrationMailReadInATurnDoesNotWakeAgain(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	env := startEnhancedServer(ctx, t)
	defer env.stop(t)
	ada, err := env.srv.Store().GetMemberByTailnetLogin(ctx, "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	launch := func(task string) domain.RunID {
		t.Helper()
		var launched protocol.RunResult
		params, _ := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(env.ws.ID), Task: task, Harness: "fake", Mode: string(domain.LaunchACP)})
		if status := postJSON(t, env.web+"/api/v1/run.launch", string(params), &launched); status != http.StatusOK {
			t.Fatalf("run.launch status %d", status)
		}
		return domain.RunID(launched.Run.ID)
	}
	turnsStarted := func(run domain.RunID) int {
		t.Helper()
		page, err := env.srv.sched.ACPHistory(run, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, it := range page.Items {
			if it.Kind == acphost.KindTurnStart {
				n++
			}
		}
		return n
	}

	sender := launch("say pong")
	waitTurns(ctx, t, env.srv, sender, 1)
	socket := waitCoordSocket(t, filepath.Join(env.data, "coord", string(sender)))
	reader := launch(acpmock.PromptRun + coordtransport.CLIPath + " inbox --wait 30 && " + coordtransport.CLIPath +
		" report --outcome answered --summary 'read the mail' --idempotency-key read-1")
	for turnsStarted(reader) == 0 {
		select {
		case <-ctx.Done():
			t.Fatalf("reader %s never started its turn", reader)
		case <-time.After(100 * time.Millisecond):
		}
	}
	send := func(body, key string) {
		t.Helper()
		if err := pacedCall(ctx, socket, protocol.MethodCoordSend, protocol.CoordSendParams{
			ToRunID: string(reader), Body: body, IdempotencyKey: key,
		}, nil); err != nil {
			t.Fatalf("coord.send %q: %v", body, err)
		}
	}
	send("first note from the sender", "note-1")

	items := waitTurns(ctx, t, env.srv, reader, 1)
	if said := assistantText(items); !strings.Contains(said, "first note from the sender") {
		t.Fatalf("reader's turn said %q, want the message it read", said)
	}
	const anyWake = "unacknowledged inbox item"
	time.Sleep(45 * time.Second)
	if wakes, turns := countPrompts(t, env.srv, reader, anyWake), turnsStarted(reader); wakes != 0 || turns != 1 {
		t.Fatalf("45s after its turn: reader had %d inbox prompts and %d turns; want none and its task's turn", wakes, turns)
	}

	send("second note from the sender", "note-2")
	waitPrompted(ctx, t, env.srv, reader, coordhooks.Named(protocol.CoordInboxContext(2), coordhooks.NewCLI))
	if wakes := countPrompts(t, env.srv, reader, anyWake); wakes != 1 {
		t.Fatalf("reader had %d inbox prompts after the second message, want 1", wakes)
	}
	for _, run := range []domain.RunID{sender, reader} {
		quiesce(ctx, t, env.srv, run)
		if err := env.srv.sched.Kill(ctx, run, ada.ID); err != nil {
			t.Fatalf("kill %s: %v", run, err)
		}
	}
	for _, run := range []domain.RunID{sender, reader} {
		waitDestroyed(ctx, t, env.srv, run)
	}
}
