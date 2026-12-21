package fleetlink

import (
	"context"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
)

// undecodable is a 200 that arrives whole and is no report reply.
func undecodable(fleet.Report) (int, any) {
	return http.StatusOK, map[string]any{"orders": map[string]any{}}
}

func tookUnread(since time.Time) func(Status) bool {
	return func(s Status) bool {
		return s.Accepted && s.Error == "" && strings.Contains(s.Unapplied, "orders") && !s.AcceptedAt.Before(since)
	}
}

// A reply that does not decode is a report the service took and a reply
// this machine did not read to the end: it ends LocalReady until one is,
// also while the service does not answer and in a Serve started by then.
func TestAReplyThatDoesNotDecodeEndsLocalReadyUntilOneIsRead(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var before told
	stop := serveKeys(t, dir, Options{LocalReady: before.ready})
	wantTold(t, &before, "ready")

	since := time.Now().UTC()
	var first atomic.Uint64
	f.answerWith(func(r fleet.Report) (int, any) {
		first.CompareAndSwap(0, r.Seq)
		return undecodable(r)
	})
	wantTold(t, &before, "ready", "not ready")
	waitStatus(t, dir, "the report taken with a reply that does not decode", tookUnread(since))
	moreReports(t, f)

	f.answerWith(noAnswer)
	waitStatus(t, dir, "a ready report the service did not answer, after the one it took", func(s Status) bool {
		return s.State == fleet.StateReady && !s.Accepted && s.Error != "" && !s.AcceptedAt.Before(since) && s.UpdatedAt.After(s.AcceptedAt)
	})
	moreReports(t, f)
	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	wantTold(t, &before, "ready", "not ready")
	j, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !j.Unsettled || j.AckSeq >= first.Load() {
		t.Fatalf("on disk: unsettled %v, acknowledged %d with no reply read since the one to %d", j.Unsettled, j.AckSeq, first.Load())
	}

	var said told
	serveKeys(t, dir, Options{LocalReady: said.ready})
	moreReports(t, f)
	if got := said.all(); len(got) != 0 {
		t.Fatalf("told %q after a restart, want nothing", got)
	}
	f.answerWith(nil)
	wantTold(t, &said, "ready")
}

// What a reply that does not decode ended is not lost with a Serve that
// could not write it: the Serve that follows does not tell LocalReady
// until this machine reads a reply to the end.
func TestAReplyThatDoesNotDecodeAndCouldNotBeWrittenOutlivesARestart(t *testing.T) {
	shortIntervals(t)
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var before told
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), dir, Options{Machine: testMachine(t, dir, time.Millisecond), LocalReady: before.ready,
			VMs:      func(context.Context) (int, error) { return 0, nil },
			Released: func() error { return nil },
			Capacity: func() (int, uint64, uint64) { return 96, 768 << 30, 2 << 40 }})
	}()
	wantTold(t, &before, "ready")
	var onDisk []byte
	f.answerWith(func(r fleet.Report) (int, any) {
		if onDisk == nil {
			var err error
			if onDisk, err = os.ReadFile(joinedPath(dir)); err != nil {
				t.Error(err)
			}
			obstruct(t, joinedPath(dir))
		}
		return undecodable(r)
	})
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Serve went on with a file it cannot write")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Serve to end")
	}
	wantTold(t, &before, "ready", "not ready")

	f.answerWith(noAnswer)
	if err := os.RemoveAll(joinedPath(dir)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(joinedPath(dir), onDisk, 0o600); err != nil {
		t.Fatal(err)
	}
	var said told
	serveKeys(t, dir, Options{LocalReady: said.ready})
	moreReports(t, f)
	if got := said.all(); len(got) != 0 {
		t.Fatalf("told %q after a restart, want nothing", got)
	}
	f.answerWith(nil)
	wantTold(t, &said, "ready")
}

// A denial keeps when the service last took a report, and a report it
// takes after the denial with a reply that does not decode does not bring
// LocalReady back.
func TestAReplyThatDoesNotDecodeAfterADenialDoesNotBringLocalReadyBack(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var said told
	serveKeys(t, dir, Options{LocalReady: said.ready})
	wantTold(t, &said, "ready")
	waitStatus(t, dir, "a report the service took", func(s Status) bool { return s.Accepted })
	taken, err := ReadStatus(dir)
	if err != nil {
		t.Fatal(err)
	}

	f.answerWith(denied)
	wantTold(t, &said, "ready", "not ready")
	waitStatus(t, dir, "the denial in the status file, with the last report taken", func(s Status) bool {
		return strings.Contains(s.Error, "HTTP 403") && !s.Accepted && !s.AcceptedAt.Before(taken.AcceptedAt) && s.UpdatedAt.After(s.AcceptedAt)
	})

	since := time.Now().UTC()
	f.answerWith(undecodable)
	waitStatus(t, dir, "the report taken with a reply that does not decode", tookUnread(since))
	moreReports(t, f)
	wantTold(t, &said, "ready", "not ready")

	f.answerWith(nil)
	wantTold(t, &said, "ready", "not ready", "ready")
}

// A drain order refused because this machine serves another is a drain
// order that was not marked: once the drain it serves is over, LocalReady
// stays ended until a reply is read to the end, and the order is taken
// when it comes again.
func TestADrainOrderRefusedForAnotherKeepsLocalReadyEnded(t *testing.T) {
	f := newFakeFleet(t)
	first := f.drainOrder(f.placement, "order-1", nil)
	second := f.drainOrder(f.placement, "order-2", nil)
	other := func(fleet.Report) (int, any) { return http.StatusOK, fleet.ReportReply{Orders: []string{second}} }
	f.answer = func(r fleet.Report) (int, any) {
		if r.Seq == 1 {
			return http.StatusOK, fleet.ReportReply{Orders: []string{first}}
		}
		return other(r)
	}
	dir := joinTest(t, f)
	var said told
	serveKeys(t, dir, Options{LocalReady: said.ready})
	waitStatus(t, dir, "the second order in the status file", func(s Status) bool { return strings.Contains(s.Unapplied, "order-2") })

	// No reply is being applied once a report went unanswered.
	f.answerWith(noAnswer)
	waitStatus(t, dir, "a report the service did not answer", func(s Status) bool { return !s.Accepted && s.Error != "" })
	if err := os.Remove(drainPath(dir)); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, dir, "a ready report the service did not answer", func(s Status) bool { return s.State == fleet.StateReady && !s.Accepted })
	moreReports(t, f)
	if got := said.all(); len(got) != 0 {
		t.Fatalf("told %q, want nothing", got)
	}

	f.answerWith(other)
	waitReport(t, f, "the second drain reported", func(r fleet.Report) bool { return r.State == fleet.StateDrained && r.OrderID == "order-2" })
	if got := said.all(); len(got) != 0 {
		t.Fatalf("told %q, want nothing", got)
	}
}
