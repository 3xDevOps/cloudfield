package workeradmission

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// bridgeBench is a controller's Trust, Reader, Links and Refresher on a
// bridge whose child is a script in this process.
type bridgeBench struct {
	t        *testing.T
	c        *cell
	identity ed25519.PrivateKey
	store    *memStore
	// trustStore is what tr keeps its state in.
	trustStore *trustStore
	tr         *Trust
	r          *Reader
	links      *Links[*conn]
	f          *Refresher
	b          *bridge

	// read answers the child's next read with the lines to write: a value
	// is written as JSON and a string as it is. A nil read hangs up.
	read func(bridgeRequest) []any
	// mu guards read where a test sets it from another goroutine than
	// the one that waits for the read's answer.
	mu sync.Mutex
	// afterEnd, when set, gives the lines the child writes after it
	// answered an end.
	afterEnd func() []any
	// beforeBegin, when set, gives the lines the child writes just before
	// it answers a begin.
	beforeBegin func() []any
	begins      int
	hangUp      func()
	stopped     chan struct{}
}

func newBridgeBench(t *testing.T) *bridgeBench {
	t.Helper()
	k := &bridgeBench{t: t, c: newCell(t), identity: testKey(1), stopped: make(chan struct{})}
	k.trustStore = &trustStore{}
	k.tr = k.c.trust(k.trustStore)
	h := newHarness(t)
	k.store = h.store
	cfg := h.config(k.c.scope)
	cfg.Denied = k.tr.Denied
	var err error
	if k.r, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return t0 }
	requests, toChild := io.Pipe()
	fromChild, replies := io.Pipe()
	k.hangUp = func() { _ = replies.Close() }
	k.b = &bridge{scope: k.c.scope, trust: k.tr, now: now, out: toChild, waiting: map[uint64]chan bridgeMessage{}}
	if k.links, err = NewLinks[*conn](LinksConfig{
		Reader: k.r, Identity: k.tr.Identity, Controller: k.tr.Controller, Now: now,
		Held: func() bool { return k.f.Held() },
	}); err != nil {
		t.Fatal(err)
	}
	if k.f, err = NewRefresher(RefresherConfig{
		Reader: k.r, Scope: k.c.scope, Dial: k.b.dial, Open: k.b.open, Confirm: k.b.confirm,
		Review: k.links.Review, Failed: func(error) {}, Now: now, Every: time.Hour, Timeout: 30 * time.Second,
	}); err != nil {
		t.Fatal(err)
	}
	k.b.review, k.b.changed = k.links.Review, k.f.Invalidate
	go func() {
		k.b.serve(fromChild)
		_ = fromChild.Close()
	}()
	go k.child(bufio.NewScanner(requests), replies)
	t.Cleanup(func() {
		_ = toChild.Close()
		<-k.stopped
		k.hangUp()
	})
	return k
}

// child answers begin and end itself and each read as k.read says.
func (k *bridgeBench) child(requests *bufio.Scanner, replies io.Writer) {
	defer close(k.stopped)
	for requests.Scan() {
		var req bridgeRequest
		if err := json.Unmarshal(requests.Bytes(), &req); err != nil {
			k.t.Errorf("the bridge wrote %q: %v", requests.Bytes(), err)
			return
		}
		var lines []any
		switch req.Op {
		case "begin":
			k.begins++
			if k.beforeBegin != nil {
				lines = k.beforeBegin()
			}
			lines = append(lines, map[string]any{"id": req.ID, "ok": true, "channel": fmt.Sprintf("%064x", k.begins), "peer": pinned})
		case "end":
			lines = []any{map[string]any{"id": req.ID, "ok": true}}
			if k.afterEnd != nil {
				lines = append(lines, k.afterEnd()...)
			}
		case "read":
			k.mu.Lock()
			read := k.read
			k.mu.Unlock()
			if read == nil {
				k.hangUp()
				continue
			}
			lines = read(req)
		}
		for _, line := range lines {
			raw, isRaw := line.(string)
			if !isRaw {
				b, err := json.Marshal(line)
				if err != nil {
					k.t.Errorf("marshal a child line: %v", err)
					return
				}
				raw = string(b)
			}
			if _, err := io.WriteString(replies, raw+"\n"); err != nil {
				return
			}
		}
	}
}

// childAnswer is the child's answer to req with the members of more.
func childAnswer(req bridgeRequest, more map[string]any) map[string]any {
	m := map[string]any{"id": req.ID, "ok": true, "scope": req.Scope, "channel": req.Channel, "nonce": req.Nonce}
	for key, value := range more {
		m[key] = value
	}
	return m
}

func (k *bridgeBench) evidence(deny uint64, denied ...string) map[string]any {
	e := k.c.evidence(k.identity, 1, 1, deny, denied...)
	return map[string]any{"key_certificate": e.KeyCertificate, "floor": e.Floor, "team_certificate": e.TeamCertificate, "deny_list": e.DenyList}
}

// current is a read answered with the view named envelope at revision and
// issuance, which assigns w1 and w2, beside deny list number deny.
func (k *bridgeBench) current(envelope string, revision, issuance uint64, confirmed bool, deny uint64, denied ...string) func(bridgeRequest) []any {
	return func(req bridgeRequest) []any {
		sum := sha256.Sum256([]byte(envelope))
		row := func(worker string) map[string]any {
			return map[string]any{"worker": worker, "action": "assign", "epoch": k.c.scope.Epoch, "seq": 5, "ref": ref(worker, Assign, 5), "resident_only": false}
		}
		more := map[string]any{
			"status": "current", "revision": revision, "issuance": issuance, "sha256": hex.EncodeToString(sum[:]), "envelope": envelope,
			"view":     map[string]any{"issued_at": signed.At(k.c.at), "not_after": signed.At(k.c.at.Add(MaxLife)), "workers": []any{row("w1"), row("w2")}},
			"evidence": k.evidence(deny, denied...),
		}
		if confirmed {
			more["confirmed"] = true
		} else {
			more["reason"] = "the second sample differs"
		}
		return []any{childAnswer(req, more)}
	}
}

func (k *bridgeBench) refresh(read func(bridgeRequest) []any) error {
	k.read = read
	return k.f.Refresh(context.Background())
}

func (k *bridgeBench) open(worker string, seed byte) (*conn, error) {
	on := &conn{}
	_, err := k.links.Open(Presented{
		PeerKey: public(testKey(seed)),
		MachineCertificate: seal(k.t, k.identity, signed.MachineCertificate, fleetv1.MachineCertificate{
			Version: fleetv1.Version, Operator: k.c.scope.Operator, CellID: k.c.scope.Cell, WorkerID: worker,
			PublicKey: placementv1.ControllerName(public(testKey(seed))), Classes: []string{},
			IssuedAt: signed.At(t0.Add(-time.Hour)), NotAfter: signed.At(t0.Add(23 * time.Hour)),
		}),
		OrderAction: Assign, OrderRef: ref(worker, Assign, 5), OrderEpoch: k.c.scope.Epoch, OrderSeq: 5,
	}, on, on.shut)
	return on, err
}

func TestBridgeInstallsAConfirmedViewWithItsEvidence(t *testing.T) {
	k := newBridgeBench(t)
	if _, err := k.open("w1", 11); err == nil {
		t.Fatal("a link opened with nothing read")
	}
	if err := k.refresh(k.current("view-a", 7, 12, true, 1)); err != nil {
		t.Fatal(err)
	}
	if k.f.Held() || len(k.tr.Identity(t0)) != 1 || k.store.st.Bound.Revision != 7 {
		t.Fatalf("held %v, %d identity keys, bound %+v", k.f.Held(), len(k.tr.Identity(t0)), k.store.st.Bound)
	}
	if _, err := k.open("w1", 11); err != nil {
		t.Fatal(err)
	}
}

// What restricts is in force when its answer arrives, confirmed or not: a
// deny list beside a view that is not confirmed, and beside no view at all.
func TestBridgeTakesRestrictionsWithoutConfirmation(t *testing.T) {
	k := newBridgeBench(t)
	if err := k.refresh(k.current("view-a", 7, 12, true, 1)); err != nil {
		t.Fatal(err)
	}
	on1, err := k.open("w1", 11)
	if err != nil {
		t.Fatal(err)
	}
	on2, err := k.open("w2", 12)
	if err != nil {
		t.Fatal(err)
	}

	err = k.refresh(k.current("view-b", 8, 13, false, 2, "w1"))
	wantErr(t, err, ErrChangePending)
	if on1.shuts != 1 || on2.shuts != 0 || !k.tr.Denied("w1") || k.store.st.Bound.Revision != 7 || !k.f.Held() {
		t.Fatalf("after an unconfirmed view beside a deny list: w1 shut %d, w2 shut %d, w1 denied %v, bound %+v, held %v",
			on1.shuts, on2.shuts, k.tr.Denied("w1"), k.store.st.Bound, k.f.Held())
	}

	err = k.refresh(func(req bridgeRequest) []any {
		return []any{childAnswer(req, map[string]any{"status": "superseded", "min_revision": 9, "evidence": k.evidence(3, "w1", "w2")})}
	})
	if err == nil {
		t.Fatal("Refresh returned nil with no current view")
	}
	if on2.shuts != 1 || k.store.st.MinRevision != 9 || !k.f.Held() {
		t.Fatalf("after a superseded answer beside a deny list: w2 shut %d, floor %d, held %v", on2.shuts, k.store.st.MinRevision, k.f.Held())
	}

	err = k.refresh(func(req bridgeRequest) []any {
		return []any{childAnswer(req, map[string]any{"status": "recovery-unconfirmed", "evidence": k.evidence(4, "w1", "w2", "w3")})}
	})
	if err == nil || !k.tr.Denied("w3") || !k.store.st.NeedLiveRead {
		t.Fatalf("after recovery-unconfirmed beside a deny list: %v, w3 denied %v, hold stored %v", err, k.tr.Denied("w3"), k.store.st.NeedLiveRead)
	}

	// A view beside evidence that is refused is not confirmed.
	stale := k.current("view-c", 9, 14, true, 3)
	wantErr(t, k.refresh(stale), ErrChangePending)
	if err = k.refresh(k.current("view-c", 9, 14, true, 5, "w1", "w2", "w3")); err != nil {
		t.Fatal(err)
	}
	if k.f.Held() {
		t.Fatal("held after a confirmed read with whole evidence")
	}
	_, err = k.open("w1", 11)
	wantErr(t, err, ErrDenied)
}

// A child that started again holds nothing of what the first saw. A newer
// list from it that leaves out a worker the Trust holds as denied lifts
// nothing and confirms nothing, here and after this side restarted on its
// stored state; the higher floor that came with it is kept.
func TestBridgeKeepsHeldDenialsFromARestartedChild(t *testing.T) {
	k := newBridgeBench(t)
	if err := k.refresh(k.current("view-a", 7, 12, true, 2, "w2")); err != nil {
		t.Fatal(err)
	}
	second := testKey(2)
	rotated := func(deny uint64, denied ...string) func(bridgeRequest) []any {
		return func(req bridgeRequest) []any {
			lines := k.current("view-b", 8, 13, true, deny, denied...)(req)
			e := k.c.evidence(second, 2, 2, deny, denied...)
			lines[0].(map[string]any)["evidence"] = map[string]any{
				"key_certificate": e.KeyCertificate, "floor": e.Floor, "team_certificate": e.TeamCertificate, "deny_list": e.DenyList,
			}
			return lines
		}
	}
	err := k.refresh(rotated(3))
	wantErr(t, err, ErrChangePending)
	for _, tr := range []*Trust{k.tr, k.c.trust(k.trustStore)} {
		got := tr.Identity(t0)
		if !tr.Denied("w2") || tr.st.DenyList.Seq != 2 || tr.st.FloorSeq != 2 || len(got) != 1 || !got[0].Equal(public(second)) {
			t.Fatalf("after a newer list that omits w2: w2 denied %v, list %d, floor %d, %d keys", tr.Denied("w2"), tr.st.DenyList.Seq, tr.st.FloorSeq, len(got))
		}
	}
	if k.store.st.Bound.Revision != 7 || !k.f.Held() {
		t.Fatalf("bound %+v, held %v", k.store.st.Bound, k.f.Held())
	}

	// A newer list that still names it is taken, and its view installs.
	if err = k.refresh(rotated(4, "w2", "w3")); err != nil {
		t.Fatal(err)
	}
	if !k.tr.Denied("w2") || !k.tr.Denied("w3") || k.tr.st.DenyList.Seq != 4 || k.f.Held() {
		t.Fatalf("w2 denied %v, w3 denied %v, list %d, held %v", k.tr.Denied("w2"), k.tr.Denied("w3"), k.tr.st.DenyList.Seq, k.f.Held())
	}
}

// A change the child signals while it answers a read is not answered by
// that read, even one the child marked confirmed.
func TestBridgeHoldsOnASignalDuringARead(t *testing.T) {
	k := newBridgeBench(t)
	if err := k.refresh(k.current("view-a", 7, 12, true, 1)); err != nil {
		t.Fatal(err)
	}
	err := k.refresh(func(req bridgeRequest) []any {
		return append([]any{map[string]any{"event": "changed"}}, k.current("view-b", 8, 13, true, 1)(req)...)
	})
	wantErr(t, err, ErrChangePending)
	if !k.f.Held() || k.store.st.Bound.Revision != 7 {
		t.Fatalf("held %v, bound %+v", k.f.Held(), k.store.st.Bound)
	}
	if _, err = k.open("w1", 11); err == nil {
		t.Fatal("a link opened while a signalled change was unanswered")
	}
	if err = k.refresh(k.current("view-b", 8, 13, true, 1)); err != nil || k.f.Held() {
		t.Fatalf("the read after the signal = %v, held %v", err, k.f.Held())
	}
}

// When the child is gone, or writes a line this side does not read, the
// exchange is over: the read fails, nothing after it is confirmed, and new
// links and creates are held.
func TestBridgeHoldsWhenTheExchangeEnds(t *testing.T) {
	for name, line := range map[string]any{
		"the child hangs up":         nil,
		"no JSON":                    "view-b",
		"an unknown key":             `{"id":3,"ok":true,"later":1}`,
		"a key twice":                `{"id":3,"ok":true,"ok":true}`,
		"a null":                     `{"id":3,"ok":true,"view":null}`,
		"an event with more":         `{"event":"changed","reason":"x"}`,
		"another event":              `{"event":"ready"}`,
		"an answer nothing asked":    `{"id":99,"ok":true}`,
		"a time in another form":     `{"id":3,"ok":true,"view":{"issued_at":"2030-01-02T03:00:00+00:00","not_after":"2030-01-03T03:00:00Z","workers":[]}}`,
		"a counter that is no count": `{"id":3,"ok":true,"revision":1.5}`,
	} {
		k := newBridgeBench(t)
		if err := k.refresh(k.current("view-a", 7, 12, true, 1)); err != nil {
			t.Fatal(err)
		}
		on, err := k.open("w1", 11)
		if err != nil {
			t.Fatal(err)
		}
		var read func(bridgeRequest) []any
		if line != nil {
			read = func(bridgeRequest) []any { return []any{line} }
		}
		if err = k.refresh(read); err == nil {
			t.Errorf("%s: Refresh returned nil", name)
		}
		if err = k.refresh(k.current("view-b", 8, 13, true, 1)); err == nil {
			t.Errorf("%s: a read after the exchange ended returned nil", name)
		}
		if !k.f.Held() || k.store.st.Bound.Revision != 7 {
			t.Errorf("%s: held %v, bound %+v", name, k.f.Held(), k.store.st.Bound)
		}
		if _, err = k.open("w2", 12); err == nil {
			t.Errorf("%s: a link opened after the exchange ended", name)
		}
		if _, _, err = k.links.ForResident(k.c.scope, "w1"); err != nil || on.shuts != 0 {
			t.Errorf("%s: the open link: %v, shut %d times", name, err, on.shuts)
		}
	}
}

// An answer that is not to the request sent, or is not whole, is none:
// nothing of it is taken, its evidence included.
func TestBridgeTakesOnlyAWholeAnswerToItsOwnRead(t *testing.T) {
	k := newBridgeBench(t)
	if err := k.refresh(k.current("view-a", 7, 12, true, 1)); err != nil {
		t.Fatal(err)
	}
	edit := func(change func(m map[string]any)) func(bridgeRequest) []any {
		return func(req bridgeRequest) []any {
			lines := k.current("view-b", 8, 13, true, 2, "w1")(req)
			change(lines[0].(map[string]any))
			return lines
		}
	}
	for name, read := range map[string]func(bridgeRequest) []any{
		"another nonce":   edit(func(m map[string]any) { m["nonce"] = "00000000000000000000000000000000" }),
		"another channel": edit(func(m map[string]any) { m["channel"] = fmt.Sprintf("%064x", 99) }),
		"another scope": edit(func(m map[string]any) {
			s := *m["scope"].(*storedScope)
			s.Team = "tbbbbbbbbbbbb"
			m["scope"] = s
		}),
		"an error": func(req bridgeRequest) []any {
			return []any{map[string]any{"id": req.ID, "error": "unavailable"}}
		},
	} {
		if err := k.refresh(read); err == nil {
			t.Errorf("Refresh with %s returned nil", name)
		}
		if k.tr.Denied("w1") || k.store.st.Bound.Revision != 7 {
			t.Errorf("with %s: w1 denied %v, bound %+v", name, k.tr.Denied("w1"), k.store.st.Bound)
		}
	}
	if _, err := k.open("w1", 11); err != nil {
		t.Fatalf("the view read before still admits: %v", err)
	}
	// A whole answer whose digest is not that of its bytes is bound and
	// not installed.
	err := k.refresh(edit(func(m map[string]any) { m["sha256"] = hex.EncodeToString(make([]byte, 32)) }))
	wantErr(t, err, ErrInvalidView)
}
