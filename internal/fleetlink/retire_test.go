package fleetlink

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func (f *fakeFleet) retireOrder(edit func(*RetireHeldVMOrder)) string {
	now := time.Now()
	o := RetireHeldVMOrder{
		Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, OrderID: "retire-1", Action: ActionRetireHeldVM,
		TeamID: "tabcdefghijkl", Epoch: 3, WithdrawalSeq: 17, Session: "run-held", Generation: 2, CreateID: "create0000000001",
		AdmissionEpoch: 2, CurrentController: "controller-now", Actor: "operator-1",
		IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(10 * time.Minute)),
	}
	if edit != nil {
		edit(&o)
	}
	return mustSign(f.t, f.placement, signed.MachineOrder, o)
}

// auditLog is what the machine wrote to its log of each order to retire
// a held VM while a test ran.
type auditLog struct {
	mu  sync.Mutex
	raw bytes.Buffer
}

func (l *auditLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.raw.Write(p)
}

// audited keeps the machine's log from here to the test's end.
func audited(t *testing.T) *auditLog {
	t.Helper()
	l := &auditLog{}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(l, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return l
}

// uses is the outcome of each use the log holds, in order. Every use
// says when it was, and names the order's actor, worker, team, session,
// generation, create and id where named is true, and none of them where
// it is false. No line of the log holds any of secrets.
func (l *auditLog) uses(t *testing.T, named bool, secrets ...string) []string {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var outcomes []string
	for _, line := range strings.Split(l.raw.String(), "\n") {
		for _, secret := range secrets {
			if strings.Contains(line, secret) {
				t.Errorf("the log holds a signed order or a key: %s", line)
			}
		}
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil || record["msg"] != retireAudit {
			continue
		}
		outcome, _ := record["outcome"].(string)
		outcomes = append(outcomes, outcome)
		for _, key := range []string{"actor", "worker", "team", "session", "generation", "create", "order"} {
			if _, has := record[key]; has != named {
				t.Errorf("a use was written down with %q %v, want %v: %s", key, has, named, line)
			}
		}
		if record["time"] == nil {
			t.Errorf("a use was written down with no time: %s", line)
		}
	}
	return outcomes
}

// holds reports whether the log holds text.
func (l *auditLog) holds(text string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Contains(l.raw.String(), text)
}

// handed is a Check that keeps each call it was given.
type handed struct {
	calls []string
	keys  [][]ed25519.PublicKey
	fail  error
}

func (h *handed) check(_ context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, _ time.Time) error {
	h.calls = append(h.calls, operator+" "+cellID+" "+kind+" "+envelope)
	h.keys = append(h.keys, keys)
	return h.fail
}

// orderWorker is the worker joined in dir as a start reads it, with opts.
func orderWorker(t *testing.T, dir string, opts Options) *worker {
	t.Helper()
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	key, err := loadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	return &worker{dataDir: dir, joined: joined, key: key, opts: opts}
}

func takeOrder(w *worker, order string) error {
	_, err := w.apply(context.Background(), fleet.ReportReply{Orders: []string{order}}, time.Now())
	return err
}

func retirementBound(t *testing.T, dir string) bool {
	t.Helper()
	joined, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, ok := joined.Orders["retire-1"]
	return ok
}

// An order to retire a held VM goes to its own check and to no other,
// whole, with the placement keys, once its id is bound to it. The same
// order again is handed on again, also after a restart, and what the
// check answers is the order's answer. Another signed order under its id
// is refused before the check, whatever it asks for.
func TestARetirementOrderGoesToItsOwnCheck(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var retire, remove handed
	opts := Options{RetireHeldVM: retire.check, RemoveTeam: remove.check}
	order := f.retireOrder(nil)
	want := testOperator + " " + testCell + " " + string(signed.MachineOrder) + " " + order

	log := audited(t)
	w := orderWorker(t, dir, opts)
	if err := takeOrder(w, order); err != nil {
		t.Fatal(err)
	}
	if len(retire.calls) != 1 || retire.calls[0] != want || len(retire.keys[0]) != 1 || encodeKey(retire.keys[0][0]) != pub(f.placement) {
		t.Fatalf("the retirement's check was called with %q and %d keys, want %q and the placement key", retire.calls, len(retire.keys), want)
	}
	if !retirementBound(t, dir) {
		t.Fatal("the order's id is not bound to it")
	}
	if err := takeOrder(orderWorker(t, dir, opts), order); err != nil || len(retire.calls) != 2 || retire.calls[1] != want {
		t.Fatalf("the same order after a restart = %v, handed on as %q", err, retire.calls)
	}
	retire.fail = errors.New("the team is not withdrawn here")
	if err := takeOrder(w, order); !errors.Is(err, retire.fail) {
		t.Fatalf("an order its check refused = %v, want the check's answer", err)
	}
	retire.fail = nil
	if got, want := log.uses(t, true, order, pub(f.placement)), []string{retireHanded, retireHanded, retireUntaken}; !slices.Equal(got, want) {
		t.Errorf("the uses written down = %q, want %q", got, want)
	}
	for _, field := range []string{
		`"actor":"operator-1"`, `"worker":"` + testWorker + `"`, `"team":"tabcdefghijkl"`, `"session":"run-held"`,
		`"generation":2`, `"create":"create0000000001"`, `"order":"retire-1"`, "the team is not withdrawn here",
	} {
		if !log.holds(field) {
			t.Errorf("the uses written down do not hold %s", field)
		}
	}

	for what, other := range map[string]string{
		"another retirement":     f.retireOrder(func(o *RetireHeldVMOrder) { o.Session = "run-other" }),
		"a removal of the team":  f.removeTeamOrder(func(o *fleet.RemoveTeamOrder) { o.OrderID = "retire-1" }),
		"a drain of the machine": f.drainOrder(f.placement, "retire-1", nil),
	} {
		if err := takeOrder(w, other); err == nil || !strings.Contains(err.Error(), "came before as another signed order") {
			t.Errorf("%s under the retirement's id = %v, want it refused as another order under a known id", what, err)
		}
	}
	if got := log.uses(t, true); len(got) != 4 || got[3] != retireRebound {
		t.Errorf("another retirement under the id was written down as %q", got)
	}
	if err := takeOrder(w, f.removeTeamOrder(nil)); err != nil {
		t.Fatal(err)
	}
	if err := takeOrder(w, f.retireOrder(func(o *RetireHeldVMOrder) { o.OrderID = "remove-1" })); err == nil || !strings.Contains(err.Error(), "came before as another signed order") {
		t.Errorf("a retirement under a removal's id = %v", err)
	}
	if len(retire.calls) != 3 || len(remove.calls) != 1 {
		t.Errorf("the retirement's check was called %d times and the removal's %d, want 3 and 1", len(retire.calls), len(remove.calls))
	}
	if mark, err := ReadDrain(dir); err != nil || mark != nil {
		t.Errorf("a refused drain left the mark %+v, %v", mark, err)
	}
}

// A machine with nothing to carry a retirement out refuses the order and
// keeps nothing of it: its id is not bound, and no other check sees it.
func TestARetirementOrderIsRefusedWithNothingToCarryItOut(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var remove handed
	log := audited(t)
	err := takeOrder(orderWorker(t, dir, Options{RemoveTeam: remove.check}), f.retireOrder(nil))
	if err == nil || !strings.Contains(err.Error(), `asks for "retire-held-vm", which this machine does not do`) {
		t.Fatalf("a retirement on a machine that does none = %v", err)
	}
	if retirementBound(t, dir) || len(remove.calls) != 0 {
		t.Errorf("the refused order was bound, or handed to the removal's check %d times", len(remove.calls))
	}
	if got := log.uses(t, true); !slices.Equal(got, []string{retireOff}) {
		t.Errorf("the refusal was written down as %q", got)
	}
}

// A retirement waits, as a removal does, for a reply whose assignments
// were all applied: the withdrawal it rests on may be in the same reply.
func TestARetirementOrderWaitsForItsRepliesDocuments(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var retire handed
	log := audited(t)
	w := orderWorker(t, dir, Options{RetireHeldVM: retire.check})
	_, err := w.apply(context.Background(), fleet.ReportReply{
		Orders:    []string{f.retireOrder(nil)},
		Documents: []fleet.Document{{Kind: signed.ServeOrder, Envelope: "serve-order-envelope"}},
	}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "does not read") {
		t.Fatalf("a reply with a serve order nothing took = %v", err)
	}
	if len(retire.calls) != 0 || retirementBound(t, dir) {
		t.Errorf("the retirement was handed on %d times in a reply whose serve order was not applied", len(retire.calls))
	}
	if got := log.uses(t, true); !slices.Equal(got, []string{retireWaiting}) {
		t.Errorf("the wait was written down as %q", got)
	}
}

// Each order to retire a VM that is not whole, not in its signer's
// encoding or not for this machine is refused before its id is bound and
// before any check sees it.
func TestRetirementOrdersThisWorkerRefuses(t *testing.T) {
	edited := func(edit func(*RetireHeldVMOrder)) func(*fakeFleet) string {
		return func(f *fakeFleet) string { return f.retireOrder(edit) }
	}
	for _, tc := range []struct {
		name  string
		order func(f *fakeFleet) string
		want  string
	}{
		{"another version", edited(func(o *RetireHeldVMOrder) { o.Version = 2 }), "version 2"},
		{"another operator", edited(func(o *RetireHeldVMOrder) { o.Operator = "operator-other" }), "not this machine"},
		{"another cell", edited(func(o *RetireHeldVMOrder) { o.CellID = "cell-other" }), "not this machine"},
		{"another worker", edited(func(o *RetireHeldVMOrder) { o.WorkerID = "worker-other" }), "not this machine"},
		{"no id", edited(func(o *RetireHeldVMOrder) { o.OrderID = "" }), "names no"},
		{"no team", edited(func(o *RetireHeldVMOrder) { o.TeamID = "" }), "names no"},
		{"no session", edited(func(o *RetireHeldVMOrder) { o.Session = "" }), "names no"},
		{"no create", edited(func(o *RetireHeldVMOrder) { o.CreateID = "" }), "names no"},
		{"no controller", edited(func(o *RetireHeldVMOrder) { o.CurrentController = "" }), "names no"},
		{"no actor", edited(func(o *RetireHeldVMOrder) { o.Actor = "" }), "names no"},
		{"no epoch", edited(func(o *RetireHeldVMOrder) { o.Epoch = 0 }), "names no"},
		{"no withdrawal", edited(func(o *RetireHeldVMOrder) { o.WithdrawalSeq = 0 }), "names no"},
		{"no generation", edited(func(o *RetireHeldVMOrder) { o.Generation = 0 }), "names no"},
		{"a negative epoch", edited(func(o *RetireHeldVMOrder) { o.Epoch, o.AdmissionEpoch = -1, -2 }), "names no"},
		{"no admission epoch", edited(func(o *RetireHeldVMOrder) { o.AdmissionEpoch = 0 }), "admission epoch"},
		{"an admission at the epoch", edited(func(o *RetireHeldVMOrder) { o.AdmissionEpoch = o.Epoch }), "admission epoch"},
		{"an admission after the epoch", edited(func(o *RetireHeldVMOrder) { o.AdmissionEpoch = o.Epoch + 1 }), "admission epoch"},
		{"dates that end as they start", edited(func(o *RetireHeldVMOrder) { o.NotAfter = o.IssuedAt }), "does not end after"},
		{"the fields of a removal", func(f *fakeFleet) string {
			return f.removeTeamOrder(func(o *fleet.RemoveTeamOrder) { o.OrderID, o.Action = "retire-1", ActionRetireHeldVM })
		}, "signed:"},
		{"a field this machine does not know", func(f *fakeFleet) string {
			now := time.Now()
			return mustSign(f.t, f.placement, signed.MachineOrder, struct {
				RetireHeldVMOrder
				Force bool `json:"force"`
			}{RetireHeldVMOrder{
				Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, OrderID: "retire-1", Action: ActionRetireHeldVM,
				TeamID: "tabcdefghijkl", Epoch: 3, WithdrawalSeq: 17, Session: "run-held", Generation: 2, CreateID: "create0000000001",
				AdmissionEpoch: 2, CurrentController: "controller-now", Actor: "operator-1",
				IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(10 * time.Minute)),
			}, true})
		}, "signed:"},
		{"a field left out", func(f *fakeFleet) string {
			now := time.Now()
			return mustSign(f.t, f.placement, signed.MachineOrder, struct {
				Version  int         `json:"version"`
				Operator string      `json:"operator"`
				CellID   string      `json:"cell_id"`
				WorkerID string      `json:"worker_id"`
				OrderID  string      `json:"order_id"`
				Action   string      `json:"action"`
				IssuedAt signed.Time `json:"issued_at"`
				NotAfter signed.Time `json:"not_after"`
			}{1, testOperator, testCell, testWorker, "retire-1", ActionRetireHeldVM, signed.At(now), signed.At(now.Add(time.Minute))})
		}, "signed:"},
		{"signed by an identity key", func(f *fakeFleet) string {
			now := time.Now()
			return mustSign(f.t, f.identity, signed.MachineOrder, RetireHeldVMOrder{
				Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, OrderID: "retire-1", Action: ActionRetireHeldVM,
				TeamID: "tabcdefghijkl", Epoch: 3, WithdrawalSeq: 17, Session: "run-held", Generation: 2, CreateID: "create0000000001",
				AdmissionEpoch: 2, CurrentController: "controller-now", Actor: "operator-1",
				IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(10 * time.Minute)),
			})
		}, "signature"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeFleet(t)
			dir := joinTest(t, f)
			var retire, remove handed
			log := audited(t)
			err := takeOrder(orderWorker(t, dir, Options{RetireHeldVM: retire.check, RemoveTeam: remove.check}), tc.order(f))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("the order = %v, want it refused with %q", err, tc.want)
			}
			// Only an order a placement key signed is a use, and only one
			// that is whole names what it is of.
			want, named := []string{retireRefused}, true
			switch tc.want {
			case "signature":
				want = nil
			case "signed:":
				want, named = []string{retireMalformed}, false
			}
			if got := log.uses(t, named); !slices.Equal(got, want) {
				t.Errorf("the refusal was written down as %q, want %q", got, want)
			}
			if len(retire.calls) != 0 || len(remove.calls) != 0 || retirementBound(t, dir) {
				t.Errorf("the refused order was bound, or handed on %d and %d times", len(retire.calls), len(remove.calls))
			}
		})
	}
}

// A retirement's fields under the action of a removal are no removal:
// the action alone never carries one order's payload to the other's
// check.
func TestARetirementUnderARemovalsActionIsRefused(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var retire, remove handed
	w := orderWorker(t, dir, Options{RetireHeldVM: retire.check, RemoveTeam: remove.check})
	err := takeOrder(w, f.retireOrder(func(o *RetireHeldVMOrder) { o.Action = fleet.ActionRemoveTeam }))
	if err == nil || !strings.Contains(err.Error(), "signed:") {
		t.Fatalf("a retirement's fields as a removal = %v", err)
	}
	if err = takeOrder(w, f.retireOrder(func(o *RetireHeldVMOrder) { o.Action = "retire-held-vms" })); err == nil || !strings.Contains(err.Error(), `asks for "retire-held-vms"`) {
		t.Fatalf("an action this machine does not know = %v", err)
	}
	if len(retire.calls) != 0 || len(remove.calls) != 0 || retirementBound(t, dir) {
		t.Errorf("the refused orders were bound, or handed on %d and %d times", len(retire.calls), len(remove.calls))
	}
}

// The order's payload is these fields in this order and nothing else:
// what its issuer signs and every other reader of it decodes.
func TestARetirementOrdersEncodingIsFixed(t *testing.T) {
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	const want = `{"version":1,"operator":"example-operator","cell_id":"cell-test-1","worker_id":"worker-test-1",` +
		`"order_id":"retire-1","action":"retire-held-vm","team_id":"tabcdefghijkl","epoch":3,"withdrawal_seq":17,` +
		`"session":"run-held","generation":2,"create_id":"create0000000001","admission_epoch":2,` +
		`"current_controller":"controller-now","actor":"operator-1","issued_at":"2026-12-22T12:00:00Z","not_after":"2026-12-22T12:10:00Z"}`
	got, err := json.Marshal(RetireHeldVMOrder{
		Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, OrderID: "retire-1", Action: ActionRetireHeldVM,
		TeamID: "tabcdefghijkl", Epoch: 3, WithdrawalSeq: 17, Session: "run-held", Generation: 2, CreateID: "create0000000001",
		AdmissionEpoch: 2, CurrentController: "controller-now", Actor: "operator-1",
		IssuedAt: signed.At(at), NotAfter: signed.At(at.Add(10 * time.Minute)),
	})
	if err != nil || string(got) != want {
		t.Fatalf("the order's payload = %s, %v\nwant %s", got, err, want)
	}
	var back RetireHeldVMOrder
	if err = signed.Decode([]byte(want), &back); err != nil {
		t.Fatalf("the fixed payload is not read: %v", err)
	}
}

func TestTeamOrderSequence(t *testing.T) {
	f := newFakeFleet(t)
	const other = "tzyxwvutsrqpo"
	a := f.retireOrder(nil)
	next := f.retireOrder(func(o *RetireHeldVMOrder) { o.OrderID = "next" })
	b := f.retireOrder(func(o *RetireHeldVMOrder) { o.OrderID, o.TeamID = "other", other })
	removeA := f.removeTeamOrder(nil)
	removeB := f.removeTeamOrder(func(o *fleet.RemoveTeamOrder) { o.OrderID, o.TeamID = "remove-other", other })
	removeFirst := f.removeTeamOrder(func(o *fleet.RemoveTeamOrder) { o.OrderID = "remove-first" })
	refusal := errors.New("first result")
	for _, tc := range []struct {
		first string
		stop  bool
	}{{a, false}, {a, true}, {removeFirst, false}, {removeFirst, true}} {
		reply := fleet.ReportReply{Orders: []string{tc.first, next, b, removeA, removeB}}
		ctx, cancel := context.WithCancel(t.Context())
		var calls []string
		check := func(_ context.Context, _, _, _, token string, _ []ed25519.PublicKey, _ time.Time) error {
			calls = append(calls, token)
			if token == tc.first {
				if tc.stop {
					cancel()
				}
				return refusal
			}
			return nil
		}
		dir := joinTest(t, f)
		w := orderWorker(t, dir, Options{RetireHeldVM: check, RemoveTeam: check})
		_, err := w.apply(ctx, reply, time.Now())
		cancel()
		want := []string{tc.first, b, removeB}
		if tc.stop {
			want = want[:1]
		}
		if err != refusal || !slices.Equal(calls, want) {
			t.Fatalf("removal first %v, cancel %v: got %d calls in unexpected sequence or wrong result: %v", tc.first == removeFirst, tc.stop, len(calls), err)
		}
		stored, err := ReadJoined(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(stored.Orders) != len(want) || stored.Orders["next"] != "" || stored.Orders["remove-1"] != "" {
			t.Fatalf("removal first %v, cancel %v: got %d bindings", tc.first == removeFirst, tc.stop, len(stored.Orders))
		}
	}
}

func TestTeamOrderBatchValidation(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var retire handed
	w := orderWorker(t, dir, Options{RetireHeldVM: retire.check})
	first := f.retireOrder(nil)
	for _, last := range []string{
		"unreadable",
		f.retireOrder(func(o *RetireHeldVMOrder) { o.Version++ }),
		f.retireOrder(func(o *RetireHeldVMOrder) { o.TeamID = "tzyxwvutsrqpo" }),
	} {
		_, err := w.apply(t.Context(), fleet.ReportReply{Orders: []string{first, last}}, time.Now())
		if err == nil || len(retire.calls) != 0 || retirementBound(t, dir) {
			t.Fatalf("batch: %d calls, result %v", len(retire.calls), err)
		}
	}
}

func TestTeamOrderBatchAudit(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	var retire handed
	w := orderWorker(t, dir, Options{RetireHeldVM: retire.check})
	log := audited(t)
	reply := fleet.ReportReply{Orders: []string{
		f.retireOrder(nil),
		f.retireOrder(func(o *RetireHeldVMOrder) { o.TeamID = "tzyxwvutsrqpo" }),
	}}
	if _, err := w.apply(t.Context(), reply, time.Now()); err == nil || len(retire.calls) != 0 || retirementBound(t, dir) {
		t.Fatalf("batch: %d calls, result %v", len(retire.calls), err)
	}
	if got := log.uses(t, true); !slices.Equal(got, []string{retireWaiting, retireRebound}) {
		t.Fatalf("outcomes: %q", got)
	}
	if err := takeOrder(w, reply.Orders[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := w.apply(t.Context(), reply, time.Now()); err == nil || len(retire.calls) != 1 {
		t.Fatalf("repeated batch: %d calls, result %v", len(retire.calls), err)
	}
	if got := log.uses(t, true); len(got) != 5 || !slices.Equal(got[3:], []string{retireRebound, retireWaiting}) {
		t.Fatalf("outcomes after binding: %q", got)
	}
}
