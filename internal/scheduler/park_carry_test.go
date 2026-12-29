package scheduler

import (
	"crypto/sha256"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A release that is not timed drops the images a verified carry replaced,
// as a timed one does, whether a person or the idle rule released it. A
// check that only returned nil proves nothing and keeps every image. An
// image no guest could read and another checkout's image always stay.
func TestAVerifiedCarryOnAnyReleaseDropsTheImagesItReplaced(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		idle   bool
		verify error
	}{
		{"a person's release", false, nil},
		{"an idle release", true, nil},
		{"a carry that was not verified", false, errors.New("gitengine: no carry check for checkout")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var parks *store.DB
			e := newReportingEnv(t, func(cfg *Config) {
				cfg.RunReleaseAfter = time.Hour
				cfg.captureAnswer = 50 * time.Millisecond
				db, err := store.OpenDurable(filepath.Join(filepath.Dir(cfg.StateDir), "cloudfield.db"))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = db.Close() })
				parks = db
				cfg.WorkProof = releaseWork{git: parkGit{verify: tc.verify}, parks: db, db: cfg.Store, budget: time.Minute}
			})
			ctx := t.Context()
			run := e.idleSession(t)
			e.sched.mu.Lock()
			e.sched.parks = parks
			e.sched.mu.Unlock()
			objects, err := artifact.OpenLocal(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now().UTC()
			park := func(key domain.RunID, wake uint64, data string, readable bool) artifact.Receipt {
				t.Helper()
				p := artifact.Park{
					Point:    artifact.Point{Capture: artifact.Capture{Run: run.ID, At: at.Add(time.Duration(wake) * time.Minute), Wake: wake}, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))},
					Checkout: key, Reason: "carry failed", Readable: readable,
				}
				receipt, parkErr := parks.ParkCheckout(ctx, objects, p, strings.NewReader(data))
				if parkErr != nil {
					t.Fatal(parkErr)
				}
				return receipt
			}
			a := park(run.ID, 1, "first image", true)
			unreadable := park(run.ID, 2, "image no guest read", false)
			b := park(run.ID, 3, "second image", true)
			unrelated := park(run.ID+"-r9", 3, "image of a checkout the session no longer has", true)
			if err = parks.SelectParks(ctx, run.ID, 0, 3, []domain.RunID{run.ID}, []artifact.Receipt{b}); err != nil {
				t.Fatal(err)
			}

			if tc.idle {
				e.unused(run.ID)
				e.releasePasses(t, run.ID)
			} else if err = e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
			e.waitReleased(t, run.ID)

			roots, err := parks.RecoveryManifests(ctx)
			if err != nil {
				t.Fatal(err)
			}
			live := make(map[artifact.Digest]bool)
			for _, id := range roots {
				live[id] = true
			}
			if !live[unreadable.Manifest] || !live[unrelated.Manifest] {
				t.Fatalf("recovery roots lost a kept image: %v", roots)
			}
			if tc.verify != nil {
				if !live[a.Manifest] || !live[b.Manifest] {
					t.Fatalf("an unverified carry dropped images: %v", roots)
				}
				return
			}
			if live[a.Manifest] || live[b.Manifest] {
				t.Fatalf("recovery roots after a verified carry: %v", roots)
			}
			for _, days := range []int{31, 33} {
				if err = objects.Sweep(ctx, time.Now().Add(time.Duration(days)*24*time.Hour), parks.RecoveryManifests); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []artifact.Digest{a.Manifest, b.Manifest, sha256.Sum256([]byte("first image")), sha256.Sum256([]byte("second image"))} {
				if _, err = objects.Get(ctx, id); err == nil {
					t.Fatalf("kept superseded object %x", id)
				}
			}
			for _, id := range []artifact.Digest{unreadable.Manifest, unrelated.Manifest} {
				if _, err = objects.Get(ctx, id); err != nil {
					t.Fatalf("swept a kept image: %v", err)
				}
			}
		})
	}
}
