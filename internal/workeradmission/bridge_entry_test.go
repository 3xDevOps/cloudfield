package workeradmission

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// What a harness sets to run TestAdmissionOverAnInheritedExchange. Every
// value is public and synthetic. Exchange names two pipes the test process
// inherited, as "<read>,<write>": it reads the child's lines from the first
// and writes its requests to the second.
const (
	envExchange = "CLOUDFIELD_TEST_ADMISSION_EXCHANGE"
	envPeer     = "CLOUDFIELD_TEST_ADMISSION_PEER"
	envScope    = "CLOUDFIELD_TEST_ADMISSION_SCOPE"
	envAnchor   = "CLOUDFIELD_TEST_ADMISSION_ANCHOR"
	envHostKey  = "CLOUDFIELD_TEST_ADMISSION_HOST_KEY"
)

// exchangeInput is what the harness pinned for the test, apart from
// anything the child says.
type exchangeInput struct {
	peer    string
	scope   Scope
	anchor  ed25519.PublicKey
	hostKey ed25519.PublicKey
}

func hexKey(name, value string) (ed25519.PublicKey, error) {
	if !hexOf(value, ed25519.PublicKeySize) {
		return nil, fmt.Errorf("%s is not %d bytes in lowercase hex", name, ed25519.PublicKeySize)
	}
	key, _ := hex.DecodeString(value)
	return key, nil
}

// readExchangeInput reads the harness's variables through get. found is
// false when none is set; some but not all, or one that does not parse, is
// an error.
func readExchangeInput(get func(string) string) (in exchangeInput, read, write int, found bool, err error) {
	names := []string{envExchange, envPeer, envScope, envAnchor, envHostKey}
	set := 0
	for _, name := range names {
		if get(name) != "" {
			set++
		}
	}
	switch {
	case set == 0:
		return in, 0, 0, false, nil
	case set != len(names):
		return in, 0, 0, true, fmt.Errorf("%d of %s are set, and the test takes all or none", set, strings.Join(names, ", "))
	}
	r, w, ok := strings.Cut(get(envExchange), ",")
	if read, err = strconv.Atoi(r); err == nil {
		write, err = strconv.Atoi(w)
	}
	if !ok || err != nil || read < 3 || write < 3 || read == write {
		return in, 0, 0, true, fmt.Errorf("%s is %q, not two distinct descriptors from 3 up", envExchange, get(envExchange))
	}
	var scope storedScope
	if err = readLine([]byte(get(envScope)), &scope); err != nil {
		return in, 0, 0, true, fmt.Errorf("%s: %w", envScope, err)
	}
	in.peer, in.scope = get(envPeer), Scope(scope)
	if in.anchor, err = hexKey(envAnchor, get(envAnchor)); err != nil {
		return in, 0, 0, true, err
	}
	if in.hostKey, err = hexKey(envHostKey, get(envHostKey)); err != nil {
		return in, 0, 0, true, err
	}
	s := in.scope
	if s.Operator == "" || s.Cell == "" || s.Team == "" || s.Epoch == 0 || s.ControllerKey != placementv1.ControllerName(in.hostKey) {
		return in, 0, 0, true, fmt.Errorf("%s is not a whole scope whose controller_key is %s", envScope, envHostKey)
	}
	return in, read, write, true, nil
}

// exchangeRun is a controller's Trust, Reader, Links and Refresher on one
// exchange.
type exchangeRun struct {
	in    exchangeInput
	now   func() time.Time
	state FileStore
	tr    *Trust
	r     *Reader
	f     *Refresher
	b     *bridge
	// signalled is sent to, without waiting, after each event and the end
	// of the exchange.
	signalled chan struct{}
	// atReview is the bridge's count of signals when the links were last
	// reviewed, with b.mu held.
	atReview uint64
	// lastRead is the error of the last failed read that was logged.
	lastRead string
}

func startExchange(dir string, in exchangeInput, child io.Reader, requests io.Writer, now func() time.Time) (*exchangeRun, error) {
	x := &exchangeRun{in: in, now: now, state: FileStore{Path: filepath.Join(dir, "admission.json")}, signalled: make(chan struct{}, 1)}
	var err error
	if x.tr, err = NewTrust(TrustConfig{Anchor: in.anchor, Scope: in.scope, HostKey: in.hostKey, Store: TrustFile{Path: filepath.Join(dir, "trust.json")}}); err != nil {
		return nil, err
	}
	if x.r, err = New(Config{
		Scope: in.scope, Reader: in.peer, Store: x.state, Rand: rand.Reader,
		RequestTimeout: 30 * time.Second, Now: now, Denied: x.tr.Denied,
	}); err != nil {
		return nil, err
	}
	x.b = &bridge{scope: in.scope, trust: x.tr, now: now, out: requests, waiting: map[uint64]chan bridgeMessage{}}
	links, err := NewLinks[*conn](LinksConfig{
		Reader: x.r, Identity: x.tr.Identity, Controller: x.tr.Controller, Now: now, Held: func() bool { return x.f.Held() },
	})
	if err != nil {
		return nil, err
	}
	x.b.review = func() {
		links.Review()
		x.b.mu.Lock()
		x.atReview = x.b.signals
		x.b.mu.Unlock()
	}
	if x.f, err = NewRefresher(RefresherConfig{
		Reader: x.r, Scope: in.scope, Dial: x.b.dial, Open: x.b.open, Confirm: x.b.confirm, Review: x.b.review,
		Failed: func(error) {}, Now: now, Every: time.Second, Timeout: 30 * time.Second,
	}); err != nil {
		return nil, err
	}
	x.b.changed = func() {
		x.f.Invalidate()
		select {
		case x.signalled <- struct{}{}:
		default:
		}
	}
	go x.b.serve(child)
	return x, nil
}

// signals is how many events the child sent, the end of the exchange
// counted as one, and why the exchange ended if it has.
func (x *exchangeRun) signals() (uint64, error) {
	x.b.mu.Lock()
	defer x.b.mu.Unlock()
	return x.b.signals, x.b.ended
}

// install reads until one read ends with a confirmed current view
// installed and nothing held, and returns what is stored then. It checks
// what a link would be checked with: the identity key in force and this
// controller's certificate for exactly the pinned scope.
func (x *exchangeRun) install(ctx context.Context, logf func(string, ...any)) (State, error) {
	for attempt := 1; ; attempt++ {
		err := x.f.Refresh(ctx)
		if err == nil {
			break
		}
		logf("read %d: %v", attempt, err)
		if _, ended := x.signals(); ended != nil {
			return State{}, ended
		}
		if ctx.Err() != nil {
			return State{}, fmt.Errorf("no confirmed current view in time; the last read: %w", err)
		}
	}
	st, found, err := x.state.Load()
	if err != nil || !found || st.View == nil || st.View.Head != st.Bound || st.View.Scope != x.in.scope {
		return State{}, fmt.Errorf("the stored state after a confirmed read: %+v, %v", st, err)
	}
	now := x.now()
	scope, valid, err := x.tr.Controller(now)
	if err != nil || scope != x.in.scope || !valid.covers(now) {
		return State{}, fmt.Errorf("this controller's certificate: %+v, %+v, %v", scope, valid, err)
	}
	if n := len(x.tr.Identity(now)); n != 1 || x.f.Held() || x.r.RefreshDue() {
		return State{}, fmt.Errorf("%d identity keys in force, held %v, read due %v", n, x.f.Held(), x.r.RefreshDue())
	}
	logf("installed revision %d issuance %d sha256 %x with %d workers", st.Bound.Revision, st.Bound.Issuance, st.Bound.Digest, len(st.View.Workers))
	for _, e := range st.View.Workers {
		logf("worker %s action %d epoch %d seq %d resident-only %v denied %v", e.Worker, e.Action, e.OrderEpoch, e.OrderSeq, e.ResidentOnly, x.tr.Denied(e.Worker))
	}
	return st, nil
}

// The two lines the change test writes to its standard output, each alone
// on a line, for the harness that makes the change. They grant nothing.
const (
	markInstalled = "ADMISSION_INSTALLED"
	markHeld      = "ADMISSION_HELD"
)

// affected is the worker the change test follows: the second, in order, of
// exactly two that the first installed view assigns and nothing denies.
func (x *exchangeRun) affected(first State) (string, error) {
	rows := first.View.Workers
	if len(rows) != 2 {
		return "", fmt.Errorf("the first view names %d workers, and the test takes two", len(rows))
	}
	for _, e := range rows {
		if e.Action != Assign || x.tr.Denied(e.Worker) {
			return "", fmt.Errorf("worker %s is not assigned and undenied in the first view", e.Worker)
		}
	}
	return rows[1].Worker, nil
}

// names reports whether the deny list the Trust verified and stored names
// worker itself. Denied is also true with no list, after a failed write
// and for a list that names the team or the controller: none of those
// shows that this worker was denied.
func (x *exchangeRun) names(worker string) bool {
	x.tr.mu.Lock()
	defer x.tr.mu.Unlock()
	d := x.tr.st.DenyList
	return !x.tr.unsaved && d != nil && slices.Contains(d.Workers, worker)
}

// read makes one read and returns what is stored after it. confirmed says
// the read ended with a current view installed and nothing held. superseded
// is the lowest revision of a superseded answer to this very read that the
// Reader took, with the evidence beside it taken whole, and 0 otherwise:
// what an earlier read or a current answer left stored is not that.
func (x *exchangeRun) read(ctx context.Context, logf func(string, ...any)) (st State, confirmed bool, superseded uint64, err error) {
	readErr := x.f.Refresh(ctx)
	if readErr != nil {
		// A read that fails as the one before it is not logged again.
		if text := readErr.Error(); text != x.lastRead {
			x.lastRead = text
			logf("read: %v", readErr)
		}
		if _, ended := x.signals(); ended != nil {
			return State{}, false, 0, ended
		}
	}
	x.b.mu.Lock()
	if m := x.b.read; errors.Is(readErr, ErrNoCurrentView) && m != nil && m.Status == "superseded" && m.Evidence != nil && x.b.refused == nil {
		superseded = m.MinRevision
	}
	x.b.mu.Unlock()
	st, _, err = x.state.Load()
	return st, readErr == nil, superseded, err
}

// change follows worker through a change made in two steps after the
// install that stored first, and returns nil only when all of this was
// seen, in this order:
//
//  1. a signal from the child that came after that install, and the hold
//     it raises;
//  2. a read answered as superseded, whose answer the Reader took and so
//     raised the lowest revision a view may have above the installed one,
//     with the evidence beside it taken whole and worker named in the deny
//     list verified and stored here, and still held: then mark(markHeld);
//  3. a confirmed view, at or above that revision, in which worker is
//     withdrawn with no cover for residents and still named in that list.
//
// A confirmed view before step 2 ended, another worker, cover for
// residents, the end of the exchange and ctx running out are errors.
func (x *exchangeRun) change(ctx context.Context, first State, worker string, mark func(string), logf func(string, ...any)) error {
	x.b.mu.Lock()
	seen := x.atReview
	x.b.mu.Unlock()
	for {
		n, ended := x.signals()
		if ended != nil {
			return ended
		}
		// The hold follows the count at once; both are waited for.
		if n > seen && x.f.Held() {
			break
		}
		select {
		case <-x.signalled:
		case <-ctx.Done():
			if n > seen {
				return errors.New("a signalled change raised no hold")
			}
			return fmt.Errorf("no change was signalled after revision %d was installed", first.Bound.Revision)
		}
	}
	logf("a change was signalled after revision %d; held", first.Bound.Revision)

	var floor uint64
	for floor == 0 {
		st, confirmed, superseded, err := x.read(ctx, logf)
		switch {
		case err != nil:
			return err
		case confirmed:
			return fmt.Errorf("revision %d was confirmed before any read held a higher lowest revision with %s denied", st.Bound.Revision, worker)
		case superseded > first.Bound.Revision && st.MinRevision == superseded && x.names(worker) && x.f.Held():
			floor = superseded
		case ctx.Err() != nil:
			return fmt.Errorf("no read held a lowest revision above %d with %s denied", first.Bound.Revision, worker)
		}
	}
	logf("revision %d is the lowest a view may have, %s is denied; held", floor, worker)
	mark(markHeld)

	for {
		st, confirmed, _, err := x.read(ctx, logf)
		switch {
		case err != nil:
			return err
		case !confirmed && ctx.Err() != nil:
			return fmt.Errorf("no view at or above revision %d was confirmed", floor)
		case !confirmed:
			continue
		}
		e, ok := st.View.entry(worker)
		switch {
		case st.Bound.Revision < floor || st.Bound.Revision <= first.Bound.Revision || st.View.Scope != x.in.scope:
			return fmt.Errorf("revision %d was confirmed below the lowest revision %d", st.Bound.Revision, floor)
		case !ok || e.Action != Withdraw:
			return fmt.Errorf("revision %d does not withdraw %s", st.Bound.Revision, worker)
		case e.ResidentOnly:
			return fmt.Errorf("revision %d withdraws %s with cover for residents", st.Bound.Revision, worker)
		case !x.names(worker):
			return fmt.Errorf("the deny list no longer names %s at revision %d", worker, st.Bound.Revision)
		}
		logf("worker %s is withdrawn at revision %d and denied", worker, st.Bound.Revision)
		return nil
	}
}

// exchangeLimit bounds each opt-in test.
const exchangeLimit = time.Minute

// inherited opens the exchange a harness set up, and skips without one.
func inherited(t *testing.T) *exchangeRun {
	t.Helper()
	in, read, write, found, err := readExchangeInput(os.Getenv)
	switch {
	case !found:
		t.Skipf("%s is not set", envExchange)
	case err != nil:
		t.Fatal(err)
	}
	child, requests := os.NewFile(uintptr(read), "child lines"), os.NewFile(uintptr(write), "requests")
	if child == nil || requests == nil {
		t.Fatalf("descriptors %d and %d are not open", read, write)
	}
	t.Cleanup(func() { _ = requests.Close() })
	x, err := startExchange(t.TempDir(), in, child, requests, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// TestAdmissionOverAnInheritedExchange runs only for a harness that set
// every variable above. Its child, on the other end of the two pipes, is
// outside this repository.
func TestAdmissionOverAnInheritedExchange(t *testing.T) {
	x := inherited(t)
	ctx, cancel := context.WithTimeout(context.Background(), exchangeLimit)
	defer cancel()
	if _, err := x.install(ctx, t.Logf); err != nil {
		t.Fatal(err)
	}
}

// TestAdmissionChangeOverAnInheritedExchange runs for the same harness
// input on pipes of its own. It writes markInstalled once the first view is
// installed; the harness then denies the second of the two workers, waits
// for markHeld, and withdraws that worker. The test passes as change
// describes.
func TestAdmissionChangeOverAnInheritedExchange(t *testing.T) {
	x := inherited(t)
	ctx, cancel := context.WithTimeout(context.Background(), exchangeLimit)
	defer cancel()
	mark := func(line string) { fmt.Println(line) }
	first, err := x.install(ctx, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := x.affected(first)
	if err != nil {
		t.Fatal(err)
	}
	mark(markInstalled)
	if err = x.change(ctx, first, worker, mark, t.Logf); err != nil {
		t.Fatal(err)
	}
}

func TestExchangeInputIsAllOrNothing(t *testing.T) {
	host := public(testKey(3))
	whole := map[string]string{
		envExchange: "3,4", envPeer: "reader-1",
		envScope:   `{"operator":"op","cell":"cell-1","team":"taaaaaaaaaaaa","controller_key":"` + placementv1.ControllerName(host) + `","epoch":3}`,
		envAnchor:  hex.EncodeToString(public(testKey(5))),
		envHostKey: hex.EncodeToString(host),
	}
	with := func(name, value string) func(string) string {
		return func(key string) string {
			if key == name {
				return value
			}
			return whole[key]
		}
	}
	if _, _, _, found, err := readExchangeInput(func(string) string { return "" }); found || err != nil {
		t.Fatalf("with nothing set: found %v, %v", found, err)
	}
	in, read, write, found, err := readExchangeInput(with("", ""))
	if err != nil || !found || read != 3 || write != 4 || in.peer != "reader-1" || in.scope.Epoch != 3 || !in.hostKey.Equal(host) {
		t.Fatalf("the whole input = %+v, %d, %d, %v, %v", in, read, write, found, err)
	}
	for name, get := range map[string]func(string) string{
		"one variable missing":     with(envPeer, ""),
		"one descriptor":           with(envExchange, "3"),
		"the same descriptor":      with(envExchange, "3,3"),
		"a standard stream":        with(envExchange, "0,3"),
		"a scope with another key": with(envScope, `{"operator":"op","cell":"cell-1","team":"taaaaaaaaaaaa","controller_key":"x","epoch":3}`),
		"a scope with more":        with(envScope, `{"operator":"op","cell":"cell-1","team":"t","controller_key":"x","epoch":3,"more":1}`),
		"no epoch":                 with(envScope, `{"operator":"op","cell":"cell-1","team":"taaaaaaaaaaaa","controller_key":"`+placementv1.ControllerName(host)+`","epoch":0}`),
		"an anchor in capitals":    with(envAnchor, strings.ToUpper(whole[envAnchor])),
		"a short host key":         with(envHostKey, "abcd"),
	} {
		if _, _, _, found, err = readExchangeInput(get); !found || err == nil {
			t.Errorf("%s: found %v, %v", name, found, err)
		}
	}
}

// scripted starts the scripted child of the bridge tests on two real pipes
// and the entry's controller on their other ends.
func scripted(t *testing.T) (*bridgeBench, *exchangeRun) {
	t.Helper()
	k := &bridgeBench{t: t, c: newCell(t), identity: testKey(1), stopped: make(chan struct{})}
	fromChild, toBridge, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	fromBridge, toChild, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	k.hangUp = func() { _ = toBridge.Close() }
	in := exchangeInput{peer: pinned, scope: k.c.scope, anchor: public(k.c.root), hostKey: public(k.c.host)}
	x, err := startExchange(t.TempDir(), in, fromChild, toChild, func() time.Time { return t0 })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = toChild.Close()
		<-k.stopped
		k.hangUp()
		_ = fromChild.Close()
		_ = fromBridge.Close()
	})
	go k.child(bufio.NewScanner(fromBridge), toBridge)
	return k, x
}

// The entry over two real pipes: descriptors and input are as a harness
// gives them, and only the child is a stand-in. Its first answer is not
// confirmed, so the entry reads again.
func TestAdmissionOverPipesWithAScriptedChild(t *testing.T) {
	k, x := scripted(t)
	first := true
	k.read = func(req bridgeRequest) []any {
		if first {
			first = false
			return k.current("view-a", 7, 12, false, 1)(req)
		}
		return k.current("view-a", 7, 12, true, 1)(req)
	}
	ctx, cancel := context.WithTimeout(context.Background(), exchangeLimit)
	defer cancel()
	if _, err := x.install(ctx, t.Logf); err != nil {
		t.Fatal(err)
	}
}

// withdrawn is k.current's answer at revision 8, beside deny list number 2,
// with worker withdrawn under a new order.
func (k *bridgeBench) withdrawn(worker string, residentOnly bool, denied ...string) func(bridgeRequest) []any {
	return k.withdrawnAt("view-b", 8, 13, worker, residentOnly, denied...)
}

// withdrawnAt is withdrawn in the view named envelope at revision and
// issuance.
func (k *bridgeBench) withdrawnAt(envelope string, revision, issuance uint64, worker string, residentOnly bool, denied ...string) func(bridgeRequest) []any {
	return func(req bridgeRequest) []any {
		lines := k.current(envelope, revision, issuance, true, 2, denied...)(req)
		rows := lines[0].(map[string]any)["view"].(map[string]any)["workers"].([]any)
		for i, row := range rows {
			if row.(map[string]any)["worker"] == worker {
				rows[i] = map[string]any{"worker": worker, "action": "withdraw", "epoch": k.c.scope.Epoch, "seq": 6, "ref": ref(worker, Withdraw, 6), "resident_only": residentOnly}
			}
		}
		return lines
	}
}

// superseded is a read answered with a lowest revision and no view, beside
// deny list number 2.
func (k *bridgeBench) superseded(min uint64, denied ...string) func(bridgeRequest) []any {
	return func(req bridgeRequest) []any {
		return []any{childAnswer(req, map[string]any{"status": "superseded", "min_revision": min, "reason": "superseded", "evidence": k.evidence(2, denied...)})}
	}
}

// supersededWith is superseded at revision 8 beside deny list number 2 as
// change makes it.
func (k *bridgeBench) supersededWith(change func(*fleetv1.DenyList)) func(bridgeRequest) []any {
	return func(req bridgeRequest) []any {
		e := k.c.evidence(k.identity, 1, 1, 2)
		e.DenyList = k.c.deny(k.identity, 2, change)
		return []any{childAnswer(req, map[string]any{"status": "superseded", "min_revision": 8, "reason": "superseded", "evidence": map[string]any{
			"key_certificate": e.KeyCertificate, "floor": e.Floor, "team_certificate": e.TeamCertificate, "deny_list": e.DenyList,
		}})}
	}
}

// The change the second opt-in test follows, in the two steps of its
// harness, and what must not pass for it or bring its second mark early.
func TestAdmissionChangeWithAScriptedChild(t *testing.T) {
	changed := map[string]any{"event": "changed"}
	type step = func(k *bridgeBench) func(bridgeRequest) []any
	denial := func(k *bridgeBench) func(bridgeRequest) []any { return k.superseded(8, "w2") }
	// twice is one denial as an issuer that commits it in two steps shows
	// it: a read left unconfirmed by the change, a second signal just
	// before the next begin is answered, a third inside the answer to the
	// read after that, and only then a read nothing overtakes.
	twice := func(k *bridgeBench) func(bridgeRequest) []any {
		reads, begins := 0, 0
		k.beforeBegin = func() []any {
			if begins++; begins == 2 {
				return []any{changed}
			}
			return nil
		}
		return func(req bridgeRequest) []any {
			switch reads++; reads {
			case 1:
				return k.current("view-a", 7, 12, false, 1)(req)
			case 2:
				return k.superseded(8, "w2")(req)
			case 3:
				return append([]any{changed}, k.superseded(8, "w2")(req)...)
			}
			return k.superseded(8, "w2")(req)
		}
	}
	// bare is the denial read beside a view that is not confirmed, and after
	// it floors that carry no evidence: all of them, or those before read
	// number whole, which carries the evidence itself.
	bare := func(whole int) step {
		return func(k *bridgeBench) func(bridgeRequest) []any {
			reads := 0
			return func(req bridgeRequest) []any {
				switch reads++; {
				case reads == 1:
					return k.current("view-b", 8, 13, false, 2, "w2")(req)
				case whole == 0 || reads < whole:
					return []any{childAnswer(req, map[string]any{"status": "superseded", "min_revision": 8})}
				}
				return k.superseded(8, "w2")(req)
			}
		}
	}
	for _, tc := range []struct {
		name string
		// early is a signal beside the first answer and late one after the
		// first install. denied answers the reads after that signal until
		// the second mark, and final those after it.
		early, late   bool
		denied, final step
		held          bool
		want          string
	}{
		{"denial, then withdrawal of the same worker", false, true, denial,
			func(k *bridgeBench) func(bridgeRequest) []any {
				return k.withdrawn("w2", false, "w2")
			}, true, ""},
		{"one denial signalled twice, around a begin and inside a read", false, true, twice,
			func(k *bridgeBench) func(bridgeRequest) []any { return k.withdrawn("w2", false, "w2") }, true, ""},
		{"signals without end and no denial read", false, true, func(k *bridgeBench) func(bridgeRequest) []any {
			k.beforeBegin = func() []any { return []any{changed} }
			return k.current("view-a", 7, 12, false, 1)
		}, nil, false, "no read held"},
		{"a signal before the install alone", true, false, nil, nil, false, "no change was signalled"},
		{"the child gone after the install", false, false, nil, nil, false, "the exchange ended"},
		{"the same revision confirmed again", false, true,
			func(k *bridgeBench) func(bridgeRequest) []any { return k.current("view-a", 7, 12, true, 1) }, nil, false, "was confirmed before"},
		{"the withdrawal with no read of the denial before it", false, true,
			func(k *bridgeBench) func(bridgeRequest) []any {
				return k.withdrawn("w2", false, "w2")
			}, nil, false, "was confirmed before"},
		{"a confirmed view dated ahead beside the denial, then a withdrawal above it", false, true,
			func(k *bridgeBench) func(bridgeRequest) []any {
				read := k.current("view-b", 8, 13, true, 2, "w2")
				return func(req bridgeRequest) []any {
					lines := read(req)
					lines[0].(map[string]any)["view"].(map[string]any)["issued_at"] = signed.At(k.c.at.Add(2 * time.Second))
					return lines
				}
			},
			func(k *bridgeBench) func(bridgeRequest) []any {
				return k.withdrawnAt("view-c", 9, 14, "w2", false, "w2")
			}, false, "no read held"},
		{"a denial read beside an unconfirmed view, then floors with no evidence", false, true, bare(0),
			func(k *bridgeBench) func(bridgeRequest) []any {
				return k.withdrawnAt("view-c", 9, 14, "w2", false, "w2")
			}, false, "no read held"},
		{"floors with no evidence, then one with the denial beside it", false, true, bare(4),
			func(k *bridgeBench) func(bridgeRequest) []any {
				return k.withdrawnAt("view-c", 9, 14, "w2", false, "w2")
			}, true, ""},
		{"a denial of the other worker", false, true,
			func(k *bridgeBench) func(bridgeRequest) []any { return k.superseded(8, "w1") }, nil, false, "no read held"},
		{"a list that names the worker's team and not the worker", false, true,
			func(k *bridgeBench) func(bridgeRequest) []any {
				return k.supersededWith(func(d *fleetv1.DenyList) { d.Teams = []string{k.c.scope.Team} })
			}, nil, false, "no read held"},
		{"a list that names this controller and not the worker", false, true,
			func(k *bridgeBench) func(bridgeRequest) []any {
				return k.supersededWith(func(d *fleetv1.DenyList) { d.Controllers = []string{k.c.scope.ControllerKey} })
			}, nil, false, "no read held"},
		{"a denial with no higher lowest revision", false, true,
			func(k *bridgeBench) func(bridgeRequest) []any { return k.superseded(7, "w2") }, nil, false, "no read held"},
		{"the other worker withdrawn", false, true, denial,
			func(k *bridgeBench) func(bridgeRequest) []any {
				return k.withdrawn("w1", false, "w2")
			}, true, "does not withdraw w2"},
		{"the worker withdrawn with cover for residents", false, true, denial,
			func(k *bridgeBench) func(bridgeRequest) []any {
				return k.withdrawn("w2", true, "w2")
			}, true, "with cover for residents"},
		{"no view after the denial", false, true, denial, denial, true, "no view at or above"},
	} {
		k, x := scripted(t)
		early := tc.early
		k.read = func(req bridgeRequest) []any {
			if early {
				early = false
				return append([]any{changed}, k.current("view-a", 7, 12, true, 1)(req)...)
			}
			return k.current("view-a", 7, 12, true, 1)(req)
		}
		ctx, cancel := context.WithTimeout(context.Background(), exchangeLimit)
		first, err := x.install(ctx, t.Logf)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		worker, err := x.affected(first)
		if err != nil || worker != "w2" {
			t.Fatalf("%s: the worker to follow = %q, %v", tc.name, worker, err)
		}
		switch {
		case tc.late:
			// The child writes its event after its next end; one more
			// read brings that end about, as a harness's change would
			// bring the event.
			sent := false
			k.afterEnd = func() []any {
				if sent {
					return nil
				}
				sent = true
				return []any{changed}
			}
			if err = x.f.Refresh(context.Background()); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			k.read = tc.denied(k)
		case !tc.early:
			k.hangUp()
		}
		var marks []string
		mark := func(line string) {
			marks = append(marks, line)
			k.beforeBegin = nil
			if tc.final != nil {
				k.read = tc.final(k)
			}
		}
		limit := 30 * time.Second
		if tc.want != "" {
			limit = 2 * time.Second
		}
		ctx, cancel = context.WithTimeout(context.Background(), limit)
		err = x.change(ctx, first, worker, mark, t.Logf)
		cancel()
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: change = %v, want an error with %q", tc.name, err, tc.want)
		}
		if held := len(marks) == 1 && marks[0] == markHeld; held != tc.held || len(marks) > 1 {
			t.Errorf("%s: marks %q", tc.name, marks)
		}
	}
}

// The first view the change test starts from names exactly two workers,
// both assigned and neither denied.
func TestTheChangeTestStartsFromTwoAssignedWorkers(t *testing.T) {
	k, x := scripted(t)
	k.read = k.current("view-a", 7, 12, true, 1, "w1")
	ctx, cancel := context.WithTimeout(context.Background(), exchangeLimit)
	defer cancel()
	if _, err := x.install(ctx, t.Logf); err != nil {
		t.Fatal(err)
	}
	st, _, err := x.state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = x.affected(st); err == nil {
		t.Error("a first view with a denied worker was taken")
	}
	one := st
	one.View = &View{Workers: st.View.Workers[:1]}
	if _, err = x.affected(one); err == nil {
		t.Error("a first view with one worker was taken")
	}
}

// The entry in a process of its own, as a harness starts it: this test
// binary again, with the two pipes inherited and the five variables set.
// The scripted child stays in this process, so everything but the child
// crosses a real process boundary.
func TestAdmissionEntryInItsOwnProcess(t *testing.T) {
	k := &bridgeBench{t: t, c: newCell(t), identity: testKey(1), stopped: make(chan struct{})}
	k.c.at = time.Now().Truncate(time.Second)
	fromChild, toBridge, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	fromBridge, toChild, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	k.hangUp = func() { _ = toBridge.Close() }
	k.read = k.current("view-a", 7, 12, true, 1)
	go k.child(bufio.NewScanner(fromBridge), toBridge)

	entry := exec.Command(os.Args[0], "-test.run=^TestAdmissionOverAnInheritedExchange$", "-test.v")
	entry.ExtraFiles = []*os.File{fromChild, toChild}
	scope := `{"operator":"` + k.c.scope.Operator + `","cell":"` + k.c.scope.Cell + `","team":"` + k.c.scope.Team +
		`","controller_key":"` + k.c.scope.ControllerKey + `","epoch":` + strconv.FormatUint(k.c.scope.Epoch, 10) + `}`
	entry.Env = append(os.Environ(),
		envExchange+"=3,4", envPeer+"="+pinned, envScope+"="+scope,
		envAnchor+"="+hex.EncodeToString(public(k.c.root)), envHostKey+"="+hex.EncodeToString(public(k.c.host)))
	out, err := entry.CombinedOutput()
	_ = toChild.Close()
	_ = fromChild.Close()
	<-k.stopped
	k.hangUp()
	_ = fromBridge.Close()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestAdmissionOverAnInheritedExchange") || !strings.Contains(string(out), "installed revision 7 issuance 12") {
		t.Fatalf("the entry in its own process: %v\n%s", err, out)
	}
}

// The change test in a process of its own, with this test as its harness:
// it reads the two marks from that process's standard output and makes
// each step of the change only once it saw the mark before it.
func TestAdmissionChangeEntryInItsOwnProcess(t *testing.T) {
	k := &bridgeBench{t: t, c: newCell(t), identity: testKey(1), stopped: make(chan struct{})}
	k.c.at = time.Now().Truncate(time.Second)
	fromChild, toBridge, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	fromBridge, toChild, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	k.hangUp = func() { _ = toBridge.Close() }
	k.read = k.current("view-a", 7, 12, true, 1)
	go k.child(bufio.NewScanner(fromBridge), toBridge)

	entry := exec.Command(os.Args[0], "-test.run=^TestAdmissionChangeOverAnInheritedExchange$", "-test.v")
	entry.ExtraFiles = []*os.File{fromChild, toChild}
	scope := `{"operator":"` + k.c.scope.Operator + `","cell":"` + k.c.scope.Cell + `","team":"` + k.c.scope.Team +
		`","controller_key":"` + k.c.scope.ControllerKey + `","epoch":` + strconv.FormatUint(k.c.scope.Epoch, 10) + `}`
	entry.Env = append(os.Environ(),
		envExchange+"=3,4", envPeer+"="+pinned, envScope+"="+scope,
		envAnchor+"="+hex.EncodeToString(public(k.c.root)), envHostKey+"="+hex.EncodeToString(public(k.c.host)))
	stdout, err := entry.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	entry.Stderr = entry.Stdout
	if err = entry.Start(); err != nil {
		t.Fatal(err)
	}
	var out []string
	script := func(read func(bridgeRequest) []any) {
		k.mu.Lock()
		k.read = read
		k.mu.Unlock()
	}
	lines := bufio.NewScanner(stdout)
	for lines.Scan() {
		out = append(out, lines.Text())
		switch lines.Text() {
		case markInstalled:
			// The denial: a signal on the open exchange, then no view.
			script(k.superseded(8, "w2"))
			if _, err = io.WriteString(toBridge, `{"event":"changed"}`+"\n"); err != nil {
				t.Fatal(err)
			}
		case markHeld:
			script(k.withdrawn("w2", false, "w2"))
		}
	}
	err = entry.Wait()
	_ = toChild.Close()
	_ = fromChild.Close()
	<-k.stopped
	k.hangUp()
	_ = fromBridge.Close()
	all := strings.Join(out, "\n")
	installed, held := slices.Index(out, markInstalled), slices.Index(out, markHeld)
	if err != nil || installed < 0 || held < installed || !strings.Contains(all, "--- PASS: TestAdmissionChangeOverAnInheritedExchange") ||
		!strings.Contains(all, "worker w2 is withdrawn at revision 8 and denied") {
		t.Fatalf("the change test in its own process: %v, marks at lines %d and %d\n%s", err, installed, held, all)
	}
}
