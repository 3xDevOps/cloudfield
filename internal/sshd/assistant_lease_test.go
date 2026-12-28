package sshd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The Assistant holds no control lease, so run.mode.switch, run.inject and
// run.room.post refuse one it names; the dashboard's lease and the
// Assistant's calls without one go through.
func TestTheAssistantNamesNoControlLease(t *testing.T) {
	e, run := newACPEnv(t)
	rooms := &handlerRoomService{postResult: collab.Result{Message: handlerRoomMessage("room-1", e.ws.ID, run.ID, e.member.ID)}}
	e.srv.cfg.Services.Rooms = rooms
	writer, ack, err := e.srv.Local(e.member.ID).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "tab-1"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	held := protocol.ACPLease{ControlSessionID: "tab-1", ControlGeneration: ack.ControlGeneration}
	params := map[string]func(protocol.ACPLease) any{
		protocol.MethodRunModeSwitch: func(l protocol.ACPLease) any {
			return protocol.RunModeSwitchParams{RunID: string(run.ID), Mode: "tui", ACPLease: l}
		},
		protocol.MethodRunInject: func(l protocol.ACPLease) any {
			return protocol.RunInjectParams{RunID: string(run.ID), Message: "hi", IdempotencyKey: "k", ControlSessionID: l.ControlSessionID, ControlGeneration: l.ControlGeneration}
		},
		protocol.MethodRunRoomPost: func(l protocol.ACPLease) any {
			return protocol.RunRoomPostParams{WorkspaceID: string(e.ws.ID), RunID: string(run.ID), Kind: protocol.RoomMessageKind(store.RoomMessageSteerRequest), Body: "hi",
				IdempotencyKey: "k", ControlSessionID: l.ControlSessionID, ControlGeneration: l.ControlGeneration}
		},
	}
	call := func(l *Local, method string, lease protocol.ACPLease) *protocol.Error {
		t.Helper()
		raw, err := json.Marshal(params[method](lease))
		if err != nil {
			t.Fatal(err)
		}
		_, perr := l.Call(t.Context(), method, raw)
		return perr
	}
	switched := fmt.Sprintf("mode.switch:%s:%s:tui", run.ID, e.member.ID)
	assistant, dashboard := e.srv.AssistantLocal(e.member.ID), e.srv.Local(e.member.ID)
	for method := range params {
		for _, lease := range []protocol.ACPLease{held, {ControlSessionID: "tab-1"}, {ControlGeneration: ack.ControlGeneration}} {
			rooms.postInput = collab.MessageInput{}
			switches := e.runs.count(switched)
			if perr := call(assistant, method, lease); perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "not accepted from the Assistant") {
				t.Fatalf("assistant %s with lease %+v = %v, want it refused", method, lease, perr)
			}
			if e.runs.count(switched) != switches || rooms.postInput.IdempotencyKey != "" {
				t.Fatalf("assistant %s with lease %+v acted", method, lease)
			}
		}
		before := e.runs.count(switched)
		if perr := call(dashboard, method, held); perr != nil {
			t.Fatalf("dashboard %s with the held lease = %v", method, perr)
		}
		if method == protocol.MethodRunModeSwitch && e.runs.count(switched) != before+1 ||
			method != protocol.MethodRunModeSwitch && rooms.postInput.ControllerSessionID != "tab-1" {
			t.Fatalf("dashboard %s with the held lease did not act on it; post input %+v", method, rooms.postInput)
		}
	}
	if perr := call(assistant, protocol.MethodRunInject, protocol.ACPLease{}); perr != nil || rooms.postInput.ControllerSessionID != "" {
		t.Fatalf("assistant run.inject without a lease = %v, input %+v", perr, rooms.postInput)
	}
}
