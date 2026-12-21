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
	"strconv"
	"strings"
	"testing"
	"time"

	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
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

// change waits for the child to signal a change after the install that
// stored first, requires the hold that signal raises, and reads again. It
// returns once a confirmed view of a strictly newer revision is installed
// in which a worker that first was assigned and not denied is withdrawn
// and denied. A signal from before the install, a read that confirms the
// same revision and the end of the exchange are none of that.
func (x *exchangeRun) change(ctx context.Context, first State, logf func(string, ...any)) error {
	x.b.mu.Lock()
	seen := x.atReview
	x.b.mu.Unlock()
	for {
		for {
			n, ended := x.signals()
			if ended != nil {
				return ended
			}
			// The hold follows the count at once; both are waited for.
			if n > seen && x.f.Held() {
				seen = n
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
		st, err := x.install(ctx, logf)
		if err != nil {
			return err
		}
		if st.Bound.Revision <= first.Bound.Revision {
			logf("revision %d is not newer than %d: waiting for another change", st.Bound.Revision, first.Bound.Revision)
			x.b.mu.Lock()
			seen = max(seen, x.atReview)
			x.b.mu.Unlock()
			continue
		}
		for _, was := range first.View.Workers {
			e, ok := st.View.entry(was.Worker)
			if ok && was.Action == Assign && e.Action == Withdraw && x.tr.Denied(e.Worker) {
				logf("worker %s is withdrawn at revision %d and denied", e.Worker, st.Bound.Revision)
				return nil
			}
		}
		return fmt.Errorf("revision %d withdraws and denies no worker that revision %d assigned", st.Bound.Revision, first.Bound.Revision)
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
// input on pipes of its own. Once it logged the installed revision, the
// harness makes the change; the test passes as change describes.
func TestAdmissionChangeOverAnInheritedExchange(t *testing.T) {
	x := inherited(t)
	ctx, cancel := context.WithTimeout(context.Background(), exchangeLimit)
	defer cancel()
	first, err := x.install(ctx, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	if err = x.change(ctx, first, t.Logf); err != nil {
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

// withdrawn is k.current's answer with its first worker withdrawn under a
// new order.
func (k *bridgeBench) withdrawn(envelope string, revision, issuance, deny uint64, denied ...string) func(bridgeRequest) []any {
	return func(req bridgeRequest) []any {
		lines := k.current(envelope, revision, issuance, true, deny, denied...)(req)
		rows := lines[0].(map[string]any)["view"].(map[string]any)["workers"].([]any)
		rows[0] = map[string]any{"worker": "w1", "action": "withdraw", "epoch": k.c.scope.Epoch, "seq": 6, "ref": ref("w1", Withdraw, 6), "resident_only": false}
		return lines
	}
}

// The change the second opt-in test waits for, and what is none: a signal
// from before the install, the same revision confirmed again, a newer
// revision that withdraws or denies nothing, and the end of the exchange.
func TestAdmissionChangeWithAScriptedChild(t *testing.T) {
	changed := map[string]any{"event": "changed"}
	for _, tc := range []struct {
		name string
		// early is a signal beside the first answer, late one after the
		// first install, and next the view read after that.
		early, late bool
		next        func(k *bridgeBench) func(bridgeRequest) []any
		want        string
	}{
		{"a withdrawal and denial after a signal", false, true, func(k *bridgeBench) func(bridgeRequest) []any {
			return k.withdrawn("view-b", 8, 13, 2, "w1")
		}, ""},
		{"a signal before the install alone", true, false, nil, "no change was signalled"},
		{"the same revision again", false, true, func(k *bridgeBench) func(bridgeRequest) []any {
			return k.current("view-a", 7, 12, true, 1)
		}, "no change was signalled"},
		{"a newer revision that withdraws nothing", false, true, func(k *bridgeBench) func(bridgeRequest) []any {
			return k.current("view-b", 8, 13, true, 2, "w1")
		}, "withdraws and denies no worker"},
		{"a withdrawal the deny list does not name", false, true, func(k *bridgeBench) func(bridgeRequest) []any {
			return k.withdrawn("view-b", 8, 13, 1)
		}, "withdraws and denies no worker"},
		{"the child gone after the install", false, false, nil, "the exchange ended"},
	} {
		k, x := scripted(t)
		early, installed := tc.early, false
		k.read = func(req bridgeRequest) []any {
			switch {
			case early:
				early = false
				return append([]any{changed}, k.current("view-a", 7, 12, true, 1)(req)...)
			case installed && tc.next != nil:
				return tc.next(k)(req)
			}
			return k.current("view-a", 7, 12, true, 1)(req)
		}
		ctx, cancel := context.WithTimeout(context.Background(), exchangeLimit)
		first, err := x.install(ctx, t.Logf)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		installed = true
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
			k.read = k.current("view-a", 7, 12, true, 1)
			if err = x.f.Refresh(context.Background()); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			k.read = tc.next(k)
		case tc.next == nil && !tc.early:
			k.hangUp()
		}
		limit := 30 * time.Second
		if tc.want != "" {
			limit = 2 * time.Second
		}
		ctx, cancel = context.WithTimeout(context.Background(), limit)
		err = x.change(ctx, first, t.Logf)
		cancel()
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: change = %v, want an error with %q", tc.name, err, tc.want)
		}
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
