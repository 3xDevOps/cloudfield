package assistant

import (
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestScreenMemoryItem(t *testing.T) {
	t.Parallel()
	svc, _ := newNoticeService(t)
	m := svc.member("m1")
	sc := protocol.Screen{Kind: protocol.ScreenMemoryKind, State: "active", WorkspaceID: "ws1",
		Memory: &protocol.ScreenMemory{EntryID: "mem-1", Path: "preferences/reviews.md", Version: 2, State: "active"}}
	seq, err := svc.recordScreen(t.Context(), m, sc)
	if err != nil {
		t.Fatal(err)
	}
	log, err := acphost.OpenLogReadOnly(svc.logPath("m1"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	items, err := log.ReadAfter(0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != acphost.KindScreen || items[0].Seq != seq || items[0].Screen == nil {
		t.Fatalf("log = %+v, want one screen item at %d", items, seq)
	}
	got := items[0].Screen
	if got.RequestID != "" || got.Memory == nil || *got.Memory != *sc.Memory {
		t.Fatalf("screen = %+v %+v", got, got.Memory)
	}
}

func TestPresentRefusedWhileMemoryOff(t *testing.T) {
	t.Parallel()
	svc, _ := newNoticeService(t)
	c := svc.presentCaller(svc.member("m1"), nil)
	_, perr := c.Call(t.Context(), protocol.MethodAssistantPresent, json.RawMessage(`{"v":1,"kind":"rule"}`))
	if perr == nil || perr.Code != protocol.CodeUnavailable || perr.Message != "`assistant.present`: screen requests are not switched on on this server" {
		t.Fatalf("got %+v", perr)
	}
}
