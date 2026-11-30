package serverupdate

import (
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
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
				"Cloudfield data filesystem has 56908316673 free bytes, 0 of them booked by writes under way; the database copy an update rolls back to needs ",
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

// The room the copy is checked against leaves out what writes under way
// have yet to take, so a write that ends minutes later can refuse it. A
// scheduled update refused that way stays pending for the next idle poll.
func TestAScheduledUpdateRefusedForItsDatabaseCopyIsTriedAgain(t *testing.T) {
	const total, memory = uint64(629e9), uint64(29 << 30)
	line := disk.LinesFor(total, 0, memory).Reclaim
	e := newEnv(t, false)
	e.rel.SetStoreSchema(store.SchemaVersion() + 1)
	ledger := disk.NewLedger(func() (disk.Usage, error) {
		return disk.Usage{TotalBytes: total, FreeBytes: line + 8<<30}, nil
	}, 0, memory)
	e.svc.cfg.Ledger = ledger
	if _, _, err := e.svc.Update(t.Context(), "mem_a",
		protocol.ServerUpdateParams{Version: releaseTagUnderTest, When: protocol.ServerUpdateIdle}); err != nil {
		t.Fatalf("schedule: %v", err)
	}
	written, err := ledger.Book(disk.Optional, 8<<30, "a cache publication")
	if err != nil {
		t.Fatal(err)
	}

	e.svc.Tick(t.Context())
	e.untouched(t)
	state, err := e.db.GetServerUpdate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Pending == nil || state.Last != nil {
		t.Fatalf("state = %+v, want the update still pending while another write holds the room", state)
	}

	written()
	e.underSystemd = true
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != newServerBinary {
		t.Fatalf("aether-server = %q, want the new binary once the write has ended", got)
	}
}
