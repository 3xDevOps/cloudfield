package workeradmission

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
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

// admitOverExchange stands a controller's Trust, Reader, Links and
// Refresher on the exchange and reads until a confirmed current view is
// installed. It then requires what a link would be checked with: the
// identity key in force, this controller's certificate for exactly the
// pinned scope, and no hold.
func admitOverExchange(t *testing.T, in exchangeInput, child io.Reader, requests io.Writer, now func() time.Time) {
	t.Helper()
	dir := t.TempDir()
	tr, err := NewTrust(TrustConfig{Anchor: in.anchor, Scope: in.scope, HostKey: in.hostKey, Store: TrustFile{Path: filepath.Join(dir, "trust.json")}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{
		Scope: in.scope, Reader: in.peer, Store: FileStore{Path: filepath.Join(dir, "admission.json")}, Rand: rand.Reader,
		RequestTimeout: 30 * time.Second, Now: now, Denied: tr.Denied,
	})
	if err != nil {
		t.Fatal(err)
	}
	b := &bridge{scope: in.scope, trust: tr, now: now, out: requests, waiting: map[uint64]chan bridgeMessage{}}
	var f *Refresher
	links, err := NewLinks[*conn](LinksConfig{
		Reader: r, Identity: tr.Identity, Controller: tr.Controller, Now: now, Held: func() bool { return f.Held() },
	})
	if err != nil {
		t.Fatal(err)
	}
	f, err = NewRefresher(RefresherConfig{
		Reader: r, Scope: in.scope, Dial: b.dial, Open: b.open, Confirm: b.confirm, Review: links.Review,
		Failed: func(error) {}, Now: now, Every: time.Second, Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	b.review, b.changed = links.Review, f.Invalidate
	go b.serve(child)

	const limit = time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	for attempt := 1; ; attempt++ {
		if err = f.Refresh(ctx); err == nil {
			break
		}
		t.Logf("read %d: %v", attempt, err)
		select {
		case <-ctx.Done():
			t.Fatalf("no confirmed current view within %s; the last read: %v", limit, err)
		case <-time.After(200 * time.Millisecond):
		}
	}
	st, found, err := FileStore{Path: filepath.Join(dir, "admission.json")}.Load()
	if err != nil || !found || st.View == nil || st.View.Head != st.Bound || st.View.Scope != in.scope {
		t.Fatalf("the stored state after a confirmed read: %+v, %v", st, err)
	}
	scope, valid, err := tr.Controller(now())
	if err != nil || scope != in.scope || !valid.covers(now()) {
		t.Fatalf("this controller's certificate: %+v, %+v, %v", scope, valid, err)
	}
	if len(tr.Identity(now())) != 1 || f.Held() || r.RefreshDue() {
		t.Fatalf("%d identity keys in force, held %v, read due %v", len(tr.Identity(now())), f.Held(), r.RefreshDue())
	}
	t.Logf("installed revision %d issuance %d sha256 %x with %d workers", st.Bound.Revision, st.Bound.Issuance, st.Bound.Digest, len(st.View.Workers))
	for _, e := range st.View.Workers {
		t.Logf("worker %s action %d epoch %d seq %d resident-only %v denied %v", e.Worker, e.Action, e.OrderEpoch, e.OrderSeq, e.ResidentOnly, tr.Denied(e.Worker))
	}
}

// TestAdmissionOverAnInheritedExchange runs only for a harness that set
// every variable above. Its child, on the other end of the two pipes, is
// outside this repository.
func TestAdmissionOverAnInheritedExchange(t *testing.T) {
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
	defer func() { _ = requests.Close() }()
	admitOverExchange(t, in, child, requests, time.Now)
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

// The entry over two real pipes, with the scripted child of the bridge
// tests in this process: descriptors and input are as a harness gives
// them, and only the child is a stand-in.
func TestAdmissionOverPipesWithAScriptedChild(t *testing.T) {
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
	first := true
	k.read = func(req bridgeRequest) []any {
		if first {
			first = false
			return k.current("view-a", 7, 12, false, 1)(req)
		}
		return k.current("view-a", 7, 12, true, 1)(req)
	}
	go k.child(bufio.NewScanner(fromBridge), toBridge)
	t.Cleanup(func() {
		_ = toChild.Close()
		<-k.stopped
		k.hangUp()
		_ = fromChild.Close()
		_ = fromBridge.Close()
	})
	in := exchangeInput{peer: pinned, scope: k.c.scope, anchor: public(k.c.root), hostKey: public(k.c.host)}
	admitOverExchange(t, in, fromChild, toChild, func() time.Time { return t0 })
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
