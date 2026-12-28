package serverupdate

import (
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A migrating release copies the database, 12 GB on the host that ran out
// of disk, once the server has stopped. A copy that does not fit is refused
// while the server still runs, by its own update and by
// `cloudfield-server update` alike.
func TestAMigratingUpdateWhoseDatabaseCopyDoesNotFitIsRefusedBeforeAnythingStops(t *testing.T) {
	// A 629 GB filesystem on a 29 GiB host: optional writes leave 53 GiB.
	const total, memory = uint64(629e9), uint64(29 << 30)
	line := disk.LinesFor(total, 0, memory).Reclaim
	for _, path := range []string{"the server's own update", "cloudfield-server update"} {
		t.Run(path, func(t *testing.T) {
			e := newEnv(t, false)
			e.rel.SetStoreSchema(store.SchemaVersion() + 1)
			var free atomic.Uint64
			ledger := disk.NewLedger(func() (disk.Usage, error) {
				return disk.Usage{TotalBytes: total, FreeBytes: free.Load()}, nil
			}, 0, memory)
			e.svc.cfg.Ledger = ledger
			var restart func()
			update := func() (err error) {
				if path == "cloudfield-server update" {
					plan := stagePlan(e)
					plan.Ledger = ledger
					_, err = Stage(t.Context(), plan, releaseTagUnderTest)
					return err
				}
				_, restart, err = e.svc.Update(t.Context(), "mem_admin", protocol.ServerUpdateParams{Version: releaseTagUnderTest, When: protocol.ServerUpdateNow})
				return err
			}

			free.Store(line + 1)
			err := update()
			var short *disk.Shortage
			if !errors.As(err, &short) || short.Class != disk.Optional || short.Need == 0 || short.Short() != short.Need-1 {
				t.Fatalf("update with one byte above the line = %v, want the copy refused with its shortfall", err)
			}
			for _, want := range []string{
				releaseTagUnderTest + " migrates the database, and its copy for a rollback (" + snapshotPath(e.state) + ") does not fit",
				"Cloudfield data filesystem has 56908316673 free bytes and 0 bytes booked by writes under way; the database copy an update rolls back to needs ",
				"Nothing was replaced or stopped. Free ",
				"cloudfield delete <session-id>",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal lacks %q:\n%v", want, err)
				}
			}
			e.untouched(t)
			if rec, _ := loadRecord(e.state); rec != nil {
				t.Fatalf("a refused update left the swap record %+v", rec)
			}
			if booked := ledger.Booked(); booked != 0 {
				t.Fatalf("a refused update left %d bytes booked", booked)
			}

			free.Store(line + short.Need + 1<<20)
			if err = update(); err != nil {
				t.Fatalf("update with room for the copy: %v", err)
			}
			if booked := ledger.Booked(); booked < short.Need {
				t.Fatalf("booked %d for a copy of at least %d bytes while the update waits for its restart", booked, short.Need)
			}
			if restart == nil {
				return
			}
			// The exec stub fails, so the server undoes the update and runs on.
			restart()
			if booked := ledger.Booked(); booked != 0 {
				t.Fatalf("an undone update left %d bytes booked", booked)
			}
			if _, err = os.Stat(snapshotPath(e.state)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("an undone update left its snapshot: %v", err)
			}
		})
	}
}

func TestAnUpdateThatKeepsTheSchemaBooksNothing(t *testing.T) {
	e := newEnv(t, false)
	e.svc.cfg.Ledger = disk.NewLedger(func() (disk.Usage, error) {
		return disk.Usage{TotalBytes: 100 << 30}, nil
	}, 0, 0)
	if err := e.updateNow(t, protocol.ServerUpdateParams{}); err != nil {
		t.Fatalf("an update that copies nothing, on a full filesystem: %v", err)
	}
}

// The copy must fit above what is booked by writes under way, so a write
// that ends minutes later can refuse it. Nothing has to be freed for it
// then, so the refusal asks for nothing, and a scheduled update stays
// pending however long the write lasts. Each attempt is taken back on the
// feed, and the next waits out a pause that doubles, so the polls in
// between publish nothing.
func TestAScheduledUpdateRefusedOnlyForBookedWritesWaitsForThem(t *testing.T) {
	const total, memory = uint64(629e9), uint64(29 << 30)
	line := disk.LinesFor(total, 0, memory).Reclaim
	e := newEnv(t, false)
	e.rel.SetStoreSchema(store.SchemaVersion() + 1)
	ledger := disk.NewLedger(func() (disk.Usage, error) {
		return disk.Usage{TotalBytes: total, FreeBytes: line + 8<<30}, nil
	}, 0, memory)
	e.svc.cfg.Ledger = ledger
	written, err := ledger.Book(disk.Optional, 8<<30, "a cache publication")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = e.svc.Update(t.Context(), "mem_admin", protocol.ServerUpdateParams{Version: releaseTagUnderTest, When: protocol.ServerUpdateNow})
	if err == nil || !strings.HasSuffix(err.Error(), "Nothing was replaced or stopped. Nothing has to be freed for it now: writes under way have booked the room, and what they write may still leave too little free once they end; update again then") || strings.Contains(err.Error(), "deleting sessions") {
		t.Fatalf("an update refused only for a write under way = %v, want it to ask for nothing to be freed", err)
	}
	_, _, err = e.svc.Update(t.Context(), "mem_a", protocol.ServerUpdateParams{Version: releaseTagUnderTest, When: protocol.ServerUpdateIdle})
	if err != nil {
		t.Fatalf("schedule: %v", err)
	}

	for p := e.phase(t); p.Phase != events.ServerUpdateScheduled; p = e.phase(t) {
	}
	pause := retryPause
	for range maxRetries + 1 {
		e.svc.Tick(t.Context())
		for _, want := range []events.ServerUpdatePhase{events.ServerUpdatePreflight, events.ServerUpdateApplying} {
			if p := e.phase(t); p.Phase != want {
				t.Fatalf("phase = %+v, want %s", p, want)
			}
		}
		if p := e.phase(t); p.Phase != events.ServerUpdateScheduled || !strings.HasSuffix(p.Detail, "writes under way have booked the room, and what they write may still leave too little free once they end; the server tries again by itself") {
			t.Fatalf("phase = %+v, want the attempt taken back as scheduled, with the refusal", p)
		}
		if st := e.status(t); st.Waiting == nil || st.Waiting.RetryAt != e.now.Add(pause).UTC().Format(time.RFC3339) {
			t.Fatalf("waiting = %+v, want the next attempt %s out", st.Waiting, pause)
		}
		for range 3 {
			e.now = e.now.Add(30 * time.Second)
			e.svc.Tick(t.Context())
		}
		e.noPhase(t)
		e.now = e.now.Add(pause)
		pause *= 2
	}
	e.untouched(t)
	state, err := e.db.GetServerUpdate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Pending == nil {
		t.Fatalf("state = %+v, want the update still pending while another write holds the room", state)
	}

	written()
	e.underSystemd = true
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != newServerBinary {
		t.Fatalf("cloudfield-server = %q, want the new binary once the write has ended", got)
	}
}

// A copy that needs space freed is tried at maxRetries polls, then recorded
// failed: nothing the server does makes that room.
func TestAScheduledUpdateWhoseDatabaseCopyNeedsSpaceFreedIsRecordedFailed(t *testing.T) {
	const total, memory = uint64(629e9), uint64(29 << 30)
	e := newEnv(t, false)
	e.rel.SetStoreSchema(store.SchemaVersion() + 1)
	e.svc.cfg.Ledger = disk.NewLedger(func() (disk.Usage, error) {
		return disk.Usage{TotalBytes: total, FreeBytes: disk.LinesFor(total, 0, memory).Reclaim + 1}, nil
	}, 0, memory)
	if _, _, err := e.svc.Update(t.Context(), "mem_a",
		protocol.ServerUpdateParams{Version: releaseTagUnderTest, When: protocol.ServerUpdateIdle}); err != nil {
		t.Fatalf("schedule: %v", err)
	}
	for range maxRetries {
		e.svc.Tick(t.Context())
	}
	e.untouched(t)
	state, err := e.db.GetServerUpdate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Pending != nil || state.Last == nil || !strings.Contains(state.Last.Detail, "by deleting sessions you no longer need") {
		t.Fatalf("state = %+v, want the update recorded failed with what to free", state)
	}
}

// `cloudfield-server update` books in a ledger of its own process, which
// the running server's writes are not in. One of them can take the room
// between that check and the copy, so the copy is checked again once the
// server has stopped.
func TestTheCommandChecksItsDatabaseCopyAgainOnceTheServerHasStopped(t *testing.T) {
	const total, memory = uint64(629e9), uint64(29 << 30)
	line := disk.LinesFor(total, 0, memory).Reclaim
	e := newEnv(t, false)
	e.rel.SetStoreSchema(store.SchemaVersion() + 1)
	var free atomic.Uint64
	free.Store(line + 8<<30)
	plan := stagePlan(e)
	plan.Ledger = disk.NewLedger(func() (disk.Usage, error) {
		return disk.Usage{TotalBytes: total, FreeBytes: free.Load()}, nil
	}, 0, memory)
	staged, err := Stage(t.Context(), plan, releaseTagUnderTest)
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}

	free.Store(line)
	err = staged.Snapshot()
	var short *disk.Shortage
	if !errors.As(err, &short) || short.Booked != 0 || short.Short() != short.Need || !strings.Contains(err.Error(), "The room was taken after the first check, and no copy was made. Free ") {
		t.Fatalf("the copy after a server write took its room = %v, want it refused", err)
	}
	if _, err = os.Stat(staged.SnapshotFile()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused copy was written: %v", err)
	}

	free.Store(line + short.Need)
	if err = staged.Snapshot(); err != nil {
		t.Fatalf("the copy with exactly its room: %v", err)
	}
	if _, err = os.Stat(staged.SnapshotFile()); err != nil {
		t.Fatalf("the copy: %v", err)
	}
}
