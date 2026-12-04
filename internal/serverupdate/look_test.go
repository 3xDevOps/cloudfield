package serverupdate

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/selfupdate/releasetest"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const nightlyPointerPath = "/releases/download/channels/nightly.json"

// lookEnv is a server on nightly under mode whose first check, run by the
// loop's step, found the running build 412 and nothing newer.
func lookEnv(t *testing.T, mode string) *env {
	t.Helper()
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, mode)
	publishPointer(t, e.rel, "nightly", pointer("nightly", "v0.9.0-nightly.12", 412), releasetest.NightlyKey)
	e.svc.step(t.Context())
	if st := e.svc.current(); st.Error != "" || st.Pointers["nightly"].Build != 412 || !st.NextAt.After(e.now.Add(5*time.Hour)) {
		t.Fatalf("check = %+v, want build 412 accepted and the next check hours away", st)
	}
	e.wantPending(t, "", "")
	return e
}

// advance moves the clock in 30-second steps up to d, running the loop's
// step at each, until stop reports true. It returns the time taken.
func (e *env) advance(t *testing.T, d time.Duration, stop func() bool) time.Duration {
	t.Helper()
	start := e.now
	for e.now.Sub(start) < d {
		e.now = e.now.Add(30 * time.Second)
		e.svc.step(t.Context())
		if stop() {
			break
		}
	}
	return e.now.Sub(start)
}

// A nightly published hours before the next full check is scheduled within
// one look, and applied by the next Tick.
func TestAutomaticUpdatesTakeANewReleaseWithinALook(t *testing.T) {
	for _, mode := range []string{store.AutoUpdateIdle, store.AutoUpdateAvailable} {
		t.Run(mode, func(t *testing.T) {
			e := lookEnv(t, mode)
			bound := lookEvery + lookEvery/10
			if wake := e.svc.wakeAt(t.Context()).Sub(e.now); wake > bound {
				t.Fatalf("the loop wakes in %s, want within %s", wake, bound)
			}
			publishPointer(t, e.rel, "nightly", pointer("nightly", "v0.9.0-nightly.13", 413), releasetest.NightlyKey)
			took := e.advance(t, 2*bound, func() bool { return e.pending(t) != nil })
			if took > bound+30*time.Second {
				t.Fatalf("pending after %s (%+v), want it within %s", took, e.pending(t), bound)
			}
			e.wantPending(t, "v0.9.0-nightly.13", ServerActor)
			e.underSystemd = true
			e.svc.Tick(t.Context())
			if got := e.read(t, e.self); got != newServerBinary {
				t.Fatal("the scheduled update did not apply")
			}
		})
	}
}

// With automatic updates off nothing fetches the pointer between full
// checks.
func TestAutomaticUpdatesOffDoesNotLook(t *testing.T) {
	e := lookEnv(t, store.AutoUpdateOff)
	if next := e.svc.current().NextAt; !e.svc.wakeAt(t.Context()).Equal(next) {
		t.Fatalf("the loop wakes at %s, want the next check at %s", e.svc.wakeAt(t.Context()), next)
	}
	before := e.rel.Requests(nightlyPointerPath)
	publishPointer(t, e.rel, "nightly", pointer("nightly", "v0.9.0-nightly.13", 413), releasetest.NightlyKey)
	e.advance(t, 30*time.Minute, func() bool { return false })
	if got := e.rel.Requests(nightlyPointerPath) - before; got != 0 {
		t.Fatalf("%d pointer requests between checks, want none", got)
	}
	if st := e.status(t); st.Prompt != "" {
		t.Fatalf("prompt = %q, want none before the next full check", st.Prompt)
	}
}

// A look that finds the mark the last check accepted runs no check.
func TestLookAtAnUnmovedPointerRunsNoCheck(t *testing.T) {
	e := lookEnv(t, store.AutoUpdateAvailable)
	checked := e.svc.current().CheckedAt
	before := e.rel.Requests(nightlyPointerPath)
	e.advance(t, 2*lookEvery+lookEvery/5, func() bool { return false })
	if looks := e.rel.Requests(nightlyPointerPath) - before; looks < 2 || looks > 3 {
		t.Fatalf("%d pointer requests in %s, want one per look, 2 or 3", looks, 2*lookEvery+lookEvery/5)
	}
	if got := e.svc.current().CheckedAt; !got.Equal(checked) {
		t.Fatalf("checked at %s, want no check after %s", got, checked)
	}
}

// A release a look's check accepted while another was pending is taken by
// a later look once that one has applied, not at the next full check.
func TestLookTakesAnAcceptedReleaseOnceThePendingOneApplied(t *testing.T) {
	e := lookEnv(t, store.AutoUpdateIdle)
	bound := lookEvery + lookEvery/10
	e.busy = domain.ServerBusy{Runs: 1}
	publishPointer(t, e.rel, "nightly", pointer("nightly", "v0.9.0-nightly.13", 413), releasetest.NightlyKey)
	e.advance(t, 2*bound, func() bool { return e.pending(t) != nil })
	e.wantPending(t, "v0.9.0-nightly.13", ServerActor)
	publishPointer(t, e.rel, "nightly", pointer("nightly", "v0.9.0-nightly.14", 414), releasetest.NightlyKey)
	e.advance(t, 2*bound, func() bool { return e.svc.current().Pointers["nightly"].Build == 414 })
	if st := e.svc.current(); st.Pointers["nightly"].Build != 414 || st.LatestVersion != "v0.9.0-nightly.14" {
		t.Fatalf("check = %+v, want nightly.14 accepted", st)
	}
	e.wantPending(t, "v0.9.0-nightly.13", ServerActor)

	e.busy, e.underSystemd = domain.ServerBusy{}, true
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != newServerBinary {
		t.Fatal("nightly.13 did not apply")
	}
	rec, err := loadRecord(e.state)
	if err != nil || rec == nil {
		t.Fatalf("swap record = %+v (%v), want one", rec, err)
	}
	e.svc.release()
	setRunning(t, "v0.9.0-nightly.13", 413, 0)
	e.svc = e.restart(t)
	if err = (&Trial{dir: e.state, rec: rec}).Commit(t.Context(), e.db, e.bus); err != nil {
		t.Fatal(err)
	}
	e.wantPending(t, "", "")

	took := e.advance(t, 2*bound, func() bool { return e.pending(t) != nil })
	if took > bound+30*time.Second {
		t.Fatalf("pending after %s (%+v), want nightly.14 within %s", took, e.pending(t), bound)
	}
	e.wantPending(t, "v0.9.0-nightly.14", ServerActor)
}
