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

func TestMemoryChipRecordsScreenItem(t *testing.T) {
	t.Parallel()
	svc, _ := newNoticeService(t)
	m := svc.member("m1")
	if err := svc.recordMemoryChip(m.conversation(), m, memoryChip{EntryID: "mem-1", Path: "lessons/merge-habits.md", Version: 1, State: "active"}); err != nil {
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
	if len(items) != 1 || items[0].Screen == nil || items[0].Screen.Kind != protocol.ScreenMemoryKind || items[0].Screen.Memory == nil ||
		items[0].Screen.Memory.Path != "lessons/merge-habits.md" {
		t.Fatalf("log = %+v, want one memory screen item", items)
	}
}

func TestRuleChipReplacedByLaterItem(t *testing.T) {
	t.Parallel()
	svc, _ := newNoticeService(t)
	parked := protocol.Screen{RequestID: "prs-1", Kind: protocol.ScreenRuleKind, State: protocol.PresentParked, WorkspaceID: "ws1",
		Rule: &protocol.ScreenRule{Words: "ask me about database migrations first", PayloadHash: "hash-1"}}
	if _, err := svc.recordScreen(t.Context(), svc.member("m1"), parked); err != nil {
		t.Fatal(err)
	}
	closed := protocol.Screen{RequestID: "prs-1", Kind: protocol.ScreenRuleKind, State: protocol.PresentClosed, WorkspaceID: "ws1"}
	if err := svc.RecordScreens(t.Context(), "m1", []protocol.Screen{closed}); err != nil {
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
	if len(items) != 2 || items[1].Kind != acphost.KindScreen || items[1].Seq <= items[0].Seq {
		t.Fatalf("log = %+v, want the parked item then its replacement", items)
	}
	if got := items[1].Screen; got.RequestID != "prs-1" || got.State != protocol.PresentClosed || got.Rule != nil {
		t.Fatalf("replacement = %+v", got)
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
