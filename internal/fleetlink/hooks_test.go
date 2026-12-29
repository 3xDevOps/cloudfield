package fleetlink

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// told is what Options.LocalReady and Options.DenyListPending were told,
// in order.
type told struct {
	mu   sync.Mutex
	said []string
}

func (l *told) say(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.said = append(l.said, s)
}

func (l *told) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.said)
}

func (l *told) ready(ready bool) {
	if ready {
		l.say("ready")
	} else {
		l.say("not ready")
	}
}

func (l *told) pending(pending bool) {
	if pending {
		l.say("pending")
	} else {
		l.say("settled")
	}
}

// wantTold waits until l was told exactly want: anything told in between
// that want does not have fails the wait that follows it.
func wantTold(t *testing.T, l *told, want ...string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !slices.Equal(l.all(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("told %q, want %q", l.all(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func noAnswer(fleet.Report) (int, any) { return 0, nil }

func denied(fleet.Report) (int, any) {
	return http.StatusForbidden, fleet.ErrorBody{Error: "denied", Reason: "this worker's certificate was denied"}
}

func waitStatus(t *testing.T, dir, what string, ok func(Status) bool) {
	t.Helper()
	waitFor(t, what, func() bool {
		s, err := ReadStatus(dir)
		return err == nil && ok(s)
	})
}

// moreReports waits for three more reports: enough for one to follow what
// a test just changed.
func moreReports(t *testing.T, f *fakeFleet) {
	t.Helper()
	before := len(f.seen())
	waitFor(t, "more reports", func() bool { return len(f.seen()) >= before+3 })
}

// LocalReady is false until this Serve signs a ready report on its own
// checks: not on what an earlier Serve left in the status file, and not on
// a self-test that passed when the report's own read of the build did not.
// A service that never answers does not hold it back.
func TestLocalReadyIsThisServesOwnChecks(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	f.answerWith(noAnswer)
	if err := writeJSON(statusPath(dir), Status{State: fleet.StateReady, Accepted: true}); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	var fixed atomic.Bool
	m := testMachine(t, dir, time.Millisecond)
	// The self-test's read, the second, passes; the read for each report
	// fails until the binary is fixed.
	m.Build = func() (string, error) {
		if reads.Add(1) == 2 || fixed.Load() {
			return testBuild, nil
		}
		return "", errors.New("the binary is gone")
	}
	var said told
	stop := serveKeys(t, dir, Options{Machine: m, LocalReady: said.ready, DenyListPending: said.pending})
	waitStatus(t, dir, "the report refused for its build", func(s Status) bool { return s.State == fleet.StateRefused && s.Reason == fleet.ReasonBuild })
	wantTold(t, &said, "pending", "settled")

	fixed.Store(true)
	wantTold(t, &said, "pending", "settled", "ready")
	waitStatus(t, dir, "a ready report the service did not answer", func(s Status) bool { return s.State == fleet.StateReady && !s.Accepted && s.Error != "" })

	// A second Serve of this machine is refused, and one of a machine that
	// joined nothing does not start: neither tells anything.
	other := Options{LocalReady: said.ready, DenyListPending: said.pending}
	if err := Serve(context.Background(), dir, other); err == nil {
		t.Fatal("a second Serve of one machine ran")
	}
	if err := Serve(context.Background(), t.TempDir(), other); !errors.Is(err, ErrNotJoined) {
		t.Fatalf("Serve on a machine that joined nothing: %v", err)
	}
	wantTold(t, &said, "pending", "settled", "ready")

	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	wantTold(t, &said, "pending", "settled", "ready", "not ready", "pending")
}

// A check that fails, a drain started on the machine and a drain the fleet
// orders each end LocalReady once, and the end of the first two brings it
// back once. An ordered drain ends it before the rest of its reply is
// handed on.
func TestLocalReadyEndsOnARefusalAndADrain(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var kvm atomic.Pointer[error]
	m := testMachine(t, dir, time.Millisecond)
	m.KVM = func() error {
		if err := kvm.Load(); err != nil {
			return *err
		}
		return nil
	}
	var said told
	var removed sync.Once
	stop := serveKeys(t, dir, Options{Machine: m, LocalReady: said.ready,
		RemoveTeam: func(context.Context, string, string, string, string, []ed25519.PublicKey, time.Time) error {
			removed.Do(func() { said.say("removal handed on") })
			return nil
		}})
	want := []string{"ready"}
	wantTold(t, &said, want...)

	if _, err := StartDrain(dir, Drain{Since: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	want = append(want, "not ready")
	wantTold(t, &said, want...)
	if _, err := StopDrain(dir); err != nil {
		t.Fatal(err)
	}
	want = append(want, "ready")
	wantTold(t, &said, want...)

	off := errors.New("/dev/kvm is gone")
	kvm.Store(&off)
	want = append(want, "not ready")
	wantTold(t, &said, want...)
	waitReport(t, f, "the refusal reported", func(r fleet.Report) bool { return r.State == fleet.StateRefused })
	kvm.Store(nil)
	want = append(want, "ready")
	wantTold(t, &said, want...)

	orders := []string{f.drainOrder(f.placement, "order-1", nil), f.removeTeamOrder(nil)}
	f.answerWith(func(fleet.Report) (int, any) { return http.StatusOK, fleet.ReportReply{Orders: orders} })
	want = append(want, "not ready", "removal handed on")
	wantTold(t, &said, want...)
	waitReport(t, f, "the ordered drain reported", func(r fleet.Report) bool { return r.OrderID == "order-1" })
	moreReports(t, f)
	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	wantTold(t, &said, want...)
}

// An HTTP 403, also one cut short, ends LocalReady until the service takes
// a report: not when the worker tries again, and not when the service
// stops answering after it.
func TestADenialEndsLocalReadyUntilAReportIsTaken(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var said told
	// The status file has the denial only after LocalReady ended: the
	// wait before the next report does not come first.
	serveKeys(t, dir, Options{LocalReady: func(ready bool) {
		if s, err := ReadStatus(dir); !ready && (err != nil || strings.Contains(s.Error, "HTTP 403")) {
			t.Errorf("told not ready with status %+v, %v; want it told before the denial is written there", s, err)
		}
		said.ready(ready)
	}})
	wantTold(t, &said, "ready")

	f.answerWith(func(fleet.Report) (int, any) { return http.StatusForbidden, cutShort{} })
	wantTold(t, &said, "ready", "not ready")
	waitStatus(t, dir, "the denial in the status file", func(s Status) bool { return strings.Contains(s.Error, "HTTP 403") })
	moreReports(t, f)

	f.answerWith(noAnswer)
	waitStatus(t, dir, "a ready report the service did not answer", func(s Status) bool {
		return s.State == fleet.StateReady && !s.Accepted && s.Error != "" && !strings.Contains(s.Error, "HTTP 403")
	})
	moreReports(t, f)
	wantTold(t, &said, "ready", "not ready")

	f.answerWith(nil)
	wantTold(t, &said, "ready", "not ready", "ready")
}

// The report the service takes after a denial does not bring LocalReady
// back when a drain began by then: nothing is told at all.
func TestATakenReportDoesNotBringLocalReadyBackIntoADrain(t *testing.T) {
	for name, ordered := range map[string]bool{
		"its reply orders the drain":                                true,
		"the drain begins on the machine while the service answers": false,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleet(t)
			f.answer = denied
			dir := joinTest(t, f)
			var said told
			stop := serveKeys(t, dir, Options{LocalReady: said.ready})
			waitStatus(t, dir, "a ready report that was denied", func(s Status) bool { return s.State == fleet.StateReady && strings.Contains(s.Error, "HTTP 403") })
			order := f.drainOrder(f.placement, "order-1", nil)
			f.answerWith(func(fleet.Report) (int, any) {
				if ordered {
					return http.StatusOK, fleet.ReportReply{Orders: []string{order}}
				}
				if _, err := StartDrain(dir, Drain{Since: time.Now().UTC()}); err != nil {
					t.Error(err)
				}
				return http.StatusOK, fleet.ReportReply{}
			})
			waitReport(t, f, "the drain reported", func(r fleet.Report) bool { return r.State == fleet.StateDrained })
			moreReports(t, f)
			if err := stop(); err != nil {
				t.Fatalf("Serve: %v", err)
			}
			if got := said.all(); len(got) != 0 {
				t.Fatalf("told %q, want nothing", got)
			}
		})
	}
}

func denyList(t *testing.T, key ed25519.PrivateKey, seq uint64, teams ...string) string {
	t.Helper()
	return mustSign(t, key, signed.DenyList, fleet.DenyList{Version: 1, Operator: testOperator, CellID: testCell, Seq: seq,
		IssuedAt: signed.At(time.Now()), Controllers: []string{}, Workers: []string{}, Teams: teams})
}

func holdDenyList(t *testing.T, dir, list string) {
	t.Helper()
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = joined.addDenyList(list, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = joined.save(dir); err != nil {
		t.Fatal(err)
	}
}

// keyed tells l what the hooks were told with the number of identity keys
// keys answered with at that time.
func keyed(l *told, keys *LiveKeys, what string) {
	l.say(fmt.Sprintf("%s with %d keys", what, len(keys.Identity(time.Now()))))
}

// tellPending is an Options.DenyListPending that tells l, with the keys.
func tellPending(l *told, keys *LiveKeys) func(bool) {
	return func(pending bool) {
		if pending {
			keyed(l, keys, "pending")
		} else {
			keyed(l, keys, "settled")
		}
	}
}

// DenyListPending is true before a starting Serve answers with any key,
// and false once what takes deny lists took the list held: not while that
// fails, with or without an answer from the service, and never when
// nothing takes the list held. It is true again when Serve returns.
func TestDenyListPendingAtTheStart(t *testing.T) {
	notTaken := errors.New("the links are still open")
	for name, c := range map[string]struct{ held, taker bool }{
		"no list held":                   {false, false},
		"a list held":                    {true, true},
		"a list held that nothing takes": {true, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleet(t)
			dir := joinTest(t, f)
			f.answerWith(noAnswer)
			if c.held {
				holdDenyList(t, dir, denyList(t, f.identity, 4))
			}
			keys := new(LiveKeys)
			var said told
			var handed atomic.Int32
			var fail atomic.Pointer[error]
			fail.Store(&notTaken)
			opts := Options{Keys: keys, DenyListPending: tellPending(&said, keys)}
			if c.taker {
				opts.ApplyDenyList = func(context.Context, string, string, string, string, []ed25519.PublicKey, time.Time) error {
					if got := said.all(); !strings.HasPrefix(got[len(got)-1], "pending") {
						t.Errorf("the list was handed on after %q, want while pending", got)
					}
					handed.Add(1)
					if err := fail.Load(); err != nil {
						return *err
					}
					return nil
				}
			}
			want := []string{"pending with 0 keys"}
			if !c.held {
				want = append(want, "settled with 1 keys")
			}
			stop := serveKeys(t, dir, opts)
			// The service does not answer: the list held is not tried again.
			waitStatus(t, dir, "a ready report the service did not answer", func(s Status) bool { return s.State == fleet.StateReady && !s.Accepted })
			wantTold(t, &said, want...)
			// It answers, and what takes the list still fails.
			f.answerWith(nil)
			if c.taker {
				waitFor(t, "the list handed on with each reply", func() bool { return handed.Load() >= 3 })
				wantTold(t, &said, want...)
				if joined, err := ReadJoined(dir); err != nil || joined.AckSeq != 0 {
					t.Fatalf("acknowledged %d with the list not taken, %v", joined.AckSeq, err)
				}
				want = append(want, "settled with 1 keys")
			}
			fail.Store(nil)
			waitReport(t, f, "replies acknowledged", func(r fleet.Report) bool { return r.AckSeq >= 2 })
			wantTold(t, &said, want...)
			if err := stop(); err != nil {
				t.Fatalf("Serve: %v", err)
			}
			if len(want) > 1 {
				want = append(want, "pending with 1 keys")
			}
			wantTold(t, &said, want...)
		})
	}
}

// A reply with another list than the one held makes DenyListPending true
// before the keys of the same reply are answered with, and false once the
// list was taken. The list held, sent again, tells nothing.
func TestDenyListPendingCoversAListAndTheKeysOfItsReply(t *testing.T) {
	f := newFakeFleet(t)
	rotated := testKey(6)
	list := denyList(t, rotated, 1, "tabcdefghijkl")
	certificate := f.keyCertificate(fleet.PurposeIdentity, 2, rotated)
	f.answer = func(fleet.Report) (int, any) {
		return http.StatusOK, fleet.ReportReply{Documents: []fleet.Document{
			{Kind: signed.DenyList, Envelope: list},
			{Kind: signed.KeyCertificate, Envelope: certificate},
		}}
	}
	dir := joinTest(t, f)
	keys := new(LiveKeys)
	var said told
	serveKeys(t, dir, Options{Keys: keys,
		DenyListPending: tellPending(&said, keys),
		ApplyDenyList: func(context.Context, string, string, string, string, []ed25519.PublicKey, time.Time) error {
			keyed(&said, keys, "handed on")
			return nil
		}})
	want := []string{"pending with 0 keys", "settled with 1 keys", "pending with 1 keys", "handed on with 2 keys", "settled with 2 keys"}
	wantTold(t, &said, want...)
	waitReport(t, f, "the list sent again and acknowledged", func(r fleet.Report) bool { return r.AckSeq >= 3 })
	wantTold(t, &said, want...)
}

// DenyListPending stays true while a newer list is not taken, across the
// replies that follow, and while it is not on disk. A list this worker
// refuses leaves it as it was once the reply is done.
func TestDenyListPendingUntilTheListIsOnDiskAndTaken(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	first, second, third := denyList(t, f.identity, 1), denyList(t, f.identity, 2), denyList(t, f.identity, 3)
	start := func(said *told, taker bool) (w *worker, fail *error) {
		t.Helper()
		joined, err := ReadJoined(dir)
		if err != nil {
			t.Fatal(err)
		}
		key, err := loadKey(dir)
		if err != nil {
			t.Fatal(err)
		}
		fail = new(error)
		w = &worker{dataDir: dir, joined: joined, key: key, opts: Options{DenyListPending: said.pending}}
		if taker {
			w.opts.ApplyDenyList = func(context.Context, string, string, string, string, []ed25519.PublicKey, time.Time) error {
				said.say("handed on")
				return *fail
			}
		}
		w.denyListOwed = taker && joined.DenyListEnvelope != ""
		w.setPending(true)
		return w, fail
	}
	take := func(w *worker, lists ...string) error {
		t.Helper()
		var reply fleet.ReportReply
		for _, l := range lists {
			reply.Documents = append(reply.Documents, fleet.Document{Kind: signed.DenyList, Envelope: l})
		}
		_, err := w.apply(context.Background(), reply, time.Now())
		return err
	}
	check := func(said *told, want ...string) {
		t.Helper()
		if got := said.all(); !slices.Equal(got, want) {
			t.Fatalf("told %q, want %q", got, want)
		}
		said.mu.Lock()
		said.said = nil
		said.mu.Unlock()
	}

	var said told
	w, fail := start(&said, true)
	if err := take(w); err != nil {
		t.Fatal(err)
	}
	check(&said, "pending", "settled")
	if err := take(w, first); err != nil {
		t.Fatal(err)
	}
	check(&said, "pending", "handed on", "settled")
	if err := take(w, first); err != nil {
		t.Fatal(err)
	}
	check(&said)

	// Another signed list under the number held is refused, and the list
	// held is still the one that was taken.
	if err := take(w, denyList(t, f.identity, 1, "tabcdefghijkl")); err == nil {
		t.Fatal("another list under the number held was taken")
	}
	check(&said, "pending", "settled")

	*fail = errors.New("the links are still open")
	if err := take(w, second); !errors.Is(err, *fail) {
		t.Fatalf("a list that was not taken = %v", err)
	}
	if err := take(w); !errors.Is(err, *fail) {
		t.Fatalf("a reply while the list is owed = %v", err)
	}
	if err := take(w, second); !errors.Is(err, *fail) {
		t.Fatalf("the list sent again while it is owed = %v", err)
	}
	check(&said, "pending", "handed on", "handed on", "handed on")
	*fail = nil
	if err := take(w); err != nil {
		t.Fatal(err)
	}
	check(&said, "handed on", "settled")

	// The worker's file cannot be replaced: the list is not on disk, and
	// is neither handed on nor settled.
	if err := os.Remove(joinedPath(dir)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(joinedPath(dir), "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := take(w, third); err == nil {
		t.Fatal("a list that could not be written was acknowledged")
	}
	check(&said, "pending")

	// With nothing to take deny lists, a list that arrives is held and
	// never settled.
	other := joinTest(t, f)
	dir = other
	w, _ = start(&said, false)
	if err := take(w); err != nil {
		t.Fatal(err)
	}
	check(&said, "pending", "settled")
	if err := take(w, first); err != nil {
		t.Fatal(err)
	}
	if err := take(w); err != nil {
		t.Fatal(err)
	}
	check(&said, "pending")
}

// obstruct puts a directory where the file at path is written, so that it
// can be neither replaced nor read.
func obstruct(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Error(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "in-the-way"), 0o700); err != nil {
		t.Error(err)
	}
}

// A drain order this machine checked and could not record ends Serve with
// LocalReady never told, also when it came with the report the service
// took after a denial.
func TestADrainOrderThatCannotBeRecordedDoesNotBringLocalReadyBack(t *testing.T) {
	shortIntervals(t)
	f := newFakeFleet(t)
	f.answer = denied
	dir := joinTest(t, f)
	var said told
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), dir, Options{Machine: testMachine(t, dir, time.Millisecond), LocalReady: said.ready,
			VMs:      func(context.Context) (int, error) { return 0, nil },
			Released: func() error { return nil },
			Capacity: func() (int, uint64, uint64) { return 96, 768 << 30, 2 << 40 }})
	}()
	waitStatus(t, dir, "a ready report that was denied", func(s Status) bool { return s.State == fleet.StateReady && strings.Contains(s.Error, "HTTP 403") })
	order := f.drainOrder(f.placement, "order-1", nil)
	f.answerWith(func(fleet.Report) (int, any) {
		obstruct(t, joinedPath(dir))
		return http.StatusOK, fleet.ReportReply{Orders: []string{order}}
	})
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Serve went on with a file it cannot write")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Serve to end")
	}
	if got := said.all(); len(got) != 0 {
		t.Fatalf("told %q, want nothing", got)
	}
}

// A drain order this machine checked and could not mark keeps LocalReady
// ended while the service does not answer, with no mark on the machine,
// also in a Serve started by then.
func TestADrainOrderThatCannotBeMarkedKeepsLocalReadyEnded(t *testing.T) {
	f := newFakeFleet(t)
	f.answer = denied
	dir := joinTest(t, f)
	var said told
	stop := serveKeys(t, dir, Options{LocalReady: said.ready})
	waitStatus(t, dir, "a ready report that was denied", func(s Status) bool { return s.State == fleet.StateReady && strings.Contains(s.Error, "HTTP 403") })
	order := f.drainOrder(f.placement, "order-1", nil)
	f.answerWith(func(fleet.Report) (int, any) {
		obstruct(t, drainPath(dir))
		return http.StatusOK, fleet.ReportReply{Orders: []string{order}}
	})
	waitStatus(t, dir, "the order that was not applied", func(s Status) bool { return s.Accepted && s.Unapplied != "" })
	f.answerWith(noAnswer)
	if err := os.RemoveAll(drainPath(dir)); err != nil {
		t.Fatal(err)
	}
	unanswered := func(s Status) bool { return s.State == fleet.StateReady && !s.Accepted }
	waitStatus(t, dir, "a ready report the service did not answer", unanswered)
	moreReports(t, f)
	if got := said.all(); len(got) != 0 {
		t.Fatalf("told %q, want nothing", got)
	}
	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if err := os.Remove(statusPath(dir)); err != nil {
		t.Fatal(err)
	}
	serveKeys(t, dir, Options{LocalReady: said.ready})
	waitStatus(t, dir, "a ready report the service did not answer after a restart", unanswered)
	moreReports(t, f)
	if got := said.all(); len(got) != 0 {
		t.Fatalf("told %q after a restart, want nothing", got)
	}
	// The order comes again and is marked.
	f.answerWith(func(fleet.Report) (int, any) { return http.StatusOK, fleet.ReportReply{Orders: []string{order}} })
	waitReport(t, f, "the drain reported", func(r fleet.Report) bool { return r.State == fleet.StateDrained && r.OrderID == "order-1" })
	if got := said.all(); len(got) != 0 {
		t.Fatalf("told %q, want nothing", got)
	}
}

// A denial is this join's, not one Serve's: a Serve started after it does
// not tell LocalReady while the service does not answer, and tells it once
// the service takes a report.
func TestADenialOutlivesARestart(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var before told
	stop := serveKeys(t, dir, Options{LocalReady: before.ready})
	wantTold(t, &before, "ready")
	f.answerWith(denied)
	wantTold(t, &before, "ready", "not ready")
	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	f.answerWith(noAnswer)
	var said told
	serveKeys(t, dir, Options{LocalReady: said.ready})
	waitStatus(t, dir, "a ready report the service did not answer", func(s Status) bool {
		return s.State == fleet.StateReady && !s.Accepted && !strings.Contains(s.Error, "HTTP 403")
	})
	moreReports(t, f)
	if got := said.all(); len(got) != 0 {
		t.Fatalf("told %q after a restart, want nothing", got)
	}
	f.answerWith(nil)
	wantTold(t, &said, "ready")
}

// The keys and the deny list of one reply reach the disk in one write: no
// start finds the reply's keys with the list before it.
func TestTheKeysAndTheDenyListOfAReplyAreWrittenTogether(t *testing.T) {
	f := newFakeFleet(t)
	rotated := testKey(6)
	reply := fleet.ReportReply{Documents: []fleet.Document{
		{Kind: signed.KeyCertificate, Envelope: f.keyCertificate(fleet.PurposeIdentity, 2, rotated)},
		{Kind: signed.DenyList, Envelope: denyList(t, rotated, 1, "tabcdefghijkl")},
	}}
	for range 20 {
		dir := joinTest(t, f)
		joined, err := ReadJoined(dir)
		if err != nil {
			t.Fatal(err)
		}
		key, err := loadKey(dir)
		if err != nil {
			t.Fatal(err)
		}
		held := len(joined.KeyCertificates)
		keys := new(LiveKeys)
		keys.hold(&joined.trust)
		w := &worker{dataDir: dir, joined: joined, key: key, opts: Options{Keys: keys,
			ApplyDenyList: func(context.Context, string, string, string, string, []ed25519.PublicKey, time.Time) error {
				return nil
			}}}
		stop, apart := make(chan struct{}), make(chan bool, 1)
		go func() {
			for {
				select {
				case <-stop:
					apart <- false
					return
				default:
				}
				if disk, readErr := ReadJoined(dir); readErr == nil && len(disk.KeyCertificates) > held && disk.DenyListEnvelope == "" {
					apart <- true
					return
				}
			}
		}()
		_, err = w.apply(context.Background(), reply, time.Now())
		close(stop)
		if err != nil {
			t.Fatal(err)
		}
		if <-apart {
			t.Fatal("the reply's keys were on disk without its deny list")
		}
		if disk, readErr := ReadJoined(dir); readErr != nil || len(disk.KeyCertificates) != held+1 || disk.DenyListEnvelope == "" {
			t.Fatalf("on disk after the reply: %d key certificates, a deny list %v, %v", len(disk.KeyCertificates), disk.DenyListEnvelope != "", readErr)
		}
	}
}

// LocalReady ends when a check is seen to fail, before the report of it is
// put together: what a report reads may take time.
func TestLocalReadyEndsBeforeTheReportOfAFailureIsMade(t *testing.T) {
	failed := errors.New("failed for the test")
	for name, late := range map[string]bool{
		"the self-test fails":                       false,
		"only the report's read of the build fails": true,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleet(t)
			dir := joinTest(t, f)
			var failing, counted atomic.Bool
			release := make(chan struct{})
			m := testMachine(t, dir, time.Millisecond)
			m.KVM = func() error {
				if failing.Load() && !late {
					return failed
				}
				return nil
			}
			// The self-test reads the build right after the VMs are
			// counted, and a report without counting them.
			m.Build = func() (string, error) {
				if !counted.Swap(false) && failing.Load() && late {
					return "", failed
				}
				return testBuild, nil
			}
			var said told
			serveKeys(t, dir, Options{Machine: m, LocalReady: said.ready,
				VMs: func(context.Context) (int, error) {
					counted.Store(true)
					return 0, nil
				},
				Capacity: func() (int, uint64, uint64) {
					if failing.Load() {
						<-release
					}
					return 96, 768 << 30, 2 << 40
				}})
			// Serve ends only once its state stops changing.
			t.Cleanup(func() {
				failing.Store(false)
				close(release)
			})
			wantTold(t, &said, "ready")
			failing.Store(true)
			wantTold(t, &said, "ready", "not ready")
		})
	}
}

// A 403 ends LocalReady when its status arrives: not when a body that
// stalls ends, and also when the body is longer than a reply may be.
func TestADenialEndsLocalReadyWhenItsStatusArrives(t *testing.T) {
	t.Run("the body stalls", func(t *testing.T) {
		f := newFakeFleet(t)
		dir := joinTest(t, f)
		var said told
		serveKeys(t, dir, Options{LocalReady: said.ready})
		wantTold(t, &said, "ready")
		release := make(chan struct{})
		free := sync.OnceFunc(func() { close(release) })
		t.Cleanup(free)
		f.answerWith(func(fleet.Report) (int, any) { return http.StatusForbidden, stalled{release} })
		wantTold(t, &said, "ready", "not ready")
		f.answerWith(noAnswer)
		free()
		waitStatus(t, dir, "a ready report the service did not answer", func(s Status) bool {
			return s.State == fleet.StateReady && !s.Accepted && s.Error != "" && !strings.Contains(s.Error, "HTTP 403")
		})
		moreReports(t, f)
		wantTold(t, &said, "ready", "not ready")
		f.answerWith(nil)
		wantTold(t, &said, "ready", "not ready", "ready")
	})
	t.Run("the body is too long", func(t *testing.T) {
		f := newFakeFleet(t)
		dir := joinTest(t, f)
		var said told
		serveKeys(t, dir, Options{LocalReady: said.ready})
		wantTold(t, &said, "ready")
		f.answerWith(func(fleet.Report) (int, any) {
			return http.StatusForbidden, fleet.ErrorBody{Error: "denied", Reason: strings.Repeat("x", fleet.MaxReply)}
		})
		wantTold(t, &said, "ready", "not ready")
		waitStatus(t, dir, "the denial in the status file", func(s Status) bool { return strings.Contains(s.Error, "HTTP 403") })
	})
}

// onLog is a log handler that calls do once, when message is logged.
type onLog struct {
	slog.Handler
	message string
	do      func()
}

func (h onLog) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == h.message {
		h.do()
	}
	return h.Handler.Handle(ctx, r)
}

// whenAReplyIsNotApplied calls do once, from the log line that says a
// reply was not applied: the reply has done all it does by then, and the
// write that follows it has not begun.
func whenAReplyIsNotApplied(t *testing.T, do func()) {
	t.Helper()
	before := slog.Default()
	slog.SetDefault(slog.New(onLog{slog.NewTextHandler(io.Discard, nil), "fleet report: the reply was not applied", sync.OnceFunc(do)}))
	t.Cleanup(func() {
		slog.SetDefault(before)
		log.SetOutput(os.Stderr)
		log.SetFlags(log.LstdFlags)
	})
}

// writableOnceAReplyIsNotApplied lifts what obstructs the worker's file
// under dir, once, from the log line that says a reply was not applied:
// the write of a reply's keys fails and the writes after it hold.
func writableOnceAReplyIsNotApplied(t *testing.T, dir string) {
	t.Helper()
	whenAReplyIsNotApplied(t, func() {
		if err := os.RemoveAll(joinedPath(dir)); err != nil {
			t.Error(err)
		}
	})
}

// A reply this machine stopped at, before it read the reply's orders, ends
// LocalReady until a reply it reads to the end: the service not answering
// after it does not bring it back.
func TestAReplyStoppedBeforeItsOrdersKeepsLocalReadyEnded(t *testing.T) {
	f := newFakeFleet(t)
	f.answer = denied
	dir := joinTest(t, f)
	writableOnceAReplyIsNotApplied(t, dir)
	var said told
	serveKeys(t, dir, Options{Keys: new(LiveKeys), LocalReady: said.ready})
	waitStatus(t, dir, "a ready report that was denied", func(s Status) bool { return s.State == fleet.StateReady && strings.Contains(s.Error, "HTTP 403") })
	reply := fleet.ReportReply{
		Documents: []fleet.Document{{Kind: signed.KeyCertificate, Envelope: f.keyCertificate(fleet.PurposeIdentity, 2, testKey(6))}},
		Orders:    []string{f.drainOrder(f.placement, "order-1", nil)},
	}
	var answered atomic.Bool
	f.answerWith(func(fleet.Report) (int, any) {
		if answered.Swap(true) {
			return 0, nil
		}
		obstruct(t, joinedPath(dir))
		return http.StatusOK, reply
	})
	waitStatus(t, dir, "a ready report the service did not answer", func(s Status) bool {
		return answered.Load() && s.State == fleet.StateReady && !s.Accepted && !strings.Contains(s.Error, "HTTP 403")
	})
	moreReports(t, f)
	if mark, err := ReadDrain(dir); mark != nil || err != nil {
		t.Fatalf("drain mark = %+v, %v; want none, the order was not read", mark, err)
	}
	if got := said.all(); len(got) != 0 {
		t.Fatalf("told %q, want nothing", got)
	}
}

// A denial that could not be written is not lost with the Serve that got
// it: the Serve that follows does not tell LocalReady until the service
// takes a report.
func TestADenialThatCouldNotBeWrittenOutlivesARestart(t *testing.T) {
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
	// What is on disk when the denial arrives stays there: no write
	// after it holds.
	var onDisk []byte
	f.answerWith(func(fleet.Report) (int, any) {
		if onDisk == nil {
			var err error
			if onDisk, err = os.ReadFile(joinedPath(dir)); err != nil {
				t.Error(err)
			}
			obstruct(t, joinedPath(dir))
		}
		return denied(fleet.Report{})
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
	if err := os.Remove(statusPath(dir)); err != nil {
		t.Fatal(err)
	}
	var said told
	serveKeys(t, dir, Options{LocalReady: said.ready})
	waitStatus(t, dir, "a ready report the service did not answer", func(s Status) bool { return s.State == fleet.StateReady && !s.Accepted })
	moreReports(t, f)
	if got := said.all(); len(got) != 0 {
		t.Fatalf("told %q after a restart, want nothing", got)
	}
	f.answerWith(nil)
	wantTold(t, &said, "ready")
}

// A service that does not answer is no denial, across a restart as well: a
// worker it never denied tells LocalReady in the Serve that follows.
func TestAnUnansweredReportDoesNotEndLocalReadyAcrossARestart(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var before told
	stop := serveKeys(t, dir, Options{LocalReady: before.ready})
	wantTold(t, &before, "ready")
	f.answerWith(noAnswer)
	waitStatus(t, dir, "a ready report the service did not answer", func(s Status) bool { return s.State == fleet.StateReady && !s.Accepted })
	moreReports(t, f)
	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	wantTold(t, &before, "ready", "not ready")
	var said told
	serveKeys(t, dir, Options{LocalReady: said.ready})
	wantTold(t, &said, "ready")
}

// A reply's keys that could not be written come with its deny list: when a
// later write holds both, the list is handed on before the keys are
// answered with, with no answer from the service, and the reply is not
// acknowledged.
func TestADenyListWhoseKeysWereWrittenLateIsHandedOnWithNoAnswer(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	writableOnceAReplyIsNotApplied(t, dir)
	rotated := testKey(6)
	list := denyList(t, rotated, 1, "tabcdefghijkl")
	reply := fleet.ReportReply{Documents: []fleet.Document{
		{Kind: signed.KeyCertificate, Envelope: f.keyCertificate(fleet.PurposeIdentity, 2, rotated)},
		{Kind: signed.DenyList, Envelope: list},
	}}
	var answered atomic.Uint64
	f.answer = func(r fleet.Report) (int, any) {
		if !answered.CompareAndSwap(0, r.Seq) {
			return 0, nil
		}
		obstruct(t, joinedPath(dir))
		return http.StatusOK, reply
	}
	keys := new(LiveKeys)
	var said told
	serveKeys(t, dir, Options{Keys: keys, DenyListPending: tellPending(&said, keys),
		ApplyDenyList: func(_ context.Context, _, _, _, envelope string, _ []ed25519.PublicKey, _ time.Time) error {
			if envelope != list {
				t.Error("handed on another list than the reply's")
			}
			keyed(&said, keys, "handed on")
			return nil
		}})
	wantTold(t, &said, "pending with 0 keys", "settled with 1 keys", "pending with 1 keys", "handed on with 0 keys", "settled with 2 keys")
	moreReports(t, f)
	wantTold(t, &said, "pending with 0 keys", "settled with 1 keys", "pending with 1 keys", "handed on with 0 keys", "settled with 2 keys")
	if joined, err := ReadJoined(dir); err != nil || joined.AckSeq >= answered.Load() || joined.DenyListEnvelope != list {
		t.Fatalf("on disk: acknowledged %d with the reply to %d not applied, the reply's list held %v, %v", joined.AckSeq, answered.Load(), joined.DenyListEnvelope == list, err)
	}
}
