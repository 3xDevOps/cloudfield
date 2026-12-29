package coordcli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestStatusDiscoversAndTracksAnUnlistedPeer(t *testing.T) {
	svc, db, socket, self := hookRun(t, nil, false)
	status := func(args ...string) protocol.CoordStatusResult {
		t.Helper()
		code, text := runCLI(t, socket, append([]string{"status"}, args...), "")
		var out struct{ Result protocol.CoordStatusResult }
		if err := json.Unmarshal([]byte(text), &out); err != nil || code != ExitOK {
			t.Fatalf("status %v: %v: %s", args, err, text)
		}
		t.Logf("$ cloudfield-internal status %s\n%s", strings.Join(args, " "), text)
		return out.Result
	}
	ctx := t.Context()
	me, err := db.GetRun(ctx, self)
	if err != nil {
		t.Fatal(err)
	}
	other := &domain.Run{WorkspaceID: me.WorkspaceID, MemberID: me.MemberID, Harness: "codex", Mode: domain.LaunchTUI, Status: domain.RunRunning, Task: "Fix login redirect"}
	if err := db.CreateRun(ctx, other); err != nil {
		t.Fatal(err)
	}
	for _, p := range status().Peers {
		if p.RunID == string(other.ID) {
			t.Fatal("unrelated task exposed in compact status")
		}
	}
	if full := status("--full"); len(full.Peers) != 2 {
		t.Fatalf("full roster: %+v", full)
	}
	found := status("--search", "login redirect")
	if len(found.Peers) != 1 || found.Peers[0].RunID != string(other.ID) || found.Peers[0].Match != "task" {
		t.Fatalf("wrong search result: %+v", found)
	}
	id := found.Peers[0].RunID
	code, text := runCLI(t, socket, []string{"send", id, "I will update the login tests."}, "")
	if code != ExitOK {
		t.Fatal(text)
	}
	receipt := func(state string) string {
		t.Helper()
		st := status("--peer", id)
		if len(st.Peers) != 1 || st.Peers[0].LastSent == nil || st.Peers[0].LastSent.State != state {
			t.Fatalf("receipt: %+v, want %s", st, state)
		}
		return st.Peers[0].LastSent.MessageID
	}
	sent := receipt("sent")
	batch, e := svc.Inbox(ctx, other.ID, protocol.CoordInboxParams{})
	if e != nil || len(batch.Messages) != 1 || batch.Messages[0].ID != sent || receipt("delivered") != sent {
		t.Fatalf("inbox: %+v %v", batch, e)
	}
	if _, e := svc.Inbox(ctx, other.ID, protocol.CoordInboxParams{AckToken: batch.AckToken}); e != nil {
		t.Fatal(e)
	}
	if receipt("acked") != sent {
		t.Fatal("acknowledgement did not identify the message sent")
	}
}
