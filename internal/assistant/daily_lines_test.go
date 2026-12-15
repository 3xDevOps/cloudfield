package assistant

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// cardLines are the notices of the member's conversation about card id.
func (w *cardWorld) cardLines(id string) []acphost.Notice {
	w.t.Helper()
	f, err := os.Open(w.svc.logPath(w.member))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []acphost.Notice
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var it acphost.Item
		if err := json.Unmarshal(sc.Bytes(), &it); err != nil {
			w.t.Fatal(err)
		}
		if it.Notice != nil && it.Notice.Action != nil && it.Notice.Action.ConfirmationID == id {
			out = append(out, *it.Notice)
		}
	}
	if err := sc.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// endLine waits for the one line that ends card id and returns it.
func (w *cardWorld) endLine(id string) acphost.Notice {
	w.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		lines := w.cardLines(id)
		if len(lines) > 1 {
			w.t.Fatalf("card %s has lines %+v, want one", id, lines)
		}
		if len(lines) == 1 {
			// A second line written late would show here.
			time.Sleep(50 * time.Millisecond)
			if again := w.cardLines(id); len(again) != 1 {
				w.t.Fatalf("card %s has lines %+v, want one", id, again)
			}
			return lines[0]
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("card %s ended without a line", id)
		}
	}
}

// TestDailyCardNeverEndsWithoutALine: a daily card that expires, that New
// conversation or turning the Assistant off withdraws, or whose call a
// restart cut off, leaves one line in the member's conversation that says
// why, and no longer waits in Needs you.
func TestDailyCardNeverEndsWithoutALine(t *testing.T) {
	for _, c := range []struct {
		name, title, why string
		end              func(w *cardWorld, card protocol.AssistantConfirmation)
	}{
		{"expire", "Expired: ", errExpired.Error(), nil},
		{"reset", "Withdrawn: ", errSessionEnded.Error(), func(w *cardWorld, _ protocol.AssistantConfirmation) {
			if _, err := w.svc.Reset(w.t.Context(), w.member); err != nil {
				w.t.Fatal(err)
			}
		}},
		{"off", "Withdrawn: ", ErrOff.Error(), func(w *cardWorld, _ protocol.AssistantConfirmation) {
			if err := w.turn(false); err != nil {
				w.t.Fatal(err)
			}
		}},
		{"restart while running", "Failed: ", restartedWhileRunning, func(w *cardWorld, card protocol.AssistantConfirmation) {
			for _, state := range []string{protocol.AssistantCardApproved, protocol.AssistantCardRunning} {
				from := map[string]string{protocol.AssistantCardApproved: protocol.AssistantCardPending, protocol.AssistantCardRunning: protocol.AssistantCardApproved}[state]
				if ok, err := w.db.MoveAssistantCard(w.t.Context(), w.member, card.ID, []string{from}, store.AssistantCardMove{State: state}); err != nil || !ok {
					w.t.Fatalf("move to %s = %v, %v", state, ok, err)
				}
			}
			w.restart()
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, _ := dailyWorld(t)
			if c.end == nil {
				w.m().confirms.ttl = 300 * time.Millisecond
			}
			ctx, hangUp := context.WithCancel(t.Context())
			defer hangUp()
			card, done := w.callDaily(ctx)
			if c.end != nil {
				c.end(w, card)
			}
			line := w.endLine(card.ID)
			if !strings.HasPrefix(line.Title, c.title) || line.Description != c.why {
				t.Fatalf("line = %q %q, want %q… %q", line.Title, line.Description, c.title, c.why)
			}
			if line.Action.Daily == nil || line.Action.Daily.Title != card.Daily.Title {
				t.Fatalf("line's action = %+v, want the card it ends", line.Action)
			}
			hangUp()
			_ = wait(t, done)
			if ids := pendingIDs(w); len(ids) != 0 {
				t.Fatalf("cards still waiting: %v", ids)
			}
		})
	}
}

// TestChangedFactFailsTheCardAndSaysWhich: once a fact of a waiting daily
// card changed, a recheck fails the card at once, before anyone approves
// it, with one line naming the fact; the waiting call gets the same reason
// and nothing runs.
func TestChangedFactFailsTheCardAndSaysWhich(t *testing.T) {
	w, head := dailyWorld(t)
	card, done := w.callDaily(t.Context())
	if err := w.svc.RecheckCards(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	if ids := pendingIDs(w); len(ids) != 1 {
		t.Fatalf("a recheck with no fact changed left cards %v waiting, want the one", ids)
	}
	head.set("def456", nil)
	if err := w.svc.RecheckCards(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	if ids := pendingIDs(w); len(ids) != 0 {
		t.Fatalf("cards %v still wait after a fact changed", ids)
	}
	if err := wait(t, done); err == nil || !strings.Contains(err.Error(), headChanged) {
		t.Fatalf("waiting call = %v, want %q", err, headChanged)
	}
	got := w.settled(card.ID)
	if got.State != protocol.AssistantCardFailed || got.Error != headChanged {
		t.Fatalf("card = %s %q, want failed: %q", got.State, got.Error, headChanged)
	}
	line := w.endLine(card.ID)
	if line.Title != "Failed: "+card.Summary || line.Description != headChanged || !line.Action.Again {
		t.Fatalf("line = %q %q again=%t, want the failure naming the fact", line.Title, line.Description, line.Action.Again)
	}
	if err := w.svc.RecheckCards(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	if lines := w.cardLines(card.ID); len(lines) != 1 {
		t.Fatalf("lines after a second recheck = %+v, want one", lines)
	}
	if w.ranDaily() {
		t.Fatalf("%s ran", testDaily)
	}
}

// TestChangedFactEndsTheCardWhenTheReadEnds: a recheck that found a fact
// changed fails the card and writes its line even when the read that
// asked for it ends right after the facts were read.
func TestChangedFactEndsTheCardWhenTheReadEnds(t *testing.T) {
	w, head := dailyWorld(t)
	card, done := w.callDaily(t.Context())
	ctx, leave := context.WithCancel(t.Context())
	head.mu.Lock()
	head.head, head.onRead = "def456", leave
	head.mu.Unlock()
	_ = w.svc.RecheckCards(ctx, w.member)
	if got := w.settled(card.ID); got.State != protocol.AssistantCardFailed || got.Error != headChanged {
		t.Fatalf("card = %s %q, want failed: %q", got.State, got.Error, headChanged)
	}
	if line := w.endLine(card.ID); line.Description != headChanged {
		t.Fatalf("line = %q, want %q", line.Description, headChanged)
	}
	if err := wait(t, done); err == nil || !strings.Contains(err.Error(), headChanged) {
		t.Fatalf("waiting call = %v, want %q", err, headChanged)
	}
}
