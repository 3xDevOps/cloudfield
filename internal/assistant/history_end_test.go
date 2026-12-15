package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestFailedSeqFloorLeavesTheConversationWhole(t *testing.T) {
	for _, mode := range []string{"kept", "temporary", "history off"} {
		t.Run(mode, func(t *testing.T) {
			w := newHistoryWorld(t, mode != "history off")
			if mode == "temporary" {
				if err := w.db.SetAssistantTemporary(t.Context(), w.member, true); err != nil {
					t.Fatal(err)
				}
			}
			w.say("one", "two")
			before, err := os.ReadFile(w.svc.logPath(w.member))
			if err != nil {
				t.Fatal(err)
			}
			w.db.failFloor = true
			if err = w.reset(conversationEnd{reason: protocol.AssistantConversationNew}); err == nil {
				t.Fatal("new conversation with the seq floor refused succeeded")
			}
			after, err := os.ReadFile(w.svc.logPath(w.member))
			if err != nil || !bytes.Equal(after, before) {
				t.Fatalf("item log after the refusal changed or is gone: %v", err)
			}
			copies, err := filepath.Glob(filepath.Join(w.svc.historyDir(w.member), "*"))
			if err != nil || len(copies) != 0 {
				t.Fatalf("history after the refusal = %v, %v, want no copy", copies, err)
			}
		})
	}
}

func TestSeqFloorSurvivesALostStoreCommit(t *testing.T) {
	for _, mode := range []string{"temporary", "history off"} {
		t.Run(mode, func(t *testing.T) {
			w := newHistoryWorld(t, mode == "temporary")
			if mode == "temporary" {
				if err := w.db.SetAssistantTemporary(t.Context(), w.member, true); err != nil {
					t.Fatal(err)
				}
			}
			w.say("one", "two")
			w.db.lose = true
			w.newConversation()
			// A host crash after the old log was removed, before the next
			// one reached the disk: none of the next log's seqs were used.
			kept := w.seqs[:0]
			for _, seq := range w.seqs {
				if seq <= 2 {
					kept = append(kept, seq)
				}
			}
			w.seqs = kept
			if err := os.Remove(w.svc.logPath(w.member)); err != nil {
				t.Fatal(err)
			}
			w.start()
			w.say("after")
		})
	}
}

func TestPromptAddedAcrossAResetJoinsTheNextConversation(t *testing.T) {
	w := newHistoryWorld(t, true)
	ctx := t.Context()
	w.db.beforeEnqueue = func() {
		if _, err := w.db.DB.ResetAssistantSession(ctx, w.member); err != nil {
			t.Error(err)
		}
	}
	if _, err := w.svc.enqueue(ctx, w.svc.member(w.member), "marker-5c1d", "k1", nil, Door(protocol.AssistantDoorDashboard)); err != nil {
		t.Fatal(err)
	}
	row, err := w.svc.stored(ctx, w.member)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := w.db.AssistantQueue(ctx, w.member)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Generation != row.Generation || rows[0].Text != "marker-5c1d" {
		t.Fatalf("queue = %+v, want the prompt once, in generation %d", rows, row.Generation)
	}
}

func TestTemporarySwitchDuringAResetDeletesTheConversation(t *testing.T) {
	w := newHistoryWorld(t, true)
	ctx := t.Context()
	w.say("marker-9e2b")
	w.db.beforeFloor = func() {
		if err := w.db.SetAssistantTemporary(ctx, w.member, true); err != nil {
			t.Error(err)
		}
	}
	w.newConversation()
	if _, err := os.Stat(w.svc.segmentPath(w.member, 0)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("history of the conversation switched to Temporary while it ended: %v, want none", err)
	}
	rows := w.rows()
	if len(rows) != 2 || rows[1].Generation != 0 || rows[1].RemovedBy != protocol.AssistantRemovedByTemporary {
		t.Fatalf("rows = %+v, want generation 0 removed as temporary", rows)
	}
	if got := texts(w.page(0, 100).Items); slices.Contains(got, "marker-9e2b") {
		t.Fatalf("history = %v, want the temporary conversation gone", got)
	}
}

func TestEndedConversationTakesNoWritesWhenItsNextLogFails(t *testing.T) {
	w := newHistoryWorld(t, true)
	m := w.svc.member(w.member)
	w.say("one")
	old := m.conversation()
	logPath := w.svc.logPath(w.member)
	w.db.afterEnd = func() {
		if err := os.Mkdir(logPath, 0o700); err != nil {
			t.Error(err)
		}
	}
	if err := w.reset(conversationEnd{reason: protocol.AssistantConversationNew}); err == nil {
		t.Fatal("reset with the next log's path taken succeeded")
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	err := w.svc.noteAction(t.Context(), old, m, protocol.AssistantAction{ConfirmationID: "card-1", Outcome: protocol.AssistantActionSucceeded,
		Summary: "marker-41aa"}, "marker-41aa")
	if !errors.Is(err, errConversationEnded) {
		t.Fatalf("action of the ended conversation = %v, want errConversationEnded", err)
	}
	w.say("after")
	b, err := json.Marshal(w.page(0, 100).Items)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "marker-41aa") {
		t.Fatalf("the next conversation holds the ended one's action: %s", b)
	}
}

func TestItemsKeptAcrossAResetReadTheirOwnGeneration(t *testing.T) {
	w := newHistoryWorld(t, true)
	w.say("first")
	items, err := w.svc.Items(t.Context(), w.member, 0)
	if err != nil {
		t.Fatal(err)
	}
	w.newConversation()
	w.say("marker-next")
	var got []string
	seen := map[int64]bool{}
	for it, err := range items {
		if err != nil {
			t.Fatal(err)
		}
		if seen[it.Seq] {
			t.Fatalf("seq %d read twice", it.Seq)
		}
		seen[it.Seq] = true
		if it.Message != nil {
			got = append(got, it.Message.Text)
		}
	}
	if !slices.Equal(got, []string{"first"}) {
		t.Fatalf("items of generation 0 read after the reset = %v, want only its own", got)
	}
}

func TestInterruptedCopyIsRemovedWithHistoryOff(t *testing.T) {
	w := newHistoryWorld(t, true)
	w.say("marker-copy")
	seg := w.svc.segmentPath(w.member, 0)
	if err := os.MkdirAll(filepath.Dir(seg), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(w.svc.logPath(w.member))
	if err != nil {
		t.Fatal(err)
	}
	// A stop after the copy was renamed into history, before it was
	// recorded, and one before an earlier copy was renamed.
	for _, path := range []string{seg, seg + ".tmp"} {
		if err = os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.wake = false
	w.start()
	err = filepath.WalkDir(filepath.Dir(w.svc.logPath(w.member)), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		got, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(got), "marker-copy") {
			t.Errorf("%s keeps the conversation with history off", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFirstConversationIsListedBeforeAnyEnd(t *testing.T) {
	w := newHistoryWorld(t, true)
	ctx := t.Context()
	var removed [][]int64
	w.svc.OnHistoryRemoved(func(_ context.Context, _ domain.MemberID, generations []int64) error {
		removed = append(removed, generations)
		return nil
	})
	w.say("hello there")
	listed, _, err := w.svc.Conversations(ctx, w.member, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Generation != 0 || listed[0].Preview == "" {
		t.Fatalf("conversations = %+v, want the first one with its preview", listed)
	}
	st, err := w.svc.Status(ctx, w.member)
	if err != nil {
		t.Fatal(err)
	}
	if st.History == nil || st.History.Conversations != 1 {
		t.Fatalf("history status = %+v, want one conversation", st.History)
	}
	n, _, err := w.svc.DeleteHistory(ctx, w.member)
	if err != nil || n != 1 {
		t.Fatalf("Delete history = %d, %v; want one conversation", n, err)
	}
	if len(removed) != 1 || !slices.Contains(removed[0], 0) {
		t.Fatalf("removal hook got %v, want generation 0", removed)
	}
}

func TestFailedRemovalHookGetsTheGenerationAgain(t *testing.T) {
	w := newHistoryWorld(t, true)
	ctx := t.Context()
	var got [][]int64
	fail := true
	hook := func(_ context.Context, _ domain.MemberID, generations []int64) error {
		got = append(got, generations)
		if fail {
			fail = false
			return errInjected
		}
		return nil
	}
	w.svc.OnHistoryRemoved(hook)
	w.say("one")
	w.newConversation()
	if _, _, err := w.svc.DeleteHistory(ctx, w.member); !errors.Is(err, errInjected) {
		t.Fatalf("Delete history with a failing hook = %v, want the hook's error", err)
	}
	w.start()
	w.svc.OnHistoryRemoved(hook)
	if _, _, err := w.svc.DeleteHistory(ctx, w.member); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !slices.Contains(got[1], 0) {
		t.Fatalf("removal hook calls = %v, want generation 0 again after the failure", got)
	}
}

func TestStartFinishesAnInterruptedEnd(t *testing.T) {
	t.Run("temporary", func(t *testing.T) {
		w := newHistoryWorld(t, true)
		ctx := t.Context()
		if err := w.db.SetAssistantTemporary(ctx, w.member, true); err != nil {
			t.Fatal(err)
		}
		w.say("marker-temp")
		card := &store.AssistantCard{ID: "decided", MemberID: w.member, Method: "run.kill", Params: "{}", Card: "{}", Origin: "{}",
			State: protocol.AssistantCardPending, ExpiresAt: time.Now().Add(time.Hour)}
		if err := w.db.AddAssistantCard(ctx, card); err != nil {
			t.Fatal(err)
		}
		if _, err := w.db.MoveAssistantCard(ctx, w.member, "decided", []string{protocol.AssistantCardPending},
			store.AssistantCardMove{State: protocol.AssistantCardDeclined, Decided: true}); err != nil {
			t.Fatal(err)
		}
		w.db.fail = true
		if err := w.reset(conversationEnd{reason: protocol.AssistantConversationNew}); !errors.Is(err, errInjected) {
			t.Fatalf("reset = %v, want the injected failure", err)
		}
		w.db.fail = false
		w.start()
		row, err := w.svc.stored(ctx, w.member)
		if err != nil || row.Generation != 1 || row.Temporary {
			t.Fatalf("session after the start = %+v, %v; want generation 1, not temporary", row, err)
		}
		if rows := w.rows(); len(rows) != 2 || rows[1].RemovedBy != protocol.AssistantRemovedByTemporary {
			t.Fatalf("rows = %+v, want generation 0 removed as temporary", rows)
		}
		if _, err = w.db.AssistantCard(ctx, w.member, "decided"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("decided card of the temporary conversation = %v, want ErrNotFound", err)
		}
	})
	t.Run("deleted", func(t *testing.T) {
		w := newHistoryWorld(t, true)
		w.say("marker-old")
		w.newConversation()
		w.say("current")
		// A stop after the deleting end committed, before its files and
		// rows were removed.
		if err := w.reset(conversationEnd{reason: protocol.AssistantConversationDeleted}); err != nil {
			t.Fatal(err)
		}
		w.start()
		if _, err := os.Stat(w.svc.historyDir(w.member)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("history directory after the start: %v, want removed", err)
		}
		for _, r := range w.rows() {
			if r.State == protocol.AssistantConversationClosed {
				t.Fatalf("row %+v still kept after the start", r)
			}
		}
		if got := texts(w.page(0, 100).Items); slices.Contains(got, "marker-old") {
			t.Fatalf("history after the start = %v, want the deleted conversations gone", got)
		}
	})
	t.Run("agent switch", func(t *testing.T) {
		w := newHistoryWorld(t, true)
		w.say("on claude")
		w.db.fail = true
		if err := w.reset(conversationEnd{reason: protocol.AssistantConversationAgentSwitch, agent: "codex"}); !errors.Is(err, errInjected) {
			t.Fatalf("reset = %v, want the injected failure", err)
		}
		w.db.fail = false
		w.start()
		rows := w.rows()
		if len(rows) != 2 || rows[1].EndReason != protocol.AssistantConversationAgentSwitch || rows[0].Agent != "codex" {
			t.Fatalf("rows = %+v, want the switch to codex recorded", rows)
		}
		w.noteLog()
		if mark := firstReset(t, w.page(0, 100).Items); mark.Reason != protocol.AssistantConversationAgentSwitch || mark.Agent != "codex" {
			t.Fatalf("divider = %+v, want the switch to codex", mark)
		}
	})
}

func TestNewConversationRecordsTheAgentThatRan(t *testing.T) {
	w := newHistoryWorld(t, true)
	ctx := t.Context()
	put := func(agent string) {
		t.Helper()
		if err := w.db.PutAssistantSession(ctx, &store.AssistantSession{MemberID: w.member, Agent: agent}); err != nil {
			t.Fatal(err)
		}
	}
	put("codex")
	w.say("on codex")
	w.newConversation()
	if mark := firstReset(t, w.page(0, 100).Items); mark.Agent != "" {
		t.Fatalf("divider of New conversation names agent %q, which no start chose", mark.Agent)
	}
	if rows := w.rows(); rows[0].Agent != "" || rows[1].Agent != "codex" {
		t.Fatalf("rows = %+v, want the open row with no agent yet and the ended one on codex", rows)
	}
	// The next start, with no agent asked for, chose claude.
	put("claude")
	w.say("on claude")
	w.newConversation()
	if rows := w.rows(); rows[1].Agent != "claude" {
		t.Fatalf("rows = %+v, want the second conversation recorded on claude", rows)
	}
}
