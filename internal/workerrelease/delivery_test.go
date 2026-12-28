package workerrelease

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// link stands for the caller's authenticated link to one worker. It
// keeps every operation it was given and answers each with answer.
type link struct {
	mu     sync.Mutex
	got    []Operation
	answer func(Operation) (Confirmation, error)
}

func (l *link) send(_ context.Context, op Operation) (Confirmation, error) {
	l.mu.Lock()
	l.got = append(l.got, op)
	answer := l.answer
	l.mu.Unlock()
	if answer == nil {
		return confirm(op)
	}
	return answer(op)
}

func (l *link) sends() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.got)
}

// confirm is the answer of a worker that carried op out.
func confirm(op Operation) (Confirmation, error) {
	d, err := OperationDigest(op)
	return Confirmation{ID: op.ID, OperationDigest: d}, err
}

func lost(Operation) (Confirmation, error) {
	return Confirmation{}, errors.New("the link closed")
}

func open(t *testing.T, dir string) *Deliveries {
	t.Helper()
	d, err := OpenDeliveries(dir, LocalDisk)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func wantUnconfirmed(t *testing.T, what string, c Confirmation, err error) {
	t.Helper()
	if !errors.Is(err, ErrUnconfirmed) || c != (Confirmation{}) {
		t.Fatalf("%s: confirmation %+v, error %v", what, c, err)
	}
}

func wantConfirmed(t *testing.T, what string, op Operation, c Confirmation, err error) {
	t.Helper()
	want, _ := confirm(op)
	if err != nil || c != want || c == (Confirmation{}) {
		t.Fatalf("%s: confirmation %+v, error %v", what, c, err)
	}
}

func TestDeliverKeepsTheOperationThenMarksThenSends(t *testing.T) {
	dir := t.TempDir()
	op, inv := captured()
	intent, err := operationBytes(op)
	if err != nil {
		t.Fatal(err)
	}
	var steps []string
	d, err := OpenDeliveries(dir, func(context.Context) error {
		stored, readErr := os.ReadFile(filepath.Join(dir, files(t, dir)[0]))
		if readErr != nil || !bytes.Equal(stored, intent) {
			t.Errorf("at the mark the directory does not hold the exact operation: %v", readErr)
		}
		steps = append(steps, "mark")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	l := &link{answer: func(sent Operation) (Confirmation, error) {
		steps = append(steps, "send")
		if got := files(t, dir); len(got) != 1 {
			t.Errorf("during the send the directory holds %v", got)
		}
		if _, confirmedErr := d.Confirmed(op); !errors.Is(confirmedErr, ErrUnconfirmed) {
			t.Errorf("confirmed during the send: %v", confirmedErr)
		}
		return confirm(sent)
	}}

	c, err := d.Deliver(context.Background(), op, inv, l.send)
	wantConfirmed(t, "deliver", op, c, err)
	if !reflect.DeepEqual(steps, []string{"mark", "send"}) {
		t.Fatalf("steps %v", steps)
	}
	if !reflect.DeepEqual(l.got, []Operation{op}) {
		t.Fatalf("the worker was sent %+v", l.got)
	}

	c, err = d.Confirmed(op)
	wantConfirmed(t, "confirmed", op, c, err)
	c, err = d.Deliver(context.Background(), op, inv, l.send)
	wantConfirmed(t, "deliver again", op, c, err)
	if !reflect.DeepEqual(steps, []string{"mark", "send"}) {
		t.Fatalf("a confirmed operation was marked or sent again: %v", steps)
	}
}

func TestDeliverRefusesWhatCaptureDoesNotStore(t *testing.T) {
	tree := func(op *Operation, _ *Inventory) {
		park := op.Request.Receipts[1]
		carry := park
		park.Kind, carry.Kind, carry.Manifest = "tree", "carry", artifact.Digest{3}
		op.Request.Receipts = []artifact.Receipt{op.Request.Receipts[0], park, carry}
	}
	for name, change := range map[string]func(*Operation, *Inventory){
		"never booted":   func(op *Operation, inv *Inventory) { inv.Booted = false; bind(op, *inv) },
		"still running":  func(op *Operation, inv *Inventory) { inv.Stopped = false; bind(op, *inv) },
		"woken since":    func(op *Operation, inv *Inventory) { inv.Wake++; bind(op, *inv) },
		"another wake":   func(op *Operation, _ *Inventory) { op.Wake++ },
		"no state disk":  func(op *Operation, inv *Inventory) { inv.Disk = artifact.Digest{}; bind(op, *inv) },
		"another disk":   func(op *Operation, inv *Inventory) { inv.Disk[0]++; bind(op, *inv) },
		"no checkout":    func(op *Operation, inv *Inventory) { inv.Checkouts = nil; bind(op, *inv) },
		"other checkout": func(op *Operation, inv *Inventory) { inv.Checkouts[0] = "extra"; bind(op, *inv) },
		"a second checkout": func(op *Operation, inv *Inventory) {
			inv.Checkouts = append(inv.Checkouts, "extra")
			bind(op, *inv)
		},
		"another worker's inventory": func(op *Operation, inv *Inventory) { inv.Worker = "worker-2"; bind(op, *inv) },
		"inventory changed since the operation was made": func(_ *Operation, inv *Inventory) {
			inv.Booted = false
		},
		"an inventory the operation does not name": func(op *Operation, _ *Inventory) { op.InventoryDigest[0]++ },
		"under a lease": func(op *Operation, _ *Inventory) {
			a := &op.Request.Admission
			a.Under, a.GrantID, a.LeaseID = workercheck.UnderLease, "", "lease-ref"
		},
		"under a grant": func(op *Operation, _ *Inventory) {
			op.Request.Admission = workercheck.Admission{
				Under: string(signed.PlacementGrant), GrantID: "grant-1", Epoch: 2,
				CreatedAt: op.Request.Admission.CreatedAt,
			}
			op.Request.CreateID = ""
		},
		"admission with no time": func(op *Operation, _ *Inventory) { op.Request.Admission.CreatedAt = signed.Time{} },
		"admission with no seq":  func(op *Operation, _ *Inventory) { op.Request.Admission.Seq = 0 },
		"another create id":      func(op *Operation, _ *Inventory) { op.Request.CreateID = "create-2" },
		"link before the admission": func(op *Operation, _ *Inventory) {
			op.Epoch = op.Request.Admission.Epoch - 1
		},
		"no link epoch":            func(op *Operation, _ *Inventory) { op.Epoch = 0 },
		"no id":                    func(op *Operation, _ *Inventory) { op.ID = "" },
		"no team":                  func(op *Operation, _ *Inventory) { op.Request.Team = "" },
		"no controller":            func(op *Operation, _ *Inventory) { op.Request.Controller = "" },
		"generation zero":          func(op *Operation, _ *Inventory) { op.Request.Generation = 0 },
		"no receipts":              func(op *Operation, _ *Inventory) { op.Request.Receipts = nil },
		"no checkout receipt":      func(op *Operation, _ *Inventory) { op.Request.Receipts = op.Request.Receipts[:1] },
		"no state receipt":         func(op *Operation, _ *Inventory) { op.Request.Receipts = op.Request.Receipts[1:] },
		"a tree and a carry":       tree,
		"receipt of an older wake": func(op *Operation, _ *Inventory) { op.Request.Receipts[1].Wake-- },
		"receipt of another session": func(op *Operation, _ *Inventory) {
			op.Request.Receipts[0].Run = "session-2"
		},
		"empty operation": func(op *Operation, _ *Inventory) { *op = Operation{} },
	} {
		dir := t.TempDir()
		op, inv := captured()
		change(&op, &inv)
		l := &link{}
		c, err := open(t, dir).Deliver(context.Background(), op, inv, l.send)
		wantUnconfirmed(t, name, c, err)
		if got := files(t, dir); l.sends() != 0 || len(got) != 0 {
			t.Errorf("%s: %d sends, directory holds %v", name, l.sends(), got)
		}
	}

	dir := t.TempDir()
	op, inv := captured()
	c, err := open(t, dir).Deliver(context.Background(), op, inv, nil)
	wantUnconfirmed(t, "no way to send", c, err)
	if got := files(t, dir); len(got) != 0 {
		t.Errorf("no way to send: directory holds %v", got)
	}
}

func TestOpenDeliveriesNeedsADirectoryAndAMark(t *testing.T) {
	if d, err := OpenDeliveries(t.TempDir(), nil); err == nil || d != nil {
		t.Errorf("no mark: %v", err)
	}
	if d, err := OpenDeliveries("", LocalDisk); err == nil || d != nil {
		t.Errorf("no directory: %v", err)
	}
}

func TestDeliverHoldsOnEveryAnswerButTheMatchingOne(t *testing.T) {
	op, inv := captured()
	good, _ := confirm(op)
	other := op
	other.ID = "operation-2"
	otherGood, _ := confirm(other)
	closed := errors.New("the link closed")
	for name, answer := range map[string]struct {
		c   Confirmation
		err error
	}{
		"an error":                         {err: closed},
		"the confirmation and an error":    {c: good, err: closed},
		"nothing":                          {},
		"the id alone":                     {c: Confirmation{ID: op.ID}},
		"the digest alone":                 {c: Confirmation{OperationDigest: good.OperationDigest}},
		"another id":                       {c: Confirmation{ID: other.ID, OperationDigest: good.OperationDigest}},
		"another digest":                   {c: Confirmation{ID: op.ID, OperationDigest: otherGood.OperationDigest}},
		"another operation's confirmation": {c: otherGood},
	} {
		dir := t.TempDir()
		d := open(t, dir)
		l := &link{answer: func(Operation) (Confirmation, error) { return answer.c, answer.err }}
		c, err := d.Deliver(context.Background(), op, inv, l.send)
		wantUnconfirmed(t, name, c, err)
		if got := files(t, dir); l.sends() != 1 || len(got) != 1 {
			t.Fatalf("%s: %d sends, directory holds %v", name, l.sends(), got)
		}
		c, err = d.Confirmed(op)
		wantUnconfirmed(t, name+", read back", c, err)

		l.answer = nil
		c, err = d.Deliver(context.Background(), op, inv, l.send)
		wantConfirmed(t, name+", sent again", op, c, err)
		if !reflect.DeepEqual(l.got, []Operation{op, op}) {
			t.Fatalf("%s: the worker was sent %+v", name, l.got)
		}
	}
}

func TestDeliverAcceptsOnlyTheSameOperationUnderAnID(t *testing.T) {
	changes := map[string]func(*Operation, *Inventory){
		"another link epoch": func(op *Operation, _ *Inventory) { op.Epoch++ },
		"another generation": func(op *Operation, _ *Inventory) {
			op.Request.Generation, op.Request.Receipts[0].Generation, op.Request.Receipts[1].Generation = 4, 4, 4
		},
		"another team":          func(op *Operation, _ *Inventory) { op.Request.Team = "team-b" },
		"another controller":    func(op *Operation, _ *Inventory) { op.Request.Controller = "controller-b" },
		"another order":         func(op *Operation, _ *Inventory) { op.Request.Admission.GrantID = "order-ref-2" },
		"another admission seq": func(op *Operation, _ *Inventory) { op.Request.Admission.Seq++ },
		"admitted a second later": func(op *Operation, _ *Inventory) {
			op.Request.Admission.CreatedAt = signed.At(op.Request.Admission.CreatedAt.Add(time.Second))
		},
		"another manifest":          func(op *Operation, _ *Inventory) { op.Request.Receipts[1].Manifest[5]++ },
		"another size":              func(op *Operation, _ *Inventory) { op.Request.Receipts[0].Size++ },
		"stored a nanosecond later": func(op *Operation, _ *Inventory) { op.Request.Receipts[0].At = op.Request.Receipts[0].At.Add(1) },
		"not shut down cleanly":     func(op *Operation, _ *Inventory) { op.Request.Receipts[0].Clean = false },
		"receipts in another order": func(op *Operation, _ *Inventory) { r := op.Request.Receipts; r[0], r[1] = r[1], r[0] },
		"a later wake of the sandbox": func(op *Operation, inv *Inventory) {
			inv.Wake, op.Wake, op.Request.Receipts[0].Wake, op.Request.Receipts[1].Wake = 8, 8, 8, 8
			bind(op, *inv)
		},
		"another state disk": func(op *Operation, inv *Inventory) {
			inv.Disk[1]++
			op.Request.Receipts[0].Disk = inv.Disk
			bind(op, *inv)
		},
	}
	for _, confirmed := range []bool{false, true} {
		for name, change := range changes {
			dir := t.TempDir()
			d := open(t, dir)
			op, inv := captured()
			l := &link{answer: lost}
			if confirmed {
				l.answer = nil
			}
			_, _ = d.Deliver(context.Background(), op, inv, l.send)
			kept := files(t, dir)

			changed, changedInv := captured()
			change(&changed, &changedInv)
			l.answer = nil
			c, err := d.Deliver(context.Background(), changed, changedInv, l.send)
			wantUnconfirmed(t, name, c, err)
			c, err = d.Confirmed(changed)
			wantUnconfirmed(t, name+", read back", c, err)
			if got := files(t, dir); l.sends() != 1 || !reflect.DeepEqual(got, kept) {
				t.Fatalf("%s (confirmed %v): %d sends, directory went from %v to %v", name, confirmed, l.sends(), kept, got)
			}

			c, err = d.Deliver(context.Background(), op, inv, l.send)
			wantConfirmed(t, name+", the first operation", op, c, err)
			want := 2
			if confirmed {
				want = 1
			}
			if l.sends() != want {
				t.Fatalf("%s (confirmed %v): %d sends, want %d", name, confirmed, l.sends(), want)
			}
		}
	}
}

func TestDeliverTakesTheSameInstantsInAnotherLocation(t *testing.T) {
	d := open(t, t.TempDir())
	op, inv := captured()
	l := &link{answer: lost}
	_, _ = d.Deliver(context.Background(), op, inv, l.send)

	moved, _ := captured()
	zone := time.FixedZone("", -7*3600)
	moved.Request.Admission.CreatedAt.Time = moved.Request.Admission.CreatedAt.In(zone)
	for i := range moved.Request.Receipts {
		moved.Request.Receipts[i].At = moved.Request.Receipts[i].At.In(zone)
	}
	l.answer = nil
	c, err := d.Deliver(context.Background(), moved, inv, l.send)
	wantConfirmed(t, "another location", op, c, err)
}

func TestDeliverSendsNothingBeforeTheDurabilityMark(t *testing.T) {
	dir := t.TempDir()
	op, inv := captured()
	l := &link{}
	behind := errors.New("the other copy is behind")
	d, err := OpenDeliveries(dir, func(context.Context) error { return behind })
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		c, deliverErr := d.Deliver(context.Background(), op, inv, l.send)
		wantUnconfirmed(t, "no mark", c, deliverErr)
		if !errors.Is(deliverErr, behind) {
			t.Fatalf("the mark's error is hidden: %v", deliverErr)
		}
	}
	if got := files(t, dir); l.sends() != 0 || len(got) != 1 {
		t.Fatalf("%d sends, directory holds %v", l.sends(), got)
	}

	c, err := open(t, dir).Deliver(context.Background(), op, inv, l.send)
	wantConfirmed(t, "with the mark", op, c, err)
	if l.sends() != 1 {
		t.Fatalf("%d sends", l.sends())
	}
}

func TestDeliverSendsTheOperationItKeptWhenTheMarkChangesTheCallersList(t *testing.T) {
	dir := t.TempDir()
	op, inv := captured()
	kept, _ := captured()
	want, err := confirm(kept)
	if err != nil {
		t.Fatal(err)
	}
	d, err := OpenDeliveries(dir, func(context.Context) error {
		op.Request.Receipts[0].Size++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	l := &link{}
	c, err := d.Deliver(context.Background(), op, inv, l.send)
	if err != nil || c != want {
		t.Fatalf("confirmation %+v, error %v, want %+v", c, err, want)
	}
	if len(l.got) != 1 || operationDigest(t, l.got[0]) != want.OperationDigest {
		t.Fatalf("the worker was sent another operation than the one kept: %+v", l.got)
	}
	c, err = open(t, dir).Confirmed(kept)
	wantConfirmed(t, "the kept operation, read back", kept, c, err)
}

func TestANewProcessReopensEachOutcome(t *testing.T) {
	dir := t.TempDir()
	op, inv := captured()
	l := &link{answer: lost}
	c, err := open(t, dir).Deliver(context.Background(), op, inv, l.send)
	wantUnconfirmed(t, "the first process", c, err)

	second := open(t, dir)
	c, err = second.Confirmed(op)
	wantUnconfirmed(t, "the second process, before it sends", c, err)
	changed := op
	changed.Epoch++
	c, err = second.Deliver(context.Background(), changed, inv, l.send)
	wantUnconfirmed(t, "the second process, a changed operation", c, err)
	l.answer = nil
	c, err = second.Deliver(context.Background(), op, inv, l.send)
	wantConfirmed(t, "the second process", op, c, err)
	if !reflect.DeepEqual(l.got, []Operation{op, op}) {
		t.Fatalf("the worker was sent %+v", l.got)
	}

	third := open(t, dir)
	c, err = third.Confirmed(op)
	wantConfirmed(t, "the third process, read", op, c, err)
	c, err = third.Deliver(context.Background(), op, inv, l.send)
	wantConfirmed(t, "the third process, deliver", op, c, err)
	c, err = third.Confirmed(changed)
	wantUnconfirmed(t, "the third process, a changed operation", c, err)
	if l.sends() != 2 {
		t.Fatalf("%d sends", l.sends())
	}
}

func TestDeliverHoldsWhenTheOperationCannotBeKept(t *testing.T) {
	dir := t.TempDir()
	d := open(t, dir)
	op, inv := captured()
	blocked := d.path(op.ID, ".operation")
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	l := &link{}
	c, err := d.Deliver(context.Background(), op, inv, l.send)
	wantUnconfirmed(t, "blocked", c, err)
	if l.sends() != 0 {
		t.Fatalf("%d sends of an operation that was not kept", l.sends())
	}

	if err = os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	c, err = d.Deliver(context.Background(), op, inv, l.send)
	wantConfirmed(t, "unblocked", op, c, err)
}

func TestDeliverHoldsWhenTheConfirmationCannotBeKept(t *testing.T) {
	dir := t.TempDir()
	d := open(t, dir)
	op, inv := captured()
	blocked := d.path(op.ID, ".confirmation")
	l := &link{answer: func(sent Operation) (Confirmation, error) {
		if err := os.Mkdir(blocked, 0o700); err != nil {
			t.Error(err)
		}
		return confirm(sent)
	}}
	c, err := d.Deliver(context.Background(), op, inv, l.send)
	wantUnconfirmed(t, "blocked", c, err)
	c, err = d.Confirmed(op)
	wantUnconfirmed(t, "blocked, read back", c, err)
	l.answer = nil
	c, err = d.Deliver(context.Background(), op, inv, l.send)
	wantUnconfirmed(t, "still blocked", c, err)
	if l.sends() != 1 {
		t.Fatalf("%d sends while the confirmation's place cannot be read", l.sends())
	}

	if err = os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	c, err = open(t, dir).Deliver(context.Background(), op, inv, l.send)
	wantConfirmed(t, "unblocked", op, c, err)
	if !reflect.DeepEqual(l.got, []Operation{op, op}) {
		t.Fatalf("the worker was sent %+v", l.got)
	}
}

func TestDamagedRecordsConfirmNothing(t *testing.T) {
	op, inv := captured()
	for name, damage := range map[string]func(t *testing.T, d *Deliveries){
		"operation cut short": func(t *testing.T, d *Deliveries) {
			cut(t, d.path(op.ID, ".operation"))
		},
		"confirmation cut short": func(t *testing.T, d *Deliveries) {
			cut(t, d.path(op.ID, ".confirmation"))
		},
		"operation gone": func(t *testing.T, d *Deliveries) {
			if err := os.Remove(d.path(op.ID, ".operation")); err != nil {
				t.Fatal(err)
			}
		},
		"confirmation is another operation's": func(t *testing.T, d *Deliveries) {
			other := op
			other.ID = "operation-2"
			c, err := d.Deliver(context.Background(), other, inv, (&link{}).send)
			wantConfirmed(t, "the other operation", other, c, err)
			b, err := os.ReadFile(d.path(other.ID, ".confirmation"))
			if err == nil {
				err = os.WriteFile(d.path(op.ID, ".confirmation"), b, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			d := open(t, dir)
			l := &link{}
			c, err := d.Deliver(context.Background(), op, inv, l.send)
			wantConfirmed(t, "before the damage", op, c, err)
			damage(t, d)

			for _, reopened := range []*Deliveries{d, open(t, dir)} {
				c, err = reopened.Confirmed(op)
				wantUnconfirmed(t, "read", c, err)
				c, err = reopened.Deliver(context.Background(), op, inv, l.send)
				wantUnconfirmed(t, "deliver", c, err)
			}
			if l.sends() != 1 {
				t.Fatalf("%d sends", l.sends())
			}
		})
	}
}

func cut(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err == nil {
		err = os.Truncate(path, info.Size()-1)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestADamagedPendingOperationIsNotSentAgain(t *testing.T) {
	dir := t.TempDir()
	d := open(t, dir)
	op, inv := captured()
	l := &link{answer: lost}
	_, _ = d.Deliver(context.Background(), op, inv, l.send)
	cut(t, d.path(op.ID, ".operation"))
	l.answer = nil
	c, err := open(t, dir).Deliver(context.Background(), op, inv, l.send)
	wantUnconfirmed(t, "deliver", c, err)
	if l.sends() != 1 {
		t.Fatalf("%d sends", l.sends())
	}
}

func TestDeliverSurvivesAnInterruptedSend(t *testing.T) {
	dir := t.TempDir()
	d := open(t, dir)
	op, inv := captured()
	l := &link{answer: func(Operation) (Confirmation, error) { panic("the process is going down") }}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the send's panic was swallowed")
			}
		}()
		_, _ = d.Deliver(context.Background(), op, inv, l.send)
	}()
	c, err := d.Confirmed(op)
	wantUnconfirmed(t, "after the interruption", c, err)

	l.answer = nil
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err = d.Deliver(ctx, op, inv, l.send)
	wantConfirmed(t, "sent again", op, c, err)
	if !reflect.DeepEqual(l.got, []Operation{op, op}) {
		t.Fatalf("the worker was sent %+v", l.got)
	}
}

func TestDeliverKeepsAnAnswerThatArrivesAsTheCallerGivesUp(t *testing.T) {
	d := open(t, t.TempDir())
	op, inv := captured()
	ctx, cancel := context.WithCancel(context.Background())
	l := &link{answer: func(sent Operation) (Confirmation, error) {
		cancel()
		return confirm(sent)
	}}
	c, err := d.Deliver(ctx, op, inv, l.send)
	wantConfirmed(t, "deliver", op, c, err)
	c, err = d.Confirmed(op)
	wantConfirmed(t, "read back", op, c, err)
}

func TestConcurrentDeliveriesOfOneOperationSendOnce(t *testing.T) {
	d := open(t, t.TempDir())
	op, inv := captured()
	l := &link{}
	const callers = 16
	results := make([]Confirmation, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			mine, _ := captured()
			results[i], errs[i] = d.Deliver(context.Background(), mine, inv, l.send)
		})
	}
	wg.Wait()
	for i := range callers {
		wantConfirmed(t, "a concurrent caller", op, results[i], errs[i])
	}
	if l.sends() != 1 {
		t.Fatalf("%d sends", l.sends())
	}
}

func TestAWaitingDeliveryGivesUpWithItsContext(t *testing.T) {
	d := open(t, t.TempDir())
	op, inv := captured()
	sending, release := make(chan struct{}), make(chan struct{})
	l := &link{answer: func(sent Operation) (Confirmation, error) {
		close(sending)
		<-release
		return confirm(sent)
	}}
	first := make(chan error, 1)
	go func() {
		_, err := d.Deliver(context.Background(), op, inv, l.send)
		first <- err
	}()
	<-sending

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c, err := d.Deliver(ctx, op, inv, l.send)
	wantUnconfirmed(t, "the waiting caller", c, err)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the waiting caller: %v", err)
	}
	close(release)
	if err = <-first; err != nil {
		t.Fatal(err)
	}
	if l.sends() != 1 {
		t.Fatalf("%d sends", l.sends())
	}
}

func TestOperationsDoNotWaitForOrAnswerEachOther(t *testing.T) {
	dir := t.TempDir()
	d := open(t, dir)
	first, inv := captured()
	second := first
	second.ID = "operation-2"

	var arrived sync.WaitGroup
	arrived.Add(2)
	both := make(chan struct{})
	go func() {
		arrived.Wait()
		close(both)
	}()
	together := func(sent Operation) (Confirmation, error) {
		arrived.Done()
		select {
		case <-both:
			return confirm(sent)
		case <-time.After(30 * time.Second):
			return Confirmation{}, errors.New("the other operation's send never started")
		}
	}
	firstLink, secondLink := &link{answer: together}, &link{answer: together}
	firstDone := make(chan error, 1)
	go func() {
		_, err := d.Deliver(context.Background(), first, inv, firstLink.send)
		firstDone <- err
	}()
	c, err := d.Deliver(context.Background(), second, inv, secondLink.send)
	wantConfirmed(t, "the second operation", second, c, err)
	if err = <-firstDone; err != nil {
		t.Fatal(err)
	}

	third := first
	third.ID = "operation-3"
	c, err = d.Confirmed(third)
	wantUnconfirmed(t, "an operation that was never delivered", c, err)
	wrong := &link{answer: func(Operation) (Confirmation, error) { return confirm(first) }}
	c, err = d.Deliver(context.Background(), third, inv, wrong.send)
	wantUnconfirmed(t, "the first operation's answer to the third", c, err)

	elsewhere := open(t, t.TempDir())
	c, err = elsewhere.Confirmed(first)
	wantUnconfirmed(t, "another directory", c, err)
	c, err = d.Confirmed(first)
	wantConfirmed(t, "the first operation", first, c, err)
}

func TestNoIDChoosesAFileName(t *testing.T) {
	name := regexp.MustCompile(`^[0-9a-f]{64}\.(operation|confirmation)$`)
	for _, id := range []string{"../../outside", "/etc/outside", "a/b", ".", "..", "x\x00y", "operation.confirmation", string(bytes.Repeat([]byte("n"), 5000))} {
		parent := t.TempDir()
		dir := filepath.Join(parent, "deliveries")
		d := open(t, dir)
		op, inv := captured()
		op.ID = id
		c, err := d.Deliver(context.Background(), op, inv, (&link{}).send)
		wantConfirmed(t, "deliver", op, c, err)
		got := files(t, dir)
		if len(got) != 2 || !name.MatchString(got[0]) || !name.MatchString(got[1]) {
			t.Errorf("id %q: directory holds %v", id, got)
		}
		if outside := files(t, parent); len(outside) != 1 {
			t.Errorf("id %q: wrote beside the directory: %v", id, outside)
		}
	}
}

func TestDeliverSharesNoListWithItsCallerOrTheLink(t *testing.T) {
	dir := t.TempDir()
	d := open(t, dir)
	op, inv := captured()
	want, _ := captured()
	l := &link{answer: func(sent Operation) (Confirmation, error) {
		c, err := confirm(sent)
		sent.Request.Receipts[0].Size++
		sent.Request.Receipts[1] = artifact.Receipt{}
		return c, err
	}}
	c, err := d.Deliver(context.Background(), op, inv, l.send)
	wantConfirmed(t, "deliver", want, c, err)
	if !reflect.DeepEqual(op, want) {
		t.Fatalf("the link changed the caller's operation: %+v", op)
	}

	op.Request.Receipts[0].Size++
	inv.Checkouts[0] = "extra"
	c, err = open(t, dir).Confirmed(want)
	wantConfirmed(t, "read back after the caller changed its lists", want, c, err)
	c, err = d.Confirmed(op)
	wantUnconfirmed(t, "the changed operation", c, err)
}
