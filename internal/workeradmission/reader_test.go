package workeradmission

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	t0    = time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)
	scope = Scope{Operator: "op", Cell: "cell-1", Team: "team-a", ControllerKey: "ctl-key-1", Epoch: 3}
)

const pinned = "reader-1"

// memStore stands in for the durable store: it keeps a deep copy per save
// and can fail a write or be rolled back to an earlier copy.
type memStore struct {
	st       State
	found    bool
	failSave bool
	failLoad bool
	onSave   func()
}

func copyState(st State) State {
	if st.View != nil {
		v := *st.View
		v.Workers = slices.Clone(v.Workers)
		st.View = &v
	}
	return st
}

func (m *memStore) Load() (State, bool, error) {
	if m.failLoad {
		return State{}, false, errors.New("disk read failed")
	}
	return copyState(m.st), m.found, nil
}

func (m *memStore) Save(st State) error {
	if m.onSave != nil {
		m.onSave()
	}
	if m.failSave {
		return errors.New("disk write failed")
	}
	m.st, m.found = copyState(st), true
	return nil
}

type counter struct{ n byte }

func (c *counter) Read(p []byte) (int, error) {
	c.n++
	for i := range p {
		p[i] = c.n
	}
	return len(p), nil
}

type harness struct {
	t      *testing.T
	store  *memStore
	rand   *counter
	denied map[string]bool
	r      *Reader
	now    time.Time
	chans  int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, store: &memStore{}, rand: &counter{}, denied: map[string]bool{}, now: t0}
	h.restart()
	return h
}

func (h *harness) config(s Scope) Config {
	return Config{
		Scope: s, Reader: pinned, Store: h.store, Rand: h.rand, RequestTimeout: time.Minute,
		Now:    func() time.Time { return h.now },
		Denied: func(w string) bool { return h.denied[w] },
	}
}

func (h *harness) restart() {
	h.t.Helper()
	r, err := New(h.config(scope))
	if err != nil {
		h.t.Fatalf("New: %v", err)
	}
	h.r = r
}

func (h *harness) begin() Request {
	h.t.Helper()
	h.chans++
	req, err := h.r.Begin("chan-" + string(rune('a'+h.chans)))
	if err != nil {
		h.t.Fatalf("Begin: %v", err)
	}
	return req
}

func answer(req Request, kind Kind) Response {
	return Response{Channel: req.Channel, Peer: pinned, Nonce: req.Nonce, Scope: scope, Kind: kind}
}

func (h *harness) current(head Head, v *View) error {
	resp := answer(h.begin(), Current)
	resp.Head, resp.View = head, v
	return h.r.Apply(resp)
}

func (h *harness) install(v *View) {
	h.t.Helper()
	if err := h.current(v.Head, v); err != nil {
		h.t.Fatalf("install %d/%d: %v", v.Head.Revision, v.Head.Issuance, err)
	}
}

func (h *harness) superseded(min uint64) error {
	resp := answer(h.begin(), Superseded)
	resp.MinRevision = min
	return h.r.Apply(resp)
}

func (h *harness) unconfirmed() error {
	return h.r.Apply(answer(h.begin(), RecoveryUnconfirmed))
}

func (h *harness) admit(worker string) (Admission, error) {
	return h.r.Admit(candidate(worker, Assign, 5))
}

func (h *harness) wantAdmit(worker string, want error) {
	h.t.Helper()
	if _, err := h.admit(worker); !errors.Is(err, want) {
		h.t.Fatalf("Admit(%s) = %v, want %v", worker, err, want)
	}
}

func wantErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func head(rev, iss uint64, tag byte) Head {
	return Head{Revision: rev, Issuance: iss, Digest: [32]byte{tag}}
}

func ref(worker string, action Action, seq uint64) string {
	return fmt.Sprintf("%060x%02x%02x", worker, int(action), seq)
}

func entry(worker string, action Action, seq uint64) Entry {
	return Entry{Worker: worker, Action: action, OrderEpoch: scope.Epoch, OrderSeq: seq, OrderRef: ref(worker, action, seq)}
}

func resident(worker string, seq uint64) Entry {
	e := entry(worker, Withdraw, seq)
	e.ResidentOnly = true
	return e
}

func view(hd Head, entries ...Entry) *View {
	return &View{Scope: scope, Head: hd, IssuedAt: t0, ExpiresAt: t0.Add(MaxLife), Complete: true, Workers: entries}
}

func candidate(worker string, action Action, seq uint64) Candidate {
	valid := Validity{NotBefore: t0.Add(-time.Hour), NotAfter: t0.Add(48 * time.Hour)}
	return Candidate{
		Controller: scope, ControllerCert: valid,
		Worker: worker, WorkerOperator: scope.Operator, WorkerCell: scope.Cell, WorkerCert: valid,
		OrderAction: action, OrderRef: ref(worker, action, seq), OrderEpoch: scope.Epoch, OrderSeq: seq,
	}
}

var (
	h712 = head(7, 12, 1)
	h813 = head(8, 13, 2)
)

func v712() *View { return view(h712, entry("w1", Assign, 5), entry("w2", Assign, 5)) }
func v813() *View { return view(h813, entry("w1", Assign, 5)) }

func TestColdStartAdmitsOnlyAfterACurrentRead(t *testing.T) {
	h := newHarness(t)
	h.wantAdmit("w1", ErrNoLiveRead)
	if !h.r.RefreshDue() {
		t.Fatal("a closed reader owes a read")
	}

	h.install(v712())
	for _, w := range []string{"w1", "w2"} {
		a, err := h.admit(w)
		if err != nil || a.ResidentOnly || a.OrderRef != ref(w, Assign, 5) {
			t.Fatalf("Admit(%s) = %+v, %v", w, a, err)
		}
	}
	h.wantAdmit("w3", ErrNotAssigned)
}

func TestRestartIsClosedUntilACurrentRead(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	h.restart()
	h.wantAdmit("w1", ErrNoLiveRead)

	wantErr(t, h.current(head(6, 11, 9), view(head(6, 11, 9), entry("w3", Assign, 5))), ErrStale)
	h.wantAdmit("w1", ErrNoLiveRead)

	if err := h.current(h712, v712()); err != nil {
		t.Fatalf("unchanged head: %v", err)
	}
	h.wantAdmit("w1", nil)
}

func TestSupersessionHoldsUntilTheBoundReplacementInstalls(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	if err := h.superseded(8); err != nil {
		t.Fatalf("superseded: %v", err)
	}
	h.wantAdmit("w1", ErrSuperseded)
	if got := h.store.st; got.MinRevision != 8 || got.Bound != h712 {
		t.Fatalf("stored min %d bound %+v, want 8 and 7/12 kept as the issuance mark", got.MinRevision, got.Bound)
	}

	wantErr(t, h.current(h712, v712()), ErrStale)
	h8at11 := head(8, 11, 3)
	wantErr(t, h.current(h8at11, view(h8at11, entry("w1", Assign, 5))), ErrStale)
	h8at12 := head(8, 12, 3)
	wantErr(t, h.current(h8at12, view(h8at12, entry("w1", Assign, 5))), ErrConflict)
	wantErr(t, h.superseded(7), ErrStale)
	h.wantAdmit("w1", ErrSuperseded)

	wantErr(t, h.current(h813, nil), ErrNoPayload)
	h.wantAdmit("w1", ErrSuperseded)
	h.restart()
	other := head(8, 13, 4)
	wantErr(t, h.current(other, view(other, entry("w1", Assign, 5), entry("w2", Assign, 5))), ErrConflict)
	h.wantAdmit("w2", ErrSuperseded)

	h.install(v813())
	h.wantAdmit("w1", nil)
	h.wantAdmit("w2", ErrNotAssigned)
}

func TestNewerRestrictionDefeatsADelayedInstall(t *testing.T) {
	h := newHarness(t)
	h.install(v712())

	delayed := answer(h.begin(), Current)
	delayed.Head, delayed.View = h813, v813()
	if err := h.superseded(9); err != nil {
		t.Fatalf("superseded: %v", err)
	}
	wantErr(t, h.r.Apply(delayed), ErrRequest)
	h.wantAdmit("w1", ErrSuperseded)

	wantErr(t, h.current(h813, v813()), ErrStale)
	h.wantAdmit("w1", ErrSuperseded)
	if h.store.st.View.Head != h712 || h.store.st.MinRevision != 9 {
		t.Fatalf("stored %+v", h.store.st)
	}
}

func TestFloorRaisedWhileTheBoundBytesAreStillMissing(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	if err := h.superseded(8); err != nil {
		t.Fatal(err)
	}
	wantErr(t, h.current(h813, nil), ErrNoPayload)

	retry := answer(h.begin(), Current)
	retry.Head, retry.View = h813, v813()
	if err := h.superseded(9); err != nil {
		t.Fatal(err)
	}
	if got := h.store.st; got.MinRevision != 9 || got.Bound != h813 || got.View.Head != h712 {
		t.Fatalf("stored %+v, want floor 9 with 8/13 bound and 7/12 the last view", got)
	}
	wantErr(t, h.r.Apply(retry), ErrRequest)
	wantErr(t, h.current(h813, v813()), ErrStale)
	h.wantAdmit("w1", ErrSuperseded)

	h.restart()
	h.wantAdmit("w1", ErrSuperseded)
	h914 := head(9, 14, 5)
	h.install(view(h914, entry("w2", Assign, 5)))
	h.wantAdmit("w2", nil)
	h.wantAdmit("w1", ErrNotAssigned)
}

func TestStaleAnswerAfterALaterView(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	old := answer(h.begin(), Superseded)
	old.MinRevision = 8
	h.install(v813())
	wantErr(t, h.r.Apply(old), ErrRequest)
	h.wantAdmit("w1", nil)
}

func TestFailedRestrictionWriteStaysClosedAcrossAnOfflineRestart(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	h.store.failSave = true
	if err := h.superseded(9); err == nil {
		t.Fatal("a failed write must be reported")
	}
	h.wantAdmit("w1", ErrSuperseded)

	h.store.failSave = false
	h.restart()
	if h.store.st.MinRevision != 7 {
		t.Fatalf("test setup: the store should still hold the old state, has min %d", h.store.st.MinRevision)
	}
	h.wantAdmit("w1", ErrNoLiveRead)
}

func TestFailedInstallWriteStaysClosed(t *testing.T) {
	h := newHarness(t)
	h.store.failSave = true
	if err := h.current(h712, v712()); err == nil {
		t.Fatal("a failed write must be reported")
	}
	h.wantAdmit("w1", ErrNoLiveRead)

	h.store.failSave = false
	h.install(v712())
	h.wantAdmit("w1", nil)
}

func TestLoadFailureGivesNoReader(t *testing.T) {
	h := newHarness(t)
	h.store.failLoad = true
	if _, err := New(h.config(scope)); err == nil {
		t.Fatal("New must fail when the store cannot be read")
	}
}

func TestRestoredOlderStoreCannotReopenAWithdrawnWorker(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	before := copyState(h.store.st)
	h.install(v813())

	h.store.st = before
	h.restart()
	h.wantAdmit("w2", ErrNoLiveRead)
	h.install(v813())
	h.wantAdmit("w2", ErrNotAssigned)
}

func TestRecoveryUnconfirmedIsDurableAndOrdinaryLossIsNot(t *testing.T) {
	h := newHarness(t)
	h.install(v712())

	req := h.begin()
	h.r.Abandon(req.Channel)
	wantErr(t, h.r.Apply(answer(req, RecoveryUnconfirmed)), ErrRequest)
	h.wantAdmit("w1", nil)

	if err := h.unconfirmed(); err != nil {
		t.Fatalf("unconfirmed: %v", err)
	}
	h.wantAdmit("w1", ErrRecoveryUnconfirmed)
	h.r.Abandon("chan-none")
	h.restart()
	h.wantAdmit("w1", ErrRecoveryUnconfirmed)

	h9 := head(9, 14, 5)
	if err := h.superseded(8); err != nil {
		t.Fatalf("superseded: %v", err)
	}
	h.wantAdmit("w1", ErrRecoveryUnconfirmed)
	wantErr(t, h.current(h9, nil), ErrNoPayload)
	h.wantAdmit("w1", ErrRecoveryUnconfirmed)

	h.install(view(h9, entry("w1", Assign, 5)))
	h.wantAdmit("w1", nil)
	if h.store.st.NeedLiveRead {
		t.Fatal("an installed current view clears the requirement")
	}
}

func TestOnlyTheMatchingAuthenticatedAnswerCounts(t *testing.T) {
	bad := map[string]func(*Response){
		"wrong peer":    func(r *Response) { r.Peer = "writer-1" },
		"wrong channel": func(r *Response) { r.Channel = "relay-chan" },
		"wrong nonce":   func(r *Response) { r.Nonce[0] ^= 1 },
	}
	for name, mutate := range bad {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.install(v712())
			req := h.begin()
			for _, kind := range []Kind{RecoveryUnconfirmed, Superseded, Current} {
				resp := answer(req, kind)
				resp.MinRevision, resp.Head, resp.View = 9, h813, v813()
				mutate(&resp)
				wantErr(t, h.r.Apply(resp), ErrRequest)
			}
			h.wantAdmit("w2", nil)
			if h.store.st.NeedLiveRead || h.store.st.MinRevision != 7 {
				t.Fatalf("stored state changed: %+v", h.store.st)
			}
			if err := h.r.Apply(answer(req, RecoveryUnconfirmed)); err != nil {
				t.Fatalf("the real answer must still be accepted: %v", err)
			}
		})
	}

	t.Run("replay", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		req := h.begin()
		resp := answer(req, Current)
		resp.Head, resp.View = h712, v712()
		if err := h.r.Apply(resp); err != nil {
			t.Fatal(err)
		}
		again := answer(req, RecoveryUnconfirmed)
		wantErr(t, h.r.Apply(again), ErrRequest)
		h.wantAdmit("w1", nil)
	})

	t.Run("timeout", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		req := h.begin()
		h.now = h.now.Add(time.Minute + time.Second)
		wantErr(t, h.r.Apply(answer(req, RecoveryUnconfirmed)), ErrRequest)
		h.now = t0
		wantErr(t, h.r.Apply(answer(req, RecoveryUnconfirmed)), ErrRequest)
		h.wantAdmit("w1", nil)
	})

	t.Run("answer for another scope closes", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		resp := answer(h.begin(), Current)
		resp.Scope.Team, resp.Head = "team-b", h712
		wantErr(t, h.r.Apply(resp), ErrScope)
		h.wantAdmit("w1", ErrNoLiveRead)
	})

	t.Run("unknown kind closes", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		wantErr(t, h.r.Apply(answer(h.begin(), 0)), ErrRequest)
		h.wantAdmit("w1", ErrNoLiveRead)
	})
}

func TestEqualCountersNeedEqualContent(t *testing.T) {
	t.Run("changed facts at an equal revision", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		h713 := head(7, 13, 6)
		wantErr(t, h.current(h713, view(h713, entry("w1", Assign, 5), entry("w3", Assign, 5))), ErrConflict)
		h.wantAdmit("w1", ErrNoLiveRead)
		h.wantAdmit("w3", ErrNoLiveRead)

		h.install(view(h713, entry("w1", Assign, 5), entry("w2", Assign, 5)))
		h.wantAdmit("w2", nil)
	})

	t.Run("reissue of the installed head cannot extend its life", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		longer := v712()
		longer.IssuedAt, longer.ExpiresAt = t0.Add(time.Hour), t0.Add(time.Hour+MaxLife)
		h.now = t0.Add(2 * time.Hour)
		wantErr(t, h.current(h712, longer), ErrConflict)
		h.wantAdmit("w1", ErrNoLiveRead)

		if err := h.current(h712, v712()); err != nil {
			t.Fatal(err)
		}
		h.now = t0.Add(MaxLife)
		h.wantAdmit("w1", ErrExpired)
	})

	t.Run("refresh at an equal revision without bytes stays closed", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		wantErr(t, h.current(head(7, 13, 6), nil), ErrNoPayload)
		h.wantAdmit("w1", ErrNoLiveRead)
	})
}

func TestViewChecks(t *testing.T) {
	cases := map[string]struct {
		mutate func(*View)
		want   error
	}{
		"incomplete":         {func(v *View) { v.Complete = false }, ErrInvalidView},
		"other team":         {func(v *View) { v.Scope.Team = "team-b" }, ErrScope},
		"other epoch":        {func(v *View) { v.Scope.Epoch = 2 }, ErrScope},
		"other controller":   {func(v *View) { v.Scope.ControllerKey = "ctl-key-2" }, ErrScope},
		"other head":         {func(v *View) { v.Head.Digest[1] = 1 }, ErrInvalidView},
		"life over the cap":  {func(v *View) { v.ExpiresAt = v.ExpiresAt.Add(time.Second) }, ErrInvalidView},
		"no life":            {func(v *View) { v.ExpiresAt = v.IssuedAt }, ErrInvalidView},
		"not yet issued":     {func(v *View) { v.IssuedAt = t0.Add(time.Second) }, ErrExpired},
		"expired":            {func(v *View) { v.IssuedAt, v.ExpiresAt = t0.Add(-2*time.Hour), t0 }, ErrExpired},
		"repeated worker":    {func(v *View) { v.Workers[1] = v.Workers[0] }, ErrInvalidView},
		"unsorted":           {func(v *View) { slices.Reverse(v.Workers) }, ErrInvalidView},
		"unnamed worker":     {func(v *View) { v.Workers[0].Worker = "" }, ErrInvalidView},
		"unknown action":     {func(v *View) { v.Workers[0].Action = 0 }, ErrInvalidView},
		"coverage on assign": {func(v *View) { v.Workers[0].ResidentOnly = true }, ErrInvalidView},
		"short reference":    {func(v *View) { v.Workers[0].OrderRef = "ab" }, ErrInvalidView},
		"uppercase reference": {func(v *View) {
			v.Workers[0].OrderRef = strings.Repeat("A", 64)
		}, ErrInvalidView},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.install(v712())
			v := v813()
			v.Workers = append(v.Workers, entry("w2", Assign, 5))
			tc.mutate(v)
			wantErr(t, h.current(h813, v), tc.want)
			h.wantAdmit("w1", ErrSuperseded)
			if h.store.st.Bound != h813 || h.store.st.View.Head != h712 {
				t.Fatalf("the head must be bound and the old view kept: %+v", h.store.st)
			}
		})
	}

	t.Run("empty head", func(t *testing.T) {
		h := newHarness(t)
		wantErr(t, h.current(Head{Revision: 1, Issuance: 1}, nil), ErrInvalidView)
		wantErr(t, h.current(Head{Revision: 1, Digest: [32]byte{1}}, nil), ErrInvalidView)
	})
}

func TestEmptyViewRemovesEveryWorker(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	a, err := h.admit("w1")
	if err != nil {
		t.Fatal(err)
	}
	h.install(view(h813))
	h.wantAdmit("w1", ErrNotAssigned)
	if _, err := h.r.Review(a); !errors.Is(err, ErrNotAssigned) {
		t.Fatalf("Review = %v, want the link closed", err)
	}
}

func TestAdmitBindsTheExactWorkerAndOrder(t *testing.T) {
	cases := map[string]struct {
		mutate func(*Candidate)
		want   error
	}{
		"other reference":        {func(c *Candidate) { c.OrderRef = ref("w1", Assign, 6) }, ErrOrderMismatch},
		"other sequence":         {func(c *Candidate) { c.OrderSeq = 6 }, ErrOrderMismatch},
		"other action":           {func(c *Candidate) { c.OrderAction = Withdraw }, ErrOrderMismatch},
		"other order epoch":      {func(c *Candidate) { c.OrderEpoch = 2 }, ErrOrderMismatch},
		"another worker's order": {func(c *Candidate) { c.Worker = "w2" }, ErrOrderMismatch},
		"unlisted worker":        {func(c *Candidate) { c.Worker = "w3" }, ErrNotAssigned},
		"controller epoch":       {func(c *Candidate) { c.Controller.Epoch = 4 }, ErrScope},
		"controller key":         {func(c *Candidate) { c.Controller.ControllerKey = "ctl-key-2" }, ErrScope},
		"controller team":        {func(c *Candidate) { c.Controller.Team = "team-b" }, ErrScope},
		"worker cell":            {func(c *Candidate) { c.WorkerCell = "cell-2" }, ErrScope},
		"worker operator":        {func(c *Candidate) { c.WorkerOperator = "op-2" }, ErrScope},
		"worker cert expired":    {func(c *Candidate) { c.WorkerCert.NotAfter = t0 }, ErrCertificate},
		"worker cert early":      {func(c *Candidate) { c.WorkerCert.NotBefore = t0.Add(time.Second) }, ErrCertificate},
		"controller cert":        {func(c *Candidate) { c.ControllerCert.NotAfter = t0 }, ErrCertificate},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.install(v712())
			c := candidate("w1", Assign, 5)
			tc.mutate(&c)
			_, err := h.r.Admit(c)
			wantErr(t, err, tc.want)
		})
	}

	t.Run("order from an earlier epoch", func(t *testing.T) {
		h := newHarness(t)
		old := entry("w1", Assign, 5)
		old.OrderEpoch = 2
		h.install(view(h712, old))
		c := candidate("w1", Assign, 5)
		c.OrderEpoch = 2
		_, err := h.r.Admit(c)
		wantErr(t, err, ErrOrderMismatch)
	})
}

func TestDenialRefusesAndClosesAtOnce(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	a, err := h.admit("w1")
	if err != nil {
		t.Fatal(err)
	}
	h.denied["w1"] = true
	h.wantAdmit("w1", ErrDenied)
	if _, err := h.r.Review(a); !errors.Is(err, ErrDenied) {
		t.Fatalf("Review = %v", err)
	}
	h.wantAdmit("w2", nil)
}

func TestOfflineWindowEndsWithTheViewAndKeepsLinks(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	a, err := h.admit("w1")
	if err != nil {
		t.Fatal(err)
	}

	h.now = t0.Add(RenewAfter - time.Second)
	if h.r.RefreshDue() {
		t.Fatal("not due before the renewal age")
	}
	h.now = t0.Add(RenewAfter)
	if !h.r.RefreshDue() {
		t.Fatal("due at the renewal age")
	}
	h.r.Abandon(h.begin().Channel)
	h.now = t0.Add(MaxLife - time.Second)
	h.wantAdmit("w2", nil)

	h.now = t0.Add(MaxLife)
	h.wantAdmit("w2", ErrExpired)
	if only, err := h.r.Review(a); err != nil || only {
		t.Fatalf("Review after expiry = %v, %v; expiry alone keeps a checked link", only, err)
	}

	wantErr(t, h.current(h712, v712()), ErrExpired)
	h.wantAdmit("w2", ErrNoLiveRead)
	if only, err := h.r.Review(a); err != nil || only {
		t.Fatalf("Review after a read of the expired head = %v, %v", only, err)
	}
}

func TestRefreshIsDueAtExpiryOfAShortLife(t *testing.T) {
	h := newHarness(t)
	short := v712()
	short.ExpiresAt = t0.Add(6 * time.Hour)
	h.install(short)
	a, err := h.admit("w1")
	if err != nil {
		t.Fatal(err)
	}

	h.now = t0.Add(6*time.Hour - time.Nanosecond)
	if h.r.RefreshDue() {
		t.Fatal("not due inside a life shorter than the renewal age")
	}
	h.wantAdmit("w1", nil)

	h.now = t0.Add(6 * time.Hour)
	if !h.r.RefreshDue() {
		t.Fatal("due at expiry")
	}
	h.wantAdmit("w1", ErrExpired)
	if only, err := h.r.Review(a); err != nil || only {
		t.Fatalf("Review at expiry = %v, %v; expiry alone keeps a checked link", only, err)
	}
}

func TestHeadWithoutBytesNeverReopens(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	if err := h.unconfirmed(); err != nil {
		t.Fatal(err)
	}

	wantErr(t, h.current(h712, nil), ErrNoPayload)
	h.wantAdmit("w1", ErrRecoveryUnconfirmed)
	h.restart()
	wantErr(t, h.current(h712, nil), ErrNoPayload)
	h.wantAdmit("w1", ErrRecoveryUnconfirmed)
	if got := h.store.st; !got.NeedLiveRead || got.Bound != h712 || got.MinRevision != 7 || !got.View.ExpiresAt.Equal(t0.Add(MaxLife)) {
		t.Fatalf("stored %+v, want the hold, the marks and the original life kept", got)
	}

	if err := h.current(h712, v712()); err != nil {
		t.Fatalf("the rechecked installed view: %v", err)
	}
	h.wantAdmit("w1", nil)

	t.Run("no hold", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		wantErr(t, h.current(h712, nil), ErrNoPayload)
		h.wantAdmit("w1", ErrNoLiveRead)
		h.restart()
		wantErr(t, h.current(h712, nil), ErrNoPayload)
		h.wantAdmit("w1", ErrNoLiveRead)
	})

	t.Run("a lost channel still leaves admission open", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		h.r.Abandon(h.begin().Channel)
		h.wantAdmit("w1", nil)
	})
}

func TestScopeChangeNeedsANewRevision(t *testing.T) {
	next := scope
	next.Epoch = 4
	reopen := func(t *testing.T, h *harness) {
		t.Helper()
		r, err := New(h.config(next))
		if err != nil {
			t.Fatalf("New at epoch 4: %v", err)
		}
		h.r = r
	}
	answer4 := func(h *harness, kind Kind) Response {
		resp := answer(h.begin(), kind)
		resp.Scope = next
		return resp
	}
	current4 := func(h *harness, hd Head) error {
		e := entry("w1", Assign, 6)
		e.OrderEpoch = 4
		v := view(hd, e)
		v.Scope = next
		resp := answer4(h, Current)
		resp.Head, resp.View = hd, v
		return h.r.Apply(resp)
	}
	admit4 := func(h *harness) error {
		c := candidate("w1", Assign, 6)
		c.Controller, c.OrderEpoch = next, 4
		_, err := h.r.Admit(c)
		return err
	}

	t.Run("across a recovery hold and restart", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		reopen(t, h)
		if err := h.r.Apply(answer4(h, RecoveryUnconfirmed)); err != nil {
			t.Fatal(err)
		}
		reopen(t, h)

		wantErr(t, current4(h, head(7, 13, 6)), ErrConflict)
		wantErr(t, admit4(h), ErrRecoveryUnconfirmed)
		if err := current4(h, head(8, 14, 7)); err != nil {
			t.Fatalf("8/14 at the new epoch: %v", err)
		}
		if err := admit4(h); err != nil {
			t.Fatalf("Admit at the new epoch: %v", err)
		}
		if err := current4(h, head(8, 15, 8)); err != nil {
			t.Fatalf("re-signing the same facts in the same scope: %v", err)
		}
	})

	t.Run("bound head whose bytes were missing", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		wantErr(t, h.current(h813, nil), ErrNoPayload)
		reopen(t, h)
		wantErr(t, current4(h, head(8, 14, 7)), ErrConflict)
		wantErr(t, current4(h, h813), ErrConflict)
		if err := current4(h, head(9, 15, 8)); err != nil {
			t.Fatalf("9/15 at the new epoch: %v", err)
		}
	})

	t.Run("a higher floor already covers the change", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		if err := h.superseded(9); err != nil {
			t.Fatal(err)
		}
		reopen(t, h)
		if err := current4(h, head(9, 13, 6)); err != nil {
			t.Fatalf("9/13 at the new epoch: %v", err)
		}
		if h.store.st.MinRevision != 9 {
			t.Fatalf("floor %d, want 9", h.store.st.MinRevision)
		}
	})

	t.Run("highest revision does not wrap", func(t *testing.T) {
		h := newHarness(t)
		top := head(^uint64(0), 12, 1)
		h.install(view(top, entry("w1", Assign, 5)))
		reopen(t, h)
		wantErr(t, current4(h, head(^uint64(0), 13, 6)), ErrConflict)
		wantErr(t, current4(h, head(0, 14, 7)), ErrStale)
	})
}

// An Apply is held inside its write with the lock taken while the clock moves
// to the view's expiry. Admit can only read the time once it has the lock, so
// it sees the expiry whether or not it was already waiting; the clock itself
// fails the test if it is ever read with the lock free.
func TestTimeIsReadUnderTheLockAfterAnyWait(t *testing.T) {
	h := newHarness(t)
	cfg := h.config(scope)
	readUnlocked := false
	cfg.Now = func() time.Time {
		if h.r.mu.TryLock() {
			readUnlocked = true
			h.r.mu.Unlock()
		}
		return h.now
	}
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h.r = r
	h.install(v712())
	h.wantAdmit("w1", nil)
	h.r.RefreshDue()

	resp := answer(h.begin(), Current)
	resp.Head, resp.View = h712, v712()
	entered, release := make(chan struct{}), make(chan struct{})
	h.store.onSave = func() {
		close(entered)
		<-release
	}
	applied, admitted := make(chan error, 1), make(chan error, 1)
	go func() { applied <- h.r.Apply(resp) }()
	select {
	case <-entered:
	case err := <-applied:
		t.Fatalf("Apply returned before its write: %v", err)
	}
	go func() {
		_, admitErr := h.r.Admit(candidate("w1", Assign, 5))
		admitted <- admitErr
	}()
	h.now = t0.Add(MaxLife)
	close(release)

	if err := <-applied; err != nil {
		t.Fatalf("Apply: %v", err)
	}
	wantErr(t, <-admitted, ErrExpired)
	if readUnlocked {
		t.Fatal("the clock was read without the admission lock")
	}
}

func TestHoldsKeepCheckedLinks(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	a, err := h.admit("w1")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.superseded(8); err != nil {
		t.Fatal(err)
	}
	if !h.r.RefreshDue() {
		t.Fatal("a superseded reader owes a read")
	}
	if err := h.unconfirmed(); err != nil {
		t.Fatal(err)
	}
	if only, err := h.r.Review(a); err != nil || only {
		t.Fatalf("Review under a hold = %v, %v", only, err)
	}
}

func TestWithdrawalIsResidentOnly(t *testing.T) {
	h := newHarness(t)
	h.install(v712())
	full, err := h.admit("w1")
	if err != nil {
		t.Fatal(err)
	}

	h.install(view(h813, resident("w1", 6), entry("w2", Withdraw, 6)))
	if only, reviewErr := h.r.Review(full); reviewErr != nil || !only {
		t.Fatalf("an established link after withdrawal = %v, %v; want kept for residents only", only, reviewErr)
	}
	h.wantAdmit("w1", ErrOrderMismatch)
	_, err = h.r.Admit(candidate("w2", Withdraw, 6))
	wantErr(t, err, ErrNotAssigned)

	res, err := h.r.Admit(candidate("w1", Withdraw, 6))
	if err != nil || !res.ResidentOnly {
		t.Fatalf("covered withdrawal = %+v, %v", res, err)
	}
	if only, err := h.r.Review(res); err != nil || !only {
		t.Fatalf("Review = %v, %v", only, err)
	}

	steps := map[string]*View{
		"coverage ended": view(head(9, 14, 7), entry("w1", Withdraw, 6)),
		"reassigned":     view(head(9, 14, 7), entry("w1", Assign, 7)),
		"new withdrawal": view(head(9, 14, 7), resident("w1", 7)),
		"removed":        view(head(9, 14, 7)),
	}
	for name, next := range steps {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.install(view(h813, resident("w1", 6)))
			h.install(next)
			if _, err := h.r.Review(res); err == nil {
				t.Fatal("a link opened under the withdrawal must close")
			}
		})
	}

	t.Run("order epoch change closes an ordinary link", func(t *testing.T) {
		h := newHarness(t)
		moved := entry("w1", Assign, 6)
		moved.OrderEpoch = 4
		h.install(view(h813, moved))
		if _, err := h.r.Review(full); !errors.Is(err, ErrOrderMismatch) {
			t.Fatalf("Review = %v", err)
		}
	})

	t.Run("reassignment at the same epoch keeps an ordinary link", func(t *testing.T) {
		h := newHarness(t)
		h.install(view(h813, entry("w1", Assign, 6)))
		if only, err := h.r.Review(full); err != nil || only {
			t.Fatalf("Review = %v, %v", only, err)
		}
	})
}

// A view keeps earlier orders as history. A reader at epoch 7 admits links,
// then a reader at epoch 8 installs a view that still lists epoch 7 rows for
// w1 and w2 beside current rows for w3 and w4.
func TestEarlierEpochRowsAreHistory(t *testing.T) {
	s7, s8 := scope, scope
	s7.Epoch, s8.Epoch = 7, 8
	at := func(epoch uint64, e Entry) Entry {
		e.OrderEpoch = epoch
		return e
	}
	open := func(t *testing.T, h *harness, s Scope) {
		t.Helper()
		r, err := New(h.config(s))
		if err != nil {
			t.Fatalf("New at epoch %d: %v", s.Epoch, err)
		}
		h.r = r
	}
	install := func(t *testing.T, h *harness, s Scope, hd Head, rows ...Entry) {
		t.Helper()
		v := view(hd, rows...)
		v.Scope = s
		resp := answer(h.begin(), Current)
		resp.Scope, resp.Head, resp.View = s, hd, v
		if err := h.r.Apply(resp); err != nil {
			t.Fatalf("install %d/%d at epoch %d: %v", hd.Revision, hd.Issuance, s.Epoch, err)
		}
	}
	claim := func(s Scope, e Entry) Candidate {
		c := candidate(e.Worker, e.Action, e.OrderSeq)
		c.Controller, c.OrderEpoch = s, e.OrderEpoch
		return c
	}
	admit := func(t *testing.T, h *harness, s Scope, e Entry) Admission {
		t.Helper()
		a, err := h.r.Admit(claim(s, e))
		if err != nil {
			t.Fatalf("Admit(%s) at epoch %d: %v", e.Worker, s.Epoch, err)
		}
		return a
	}

	oldAssign1 := at(7, entry("w1", Assign, 5))
	oldAssign2 := at(7, entry("w2", Assign, 5))
	oldAssign3 := at(7, entry("w3", Assign, 5))
	oldResident2 := at(7, resident("w2", 6))
	assign3 := at(8, entry("w3", Assign, 6))
	resident4 := at(8, resident("w4", 6))

	setup := func(t *testing.T) (*harness, map[string]Admission) {
		t.Helper()
		h := newHarness(t)
		open(t, h, s7)
		install(t, h, s7, head(6, 11, 9), oldAssign1, oldAssign2, oldAssign3)
		carried := map[string]Admission{
			"ordinary link on an earlier assignment":          admit(t, h, s7, oldAssign1),
			"ordinary link on an earlier resident withdrawal": admit(t, h, s7, oldAssign2),
			"ordinary link whose worker has a current order":  admit(t, h, s7, oldAssign3),
		}
		install(t, h, s7, h712, oldAssign1, oldResident2, oldAssign3)
		carried["resident link on an earlier resident withdrawal"] = admit(t, h, s7, oldResident2)

		open(t, h, s8)
		install(t, h, s8, h813, oldAssign1, oldResident2, assign3, resident4)
		return h, carried
	}

	t.Run("the view installs whole", func(t *testing.T) {
		h, _ := setup(t)
		if v := h.store.st.View; v == nil || v.Head != h813 || len(v.Workers) != 4 {
			t.Fatalf("stored view %+v, want 8/13 with its four rows", v)
		}
	})

	t.Run("current rows admit and stay", func(t *testing.T) {
		h, _ := setup(t)
		a := admit(t, h, s8, assign3)
		if a.ResidentOnly || a.OrderEpoch != 8 {
			t.Fatalf("Admit(w3) = %+v", a)
		}
		if only, err := h.r.Review(a); err != nil || only {
			t.Fatalf("Review(w3) = %v, %v", only, err)
		}
		res := admit(t, h, s8, resident4)
		if !res.ResidentOnly || res.OrderEpoch != 8 {
			t.Fatalf("Admit(w4) = %+v", res)
		}
		if only, err := h.r.Review(res); err != nil || !only {
			t.Fatalf("Review(w4) = %v, %v", only, err)
		}
	})

	for name, e := range map[string]Entry{
		"admit refuses an earlier assignment":          oldAssign1,
		"admit refuses an earlier resident withdrawal": oldResident2,
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := setup(t)
			c := claim(s8, e)
			_, err := h.r.Admit(c)
			wantErr(t, err, ErrOrderMismatch)
			c.OrderEpoch = 8
			_, err = h.r.Admit(c)
			wantErr(t, err, ErrOrderMismatch)
		})
	}

	t.Run("review refuses each carried link", func(t *testing.T) {
		h, carried := setup(t)
		for name, a := range carried {
			t.Run(name, func(t *testing.T) {
				_, err := h.r.Review(a)
				wantErr(t, err, ErrOrderMismatch)
			})
		}
	})

	t.Run("expiry keeps a current link and no earlier one", func(t *testing.T) {
		h, carried := setup(t)
		a := admit(t, h, s8, assign3)
		h.now = t0.Add(MaxLife)
		if only, err := h.r.Review(a); err != nil || only {
			t.Fatalf("Review(w3) after expiry = %v, %v; expiry alone keeps a checked link", only, err)
		}
		_, err := h.r.Review(carried["ordinary link on an earlier assignment"])
		wantErr(t, err, ErrOrderMismatch)
	})
}

// A controller that changes its key keeps its team and epoch, so the rows a
// link was admitted on can reappear unchanged in the view for the new scope.
func TestControllerKeyChangeEndsCarriedLinks(t *testing.T) {
	rekeyed := scope
	rekeyed.ControllerKey = "ctl-key-2"
	rows := []Entry{entry("w1", Assign, 5), resident("w2", 6)}
	claims := map[string]Candidate{
		"ordinary link": candidate("w1", Assign, 5),
		"resident link": candidate("w2", Withdraw, 6),
	}

	h := newHarness(t)
	h.install(view(h712, rows...))
	carried := map[string]Admission{}
	for name, c := range claims {
		a, err := h.r.Admit(c)
		if err != nil {
			t.Fatalf("Admit %s under the first key: %v", name, err)
		}
		carried[name] = a
	}

	r, err := New(h.config(rekeyed))
	if err != nil {
		t.Fatalf("New under the second key: %v", err)
	}
	h.r = r
	install := func(hd Head, entries ...Entry) {
		t.Helper()
		v := view(hd, entries...)
		v.Scope = rekeyed
		resp := answer(h.begin(), Current)
		resp.Scope, resp.Head, resp.View = rekeyed, hd, v
		if applyErr := h.r.Apply(resp); applyErr != nil {
			t.Fatalf("install %d/%d under the second key: %v", hd.Revision, hd.Issuance, applyErr)
		}
	}
	install(h813, rows...)
	fresh := map[string]Admission{}
	for name, c := range claims {
		c.Controller = rekeyed
		a, admitErr := h.r.Admit(c)
		if admitErr != nil {
			t.Fatalf("Admit %s under the second key: %v", name, admitErr)
		}
		fresh[name] = a
	}

	check := func(when string) {
		t.Helper()
		for name, a := range fresh {
			only, reviewErr := h.r.Review(a)
			if reviewErr != nil || only != a.ResidentOnly {
				t.Fatalf("Review of the new %s %s = %v, %v", name, when, only, reviewErr)
			}
		}
		for name, a := range carried {
			if _, reviewErr := h.r.Review(a); !errors.Is(reviewErr, ErrScope) {
				t.Fatalf("Review of the carried %s %s = %v, want %v", name, when, reviewErr, ErrScope)
			}
		}
	}
	check("on unchanged rows")
	install(head(9, 14, 7), entry("w1", Assign, 6), resident("w2", 6))
	check("after a reassignment in the same scope")
	h.now = t0.Add(MaxLife)
	check("after expiry")
}

// A view whose write failed cannot return a link to ordinary service, also
// not across a recovery hold, until a retry saves it.
func TestFailedSaveLiftsNoRestriction(t *testing.T) {
	h9 := head(9, 14, 7)
	withdrawn := func() *View { return view(h813, resident("w1", 6), entry("w2", Assign, 5)) }
	reassigned := func() *View { return view(h9, entry("w1", Assign, 7), entry("w2", Assign, 5)) }

	h := newHarness(t)
	h.install(v712())
	full, err := h.admit("w1")
	if err != nil {
		t.Fatal(err)
	}
	h.install(withdrawn())
	residentOnly := func(when string) {
		t.Helper()
		if only, reviewErr := h.r.Review(full); reviewErr != nil || !only {
			t.Fatalf("Review %s = %v, %v; want kept for residents only", when, only, reviewErr)
		}
	}
	residentOnly("after the saved withdrawal")

	h.store.failSave = true
	if h.current(h9, reassigned()) == nil {
		t.Fatal("a failed write must be reported")
	}
	residentOnly("after the reassignment's failed write")
	h.wantAdmit("w1", ErrNoLiveRead)
	wantErr(t, h.current(h813, withdrawn()), ErrStale)

	if h.unconfirmed() == nil {
		t.Fatal("a failed write must be reported")
	}
	residentOnly("under a recovery hold whose write failed")
	h.wantAdmit("w1", ErrRecoveryUnconfirmed)
	h.store.failSave = false
	if err = h.unconfirmed(); err != nil {
		t.Fatalf("unconfirmed: %v", err)
	}
	residentOnly("under a saved recovery hold")
	h.wantAdmit("w1", ErrRecoveryUnconfirmed)

	h.install(reassigned())
	if only, reviewErr := h.r.Review(full); reviewErr != nil || only {
		t.Fatalf("Review after the saved retry = %v, %v; want ordinary service", only, reviewErr)
	}
	if _, err = h.r.Admit(candidate("w1", Assign, 7)); err != nil {
		t.Fatalf("Admit after the saved retry: %v", err)
	}
}

// A withdrawal and a removal learned on a failed write apply at once, and a
// later view that also fails to save undoes neither.
func TestFailedSaveStillRestrictsAndRemoves(t *testing.T) {
	h9 := head(9, 14, 7)
	restored := func() *View { return view(h9, entry("w1", Assign, 7), entry("w2", Assign, 7)) }

	h := newHarness(t)
	h.install(v712())
	w1, err := h.admit("w1")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := h.admit("w2")
	if err != nil {
		t.Fatal(err)
	}
	stricter := func(when string) {
		t.Helper()
		if only, reviewErr := h.r.Review(w1); reviewErr != nil || !only {
			t.Fatalf("Review(w1) %s = %v, %v; want kept for residents only", when, only, reviewErr)
		}
		if _, reviewErr := h.r.Review(w2); !errors.Is(reviewErr, ErrNotAssigned) {
			t.Fatalf("Review(w2) %s = %v, want %v", when, reviewErr, ErrNotAssigned)
		}
		h.wantAdmit("w2", ErrNoLiveRead)
	}

	h.store.failSave = true
	if h.current(h813, view(h813, resident("w1", 6))) == nil {
		t.Fatal("a failed write must be reported")
	}
	stricter("after the withdrawal's failed write")
	if h.current(h9, restored()) == nil {
		t.Fatal("a failed write must be reported")
	}
	stricter("after a later view's failed write")

	h.store.failSave = false
	h.install(restored())
	if only, reviewErr := h.r.Review(w1); reviewErr != nil || only {
		t.Fatalf("Review(w1) after the saved retry = %v, %v; want ordinary service", only, reviewErr)
	}
}

func TestStoredScope(t *testing.T) {
	h := newHarness(t)
	h.install(v712())

	next := scope
	next.Epoch = 4
	r, err := New(h.config(next))
	if err != nil {
		t.Fatalf("New at a higher epoch: %v", err)
	}
	req, err := r.Begin("chan-epoch")
	if err != nil {
		t.Fatal(err)
	}
	resp := Response{Channel: req.Channel, Peer: pinned, Nonce: req.Nonce, Scope: next, Kind: Current, Head: h712}
	wantErr(t, r.Apply(resp), ErrConflict)
	c := candidate("w1", Assign, 5)
	c.Controller = next
	_, err = r.Admit(c)
	wantErr(t, err, ErrSuperseded)

	req, err = r.Begin("chan-epoch-2")
	if err != nil {
		t.Fatal(err)
	}
	resp = Response{Channel: req.Channel, Peer: pinned, Nonce: req.Nonce, Scope: next, Kind: Current, Head: head(6, 13, 8)}
	wantErr(t, r.Apply(resp), ErrStale)

	for name, s := range map[string]Scope{
		"lower epoch": {Operator: "op", Cell: "cell-1", Team: "team-a", ControllerKey: "ctl-key-1", Epoch: 2},
		"other team":  {Operator: "op", Cell: "cell-1", Team: "team-b", ControllerKey: "ctl-key-1", Epoch: 3},
		"other cell":  {Operator: "op", Cell: "cell-2", Team: "team-a", ControllerKey: "ctl-key-1", Epoch: 3},
	} {
		if _, err := New(h.config(s)); !errors.Is(err, ErrScope) {
			t.Fatalf("%s: New = %v, want a scope refusal", name, err)
		}
	}

	t.Run("new controller key drops the view and keeps the marks", func(t *testing.T) {
		h := newHarness(t)
		h.install(v712())
		rekeyed := scope
		rekeyed.ControllerKey = "ctl-key-2"
		r, err := New(h.config(rekeyed))
		if err != nil {
			t.Fatal(err)
		}
		if r.st.View != nil || r.st.Bound != h712 || r.st.MinRevision != 7 {
			t.Fatalf("state after a key change: %+v", r.st)
		}
	})
}

func TestIncompleteConfig(t *testing.T) {
	h := newHarness(t)
	cfg := h.config(scope)
	cfg.Reader = ""
	if _, err := New(cfg); err == nil {
		t.Fatal("New must refuse a config with no pinned reader")
	}
}
