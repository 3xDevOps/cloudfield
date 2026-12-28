package fleetlink

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	resources "github.com/cloudfield-ai/cloudfield/wire/resources/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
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

// tooLong is a report reply with order in it, sent whole and one byte
// longer than a reply may be.
func tooLong(t *testing.T, order string) whole {
	t.Helper()
	reply := map[string]any{"orders": []string{order}, "pad": ""}
	empty, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	reply["pad"] = strings.Repeat("x", fleet.MaxReply+1-len(empty))
	body, err := json.Marshal(reply)
	if err != nil || len(body) != fleet.MaxReply+1 {
		t.Fatalf("a reply of %d bytes, %v; want %d", len(body), err, fleet.MaxReply+1)
	}
	return body
}

// A 200 longer than a reply may be is a report the service took and a
// reply this machine did not read to the end, as one that does not decode
// is: nothing in it is applied or acknowledged, and it ends LocalReady
// until a reply is read to the end, also while the service does not answer
// and in a Serve started by then.
func TestAReplyLongerThanAReplyMayBeEndsLocalReadyUntilOneIsRead(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	body := tooLong(t, f.drainOrder(f.placement, "order-1", nil))
	var before told
	stop := serveKeys(t, dir, Options{LocalReady: before.ready})
	wantTold(t, &before, "ready")

	since := time.Now().UTC()
	var first atomic.Uint64
	f.answerWith(func(r fleet.Report) (int, any) {
		first.CompareAndSwap(0, r.Seq)
		return http.StatusOK, body
	})
	wantTold(t, &before, "ready", "not ready")
	waitStatus(t, dir, "the report taken with a reply that is too long", func(s Status) bool {
		return s.Accepted && s.Error == "" && strings.Contains(s.Unapplied, "bytes") && !s.AcceptedAt.Before(since)
	})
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
	if mark, markErr := ReadDrain(dir); mark != nil || markErr != nil {
		t.Fatalf("drain mark = %+v, %v; want none, the order was not read", mark, markErr)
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

// LocalReady ends when a reply is known not to be read to the end, or to
// hold a drain order that could not be marked: before the log line that
// says the reply was not applied, and so before the write that follows it.
func TestLocalReadyEndsBeforeAnUnfinishedReplyIsWritten(t *testing.T) {
	for name, decodes := range map[string]bool{
		"a reply that does not decode":        false,
		"a drain order that cannot be marked": true,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleet(t)
			dir := joinTest(t, f)
			var said told
			whenAReplyIsNotApplied(t, func() { said.say("logged") })
			serveKeys(t, dir, Options{LocalReady: said.ready})
			wantTold(t, &said, "ready")
			order := f.drainOrder(f.placement, "order-1", nil)
			f.answerWith(func(r fleet.Report) (int, any) {
				if !decodes {
					return undecodable(r)
				}
				obstruct(t, drainPath(dir))
				return http.StatusOK, fleet.ReportReply{Orders: []string{order}}
			})
			wantTold(t, &said, "ready", "not ready", "logged")
		})
	}
}

// What an unfinished reply ends does not wait for Serve to return: when
// the write after such a reply fails, LocalReady has ended while the
// observer is still stopping.
func TestLocalReadyEndsForAnUnfinishedReplyWhileTheObserverStops(t *testing.T) {
	shortIntervals(t)
	v, dir := newFakeViewer(t)
	o := &fakeObserver{}
	stopping, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	o.reads(func(ctx context.Context) (resources.Sample, error) {
		<-ctx.Done()
		close(stopping)
		<-release
		return resources.Sample{}, ctx.Err()
	})
	var said told
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, dir, Options{Machine: testMachine(t, dir, time.Millisecond), LocalReady: said.ready, Observer: o,
			VMs:      func(context.Context) (int, error) { return 0, nil },
			Released: func() error { return nil },
			Capacity: func() (int, uint64, uint64) { return 96, 768 << 30, 2 << 40 }})
	}()
	ended := sync.OnceValue(func() error {
		cancel()
		unblock()
		return <-done
	})
	t.Cleanup(func() { _ = ended() })
	v.subscription(0).demand(t, 'a', 1, nil)
	waitFor(t, "an observation", func() bool { return o.observed() == 1 })
	wantTold(t, &said, "ready")

	v.answerWith(func(r fleet.Report) (int, any) {
		obstruct(t, joinedPath(dir))
		return undecodable(r)
	})
	select {
	case <-stopping:
	case <-time.After(10 * time.Second):
		t.Fatal("Serve went on with a file it cannot write")
	}
	if got := said.all(); !slices.Equal(got, []string{"ready", "not ready"}) {
		t.Fatalf("told %q while the observer stops, want LocalReady ended by then", got)
	}
	if err := ended(); err == nil {
		t.Fatal("Serve ended with no error for a file it cannot write")
	}
}

// A deny list whose write failed is not handed on before it is on disk. It
// is handed on once a later write holds it, and links open again under it,
// with no further answer from the service. Its reply stays unacknowledged.
func TestADenyListThatCouldNotBeWrittenIsHandedOnOnceItIsOnDisk(t *testing.T) {
	for name, keys := range map[string]*LiveKeys{
		"with keys that did not change": new(LiveKeys),
		"with nothing that holds keys":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleet(t)
			dir := joinTest(t, f)
			writableOnceAReplyIsNotApplied(t, dir)
			list := denyList(t, f.identity, 1, "tabcdefghijkl")
			var answered atomic.Uint64
			f.answer = func(r fleet.Report) (int, any) {
				if !answered.CompareAndSwap(0, r.Seq) {
					return 0, nil
				}
				obstruct(t, joinedPath(dir))
				return http.StatusOK, fleet.ReportReply{Documents: []fleet.Document{{Kind: signed.DenyList, Envelope: list}}}
			}
			var said told
			serveKeys(t, dir, Options{Keys: keys, DenyListPending: said.pending,
				ApplyDenyList: func(_ context.Context, _, _, _, envelope string, _ []ed25519.PublicKey, _ time.Time) error {
					if disk, err := ReadJoined(dir); err != nil || envelope != list || disk.DenyListEnvelope != list {
						t.Errorf("handed on a list, the reply's %v, that is not on disk: %v", envelope == list, err)
					}
					said.say("handed on")
					return nil
				}})
			want := []string{"pending", "settled", "pending", "handed on", "settled"}
			wantTold(t, &said, want...)
			moreReports(t, f)
			wantTold(t, &said, want...)
			joined, err := ReadJoined(dir)
			if err != nil {
				t.Fatal(err)
			}
			if joined.AckSeq >= answered.Load() || joined.DenyListEnvelope != list {
				t.Fatalf("on disk: acknowledged %d with the reply to %d not applied, the reply's list held %v", joined.AckSeq, answered.Load(), joined.DenyListEnvelope == list)
			}
		})
	}
}
