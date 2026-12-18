package fleetlink

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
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

func moreReports(t *testing.T, f *fakeFleet, n int) {
	t.Helper()
	before := len(f.seen())
	waitFor(t, "more reports", func() bool { return len(f.seen()) >= before+n })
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
	moreReports(t, f, 3)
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
	moreReports(t, f, 3)

	f.answerWith(noAnswer)
	waitStatus(t, dir, "a ready report the service did not answer", func(s Status) bool {
		return s.State == fleet.StateReady && !s.Accepted && s.Error != "" && !strings.Contains(s.Error, "HTTP 403")
	})
	moreReports(t, f, 3)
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
			moreReports(t, f, 3)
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
	// that it was taken does not settle it.
	if err := os.Remove(joinedPath(dir)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(joinedPath(dir), "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := take(w, third); err == nil {
		t.Fatal("a list that could not be written was acknowledged")
	}
	check(&said, "pending", "handed on")
	if err := os.RemoveAll(joinedPath(dir)); err != nil {
		t.Fatal(err)
	}
	if err := w.joined.save(dir); err != nil {
		t.Fatal(err)
	}
	if err := take(w); err != nil {
		t.Fatal(err)
	}
	check(&said, "settled")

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
