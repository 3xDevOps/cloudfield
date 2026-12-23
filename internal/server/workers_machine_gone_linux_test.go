//go:build linux

package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// withdrawals is a server's own fleet as it takes a machine's assignment
// away: before runs just before a withdrawal is kept.
type withdrawals struct {
	at     map[string]time.Time
	before func()
}

func (w *withdrawals) Withdraw(_ context.Context, machine string, at time.Time) error {
	w.before()
	if _, ok := w.at[machine]; !ok {
		w.at[machine] = at
	}
	return nil
}

func (w *withdrawals) Withdrawn(machine string) (time.Time, bool, error) {
	at, ok := w.at[machine]
	return at, ok, nil
}

// joinWorkers makes the two workers of c machines joined to its server, and
// its session one that was given to w0. No machine joins under a name of
// its own choice, so the rows are written here.
func joinWorkers(t *testing.T, c *parkedCase) *withdrawals {
	t.Helper()
	raw, err := sql.Open("sqlite", StorePath(c.e.dir))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err = raw.Exec(`DROP TRIGGER hosts_not_a_worker;
		INSERT INTO hosts (id, name, public_key, mode, joined_at) VALUES ('w0', 'big-1', 'k0', 'on', 1), ('w1', 'big-2', 'k1', 'on', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err = raw.Exec(`INSERT INTO run_machines (run_id, machine, chosen_at) VALUES (?, 'w0', 1)`, c.id); err != nil {
		t.Fatal(err)
	}
	fleet := &withdrawals{at: map[string]time.Time{}, before: func() {}}
	c.e.s.joined, c.e.s.fleet = true, fleet
	return fleet
}

// Two machines are connected, and one holds a running session. Its session
// leaves it only once a person removed it: not while the machine is out of
// reach, and not while its newest work would be lost unless the person says
// so. From then on neither machine is asked for the session's sandbox, and
// the one that had it reaches nothing of the session.
func TestASessionLeavesItsMachineOnlyWhenAPersonRemovedIt(t *testing.T) {
	c := newRunningLinkCase(t)
	fleet := joinWorkers(t, c)
	ctx, s := c.ctx, c.e.s
	placed := func() store.WorkerPlacement {
		t.Helper()
		p, err := s.db.WorkerPlacement(ctx, c.run)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	on := store.WorkerPlacement{State: store.WorkerPlaced, Worker: "w0", Generation: 1}
	if err := s.LeaveMachine(ctx, c.run); err == nil || placed() != on {
		t.Fatalf("it left a machine that is connected: %v, at %+v", err, placed())
	}

	// The machine sends no save, and later has no link: its session's
	// newest work is on it alone, and the refusal changes nothing.
	for _, state := range []string{"connected and not saving", "out of reach"} {
		if state == "out of reach" {
			_ = c.lost.client.Close()
			for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if _, _, err := s.reach(ctx, "w0"); err != nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the closed link is still admitted")
				}
			}
		}
		err := s.machineGone(ctx, "w0", "", false)
		var refusal *protocol.Error
		if !errors.As(err, &refusal) || refusal.Code != protocol.CodeInvalidState || !strings.Contains(string(refusal.Data), protocol.ErrorReasonUnsavedSessions) ||
			!strings.Contains(refusal.Message, c.id+", never saved") {
			t.Fatalf("%s: removing it answered %v; want the session named as unsaved", state, err)
		}
		if h, hostErr := s.db.GetHost(ctx, "w0"); hostErr != nil || h.RemovedAt != nil || len(fleet.at) != 0 || placed() != on {
			t.Fatalf("%s: the refusal left %+v, %v, withdrawn %v, at %+v", state, h, hostErr, fleet.at, placed())
		}
	}
	if err := s.LeaveMachine(ctx, c.run); err == nil || placed() != on {
		t.Fatalf("it left a machine that is only out of reach: %v, at %+v", err, placed())
	}

	fleet.before = func() {
		if h, err := s.db.GetHost(ctx, "w0"); err != nil || h.RemovedAt != nil {
			t.Errorf("its row said it was gone before its assignment was withdrawn: %+v, %v", h, err)
		}
	}
	if err := s.machineGone(ctx, "w0", "", true); err != nil {
		t.Fatal(err)
	}
	if err := (joinedLoss{fleet: fleet, db: s.db}).confirm(ctx, WorkerCreate{Worker: "w0", Session: c.id, Generation: 1},
		WorkerCreate{Worker: "w1", Session: c.id, Generation: 2}, fleet.at["w0"]); err == nil {
		t.Fatal("a replacement was confirmed on a machine the session was not given to")
	}
	before, _ := c.lost.took()

	// The runtime destroys the sandbox of a lost machine by letting it go.
	for range 2 {
		if err := c.call("destroy", 1, nil); err != nil {
			t.Fatal(err)
		}
	}
	row, err := s.db.GetRun(ctx, c.run)
	if err != nil || row.Machine != "" || row.ChosenMachine != "" {
		t.Fatalf("the session is %+v, %v; want it this server's", row, err)
	}
	if machine, sessionErr := s.Session(ctx, row); sessionErr != nil || machine != "" {
		t.Fatalf("its next sandbox is asked of %q, %v; want this server", machine, sessionErr)
	}
	if _, _, err = s.served(c.id, 1, "w0"); err == nil {
		t.Fatal("the lost machine is still served the session's streams")
	}
	if after, _ := c.lost.took(); after != before {
		t.Fatalf("the lost machine was asked %q after %q", after, before)
	}
	if calls, stages := c.taking.took(); calls != "" || len(stages) != 0 {
		t.Fatalf("the other machine took %q and %+v", calls, stages)
	}
	if _, err = s.db.GetHost(ctx, domain.HostID("w1")); err != nil {
		t.Fatal(err)
	}
}
