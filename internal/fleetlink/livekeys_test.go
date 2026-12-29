package fleetlink

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// serveKeys runs Serve with opts, on a machine that passes every check
// unless opts has its own, and returns what stops it and gives its error.
func serveKeys(t *testing.T, dir string, opts Options) (stop func() error) {
	t.Helper()
	shortIntervals(t)
	if opts.Machine.Build == nil {
		opts.Machine = testMachine(t, dir, time.Millisecond)
	}
	if opts.VMs == nil {
		opts.VMs = func(context.Context) (int, error) { return 0, nil }
	}
	opts.Released = func() error { return nil }
	if opts.Capacity == nil {
		opts.Capacity = func() (int, uint64, uint64) { return 96, 768 << 30, 2 << 40 }
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, dir, opts) }()
	stop = sync.OnceValue(func() error {
		cancel()
		return <-done
	})
	t.Cleanup(func() { _ = stop() })
	return stop
}

func encoded(keys []ed25519.PublicKey) []string {
	var s []string
	for _, k := range keys {
		s = append(s, encodeKey(k))
	}
	return s
}

func wantKeys(t *testing.T, what string, got []ed25519.PublicKey, want ...ed25519.PrivateKey) {
	t.Helper()
	var w []string
	for _, k := range want {
		w = append(w, pub(k))
	}
	if !slices.Equal(encoded(got), w) {
		t.Errorf("%s = %v; want %v", what, encoded(got), w)
	}
}

func unreachable(fleet.Report) (int, any) {
	return http.StatusServiceUnavailable, fleet.ErrorBody{Error: "unavailable", Reason: "down for the test"}
}

func TestLiveKeysAreHeldOnlyWhileServeRuns(t *testing.T) {
	f := newFakeFleet(t)
	short := testKey(5)
	now := time.Now()
	f.joinReply = func(r *fleet.JoinReply) {
		r.KeyCertificates = append(r.KeyCertificates, mustSign(t, f.root, signed.KeyCertificate, fleet.KeyCertificate{Version: 1, Operator: testOperator,
			Purpose: fleet.PurposeIdentity, CellID: testCell, Seq: 2, PublicKey: pub(short), IssuedAt: signed.At(now.Add(-time.Minute)), NotAfter: signed.At(now.Add(time.Hour))}))
	}
	// The keys a worker holds do not wait for the service to answer.
	f.answer = unreachable
	dir := joinTest(t, f)
	keys := new(LiveKeys)
	wantKeys(t, "identity keys before Serve", keys.Identity(now))
	wantKeys(t, "placement keys before Serve", keys.Placement(now))

	stop := serveKeys(t, dir, Options{Keys: keys})
	waitFor(t, "the keys of a running Serve", func() bool { return len(keys.Identity(now)) > 0 })
	wantKeys(t, "identity keys", keys.Identity(now), f.identity, short)
	wantKeys(t, "placement keys", keys.Placement(now), f.placement)
	// Each key has its own dates, read at the time that is asked about.
	wantKeys(t, "identity keys before the newer one was issued", keys.Identity(now.Add(-30*time.Minute)), f.identity)
	wantKeys(t, "identity keys after the newer one expired", keys.Identity(now.Add(2*time.Hour)), f.identity)
	wantKeys(t, "identity keys before any was issued", keys.Identity(now.Add(-48*time.Hour)))
	wantKeys(t, "placement keys after all expired", keys.Placement(now.Add(91*24*time.Hour)))

	// What a caller was given is its own.
	got := keys.Placement(now)
	clear(got[0])
	wantKeys(t, "placement keys after a caller wrote over its copy", keys.Placement(now), f.placement)

	// A second Serve of this machine is refused and takes nothing away.
	if err := Serve(context.Background(), dir, Options{Keys: keys}); err == nil {
		t.Fatal("a second Serve of one machine ran")
	}
	wantKeys(t, "placement keys after a refused second Serve", keys.Placement(now), f.placement)

	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	wantKeys(t, "identity keys after Serve returned", keys.Identity(now))
	wantKeys(t, "placement keys after Serve returned", keys.Placement(now))

	// A Serve that cannot start holds none.
	if err := Serve(context.Background(), t.TempDir(), Options{Keys: keys}); !errors.Is(err, ErrNotJoined) {
		t.Fatalf("Serve on a machine that joined nothing: %v", err)
	}
	wantKeys(t, "identity keys after a Serve that did not start", keys.Identity(now))

	serveKeys(t, dir, Options{Keys: keys})
	waitFor(t, "the keys of a Serve started again", func() bool { return len(keys.Placement(now)) > 0 })
	wantKeys(t, "identity keys after a restart", keys.Identity(now), f.identity, short)
}

func TestLiveKeysFollowAReplyBeforeItsDocumentsAreHandedOn(t *testing.T) {
	f := newFakeFleet(t)
	newPlacement, newIdentity := testKey(4), testKey(6)
	floor := mustSign(t, f.root, signed.Floor, fleet.Floor{Version: 1, Operator: testOperator, Purpose: fleet.PurposePlacement, CellID: testCell, MinSeq: 2})
	// The assignment comes first in the reply, and a certificate this
	// machine refuses with it: the keys and the floor still go first.
	foreign := mustSign(t, f.root, signed.KeyCertificate, fleet.KeyCertificate{Version: 1, Operator: testOperator, Purpose: fleet.PurposeIdentity, CellID: "cell-elsewhere",
		Seq: 9, PublicKey: pub(testKey(8)), IssuedAt: signed.At(time.Now().Add(-time.Hour)), NotAfter: signed.At(time.Now().Add(time.Hour))})
	reply := fleet.ReportReply{Documents: []fleet.Document{
		{Kind: signed.ServeOrder, Envelope: "assignment-envelope"},
		{Kind: signed.KeyCertificate, Envelope: foreign},
		{Kind: signed.KeyCertificate, Envelope: f.keyCertificate(fleet.PurposePlacement, 2, newPlacement)},
		{Kind: signed.KeyCertificate, Envelope: f.keyCertificate(fleet.PurposeIdentity, 2, newIdentity)},
		{Kind: signed.Floor, Envelope: floor},
	}}
	f.answer = func(fleet.Report) (int, any) { return http.StatusOK, reply }
	dir := joinTest(t, f)
	keys := new(LiveKeys)

	type seen struct {
		handed, identity, placement []string
		floorOnDisk                 uint64
	}
	var mu sync.Mutex
	var calls []seen
	stop := serveKeys(t, dir, Options{Keys: keys,
		ApplyAssignment: func(_ context.Context, _, _, _, _ string, handed []ed25519.PublicKey, now time.Time) error {
			s := seen{handed: encoded(handed), identity: encoded(keys.Identity(now)), placement: encoded(keys.Placement(now))}
			if j, err := ReadJoined(dir); err == nil {
				s.floorOnDisk = j.Floors[fleet.PurposePlacement]
			}
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, s)
			if len(calls) == 1 {
				return errors.New("refused once for the test")
			}
			return nil
		}})
	waitFor(t, "the assignment to be handed on twice", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(calls) >= 2
	})
	mu.Lock()
	for i, c := range calls[:2] {
		if want := []string{pub(f.identity), pub(newIdentity)}; !slices.Equal(c.handed, want) || !slices.Equal(c.identity, want) {
			t.Errorf("call %d: handed %v and read %v; want both %v", i, c.handed, c.identity, want)
		}
		if want := []string{pub(newPlacement)}; !slices.Equal(c.placement, want) {
			t.Errorf("call %d: placement keys %v; want only the one at the floor, %v", i, c.placement, want)
		}
		if c.floorOnDisk != 2 {
			t.Errorf("call %d: the floor on disk was %d when the keys under it were read; want 2", i, c.floorOnDisk)
		}
	}
	mu.Unlock()
	s, err := ReadStatus(dir)
	if err != nil || s.Unapplied == "" {
		t.Errorf("status = %+v, %v; want the refused certificate kept the reply unapplied", s, err)
	}
	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	// Started again with no service to ask, it holds what the reply left:
	// the key under the floor does not come back.
	f.answerWith(unreachable)
	serveKeys(t, dir, Options{Keys: keys})
	now := time.Now()
	waitFor(t, "the keys of a Serve started again", func() bool { return len(keys.Placement(now)) > 0 })
	wantKeys(t, "placement keys after a restart", keys.Placement(now), newPlacement)
	wantKeys(t, "identity keys after a restart", keys.Identity(now), f.identity, newIdentity)
}

func TestLiveKeysReadWhileServeTakesNewOnes(t *testing.T) {
	f := newFakeFleet(t)
	f.answer = func(r fleet.Report) (int, any) {
		// Each reply moves the placement key on by one and drops the
		// one before it.
		return http.StatusOK, fleet.ReportReply{Documents: []fleet.Document{
			{Kind: signed.KeyCertificate, Envelope: f.keyCertificate(fleet.PurposePlacement, r.Seq+1, testKey(byte(20+r.Seq)))},
			{Kind: signed.Floor, Envelope: mustSign(t, f.root, signed.Floor, fleet.Floor{Version: 1, Operator: testOperator, Purpose: fleet.PurposePlacement, CellID: testCell, MinSeq: r.Seq + 1})},
		}}
	}
	dir := joinTest(t, f)
	keys := new(LiveKeys)
	var wrong atomic.Pointer[[]string]
	var readers sync.WaitGroup
	done := make(chan struct{})
	for range 4 {
		readers.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				now := time.Now()
				placement, identity := keys.Placement(now), keys.Identity(now)
				// Never two placement keys: a floor and the key it
				// makes room for are taken as one.
				if got := encoded(placement); len(got) > 1 {
					wrong.Store(&got)
				}
				for _, k := range slices.Concat(placement, identity) {
					clear(k)
				}
			}
		})
	}
	stop := serveKeys(t, dir, Options{Keys: keys})
	waitReport(t, f, "several replies with new keys", func(r fleet.Report) bool { return r.AckSeq >= 5 })
	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	close(done)
	readers.Wait()
	if got := wrong.Load(); got != nil {
		t.Errorf("a reader saw placement keys %v: more than the one in force", *got)
	}
	j, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := j.keys(fleet.PurposeIdentity, time.Now()); len(got) != 1 || got[0].PublicKey != pub(f.identity) {
		t.Errorf("identity keys on disk after readers wrote over their copies: %+v", got)
	}
}

func TestLiveKeysThatCannotBeWrittenAreNotHeld(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	keys := new(LiveKeys)
	f.answer = func(fleet.Report) (int, any) {
		// From here on the worker's file cannot be replaced.
		if err := os.Remove(joinedPath(dir)); err != nil {
			t.Error(err)
		}
		if err := os.MkdirAll(filepath.Join(joinedPath(dir), "in-the-way"), 0o700); err != nil {
			t.Error(err)
		}
		return http.StatusOK, fleet.ReportReply{Documents: []fleet.Document{
			{Kind: signed.KeyCertificate, Envelope: f.keyCertificate(fleet.PurposeIdentity, 2, testKey(6))},
			{Kind: signed.ServeOrder, Envelope: "assignment-envelope"},
		}}
	}
	var handed atomic.Bool
	shortIntervals(t)
	err := Serve(context.Background(), dir, Options{Keys: keys, Machine: testMachine(t, dir, time.Millisecond),
		VMs:      func(context.Context) (int, error) { return 0, nil },
		Released: func() error { return nil },
		Capacity: func() (int, uint64, uint64) { return 96, 768 << 30, 2 << 40 },
		ApplyAssignment: func(context.Context, string, string, string, string, []ed25519.PublicKey, time.Time) error {
			handed.Store(true)
			return nil
		}})
	if err == nil {
		t.Fatal("Serve went on with a file it cannot write")
	}
	if handed.Load() {
		t.Error("a document was handed on under keys that were not written")
	}
	wantKeys(t, "identity keys once they could not be written", keys.Identity(time.Now()))
}
