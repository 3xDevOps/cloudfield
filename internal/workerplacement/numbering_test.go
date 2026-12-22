package workerplacement

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
)

func TestTheStatusesReadAreTheWorkersOwn(t *testing.T) {
	if statusDone != hostcall.StatusDone || statusRunning != hostcall.StatusRunning {
		t.Fatalf("done is %q and running %q", statusDone, statusRunning)
	}
}

// numbers is every call the machine received as its operation, op_id and
// seq, each once however often it came.
func (m *machine) numbers() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var got []string
	seen := map[string]bool{}
	for _, c := range m.calls {
		n := fmt.Sprintf("%s %s %d", c.GetOp(), c.GetOpId(), c.GetSeq())
		if !seen[n] {
			seen[n] = true
			got = append(got, n)
		}
	}
	return got
}

// heal undoes every fault a test set.
func (s *site) heal() {
	s.store.failing, s.store.refuse, s.store.read = false, 0, nil
	s.service.down, s.service.edit = nil, nil
	s.over, s.unverified, s.used = nil, nil, nil
	s.machine.lose, s.machine.status = false, ""
}

// The calls of a create are stored with its create ID before anything is
// asked: the worker's own admit is left the generation's first number, the
// create goes out as the second and the first boot as the third, each
// under an ID of its own and with what the worker answered stored.
func TestACreateAndItsFirstBootAreNumberedWithTheReservation(t *testing.T) {
	s := newSite(t)
	s.service.down = ErrUnavailable
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Create with no worker to give: %v", err)
	}
	first := s.kept()
	if first.Revision != 1 || first.Admit != 1 || first.Create != (Call{ID: first.Create.ID, Seq: 2}) || first.Boot != (Call{ID: first.Boot.ID, Seq: 3}) ||
		len(first.Create.ID) != 32 || len(first.Boot.ID) != 32 || first.Create.ID == first.Boot.ID || first.Create.ID == first.Request.CreateID {
		t.Fatalf("before anything was asked the reservation is %+v", first)
	}
	s.heal()
	p := s.placer(teamA)
	if _, err := p.Create(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.FirstBoot(t.Context(), "run-1", 1); err != nil {
		t.Fatal(err)
	}
	calls := s.machine.calls
	if len(calls) != 2 {
		t.Fatalf("the worker took %d calls", len(calls))
	}
	create, boot := calls[0], calls[1]
	if create.GetOp() != "create" || create.GetOpId() != first.Create.ID || create.GetSeq() != 2 || create.GetRunId() != "run-1" || create.GetGeneration() != 1 || !proto.Equal(create.GetSpec(), vmSpec()) {
		t.Errorf("the create was sent as %v", create)
	}
	if boot.GetOp() != "boot" || boot.GetOpId() != first.Boot.ID || boot.GetSeq() != 3 || boot.GetRunId() != "run-1" || boot.GetGeneration() != 1 || boot.GetSpec() != nil {
		t.Errorf("the first boot was sent as %v", boot)
	}
	last := s.kept()
	want := first
	want.Revision, want.Worker, want.Seq, want.OrderRef = 6, workerX, 4, refX
	want.Create.State, want.Boot.State = hostcall.StatusDone, hostcall.StatusDone
	if last != want {
		t.Fatalf("the reservation is %+v, want %+v", last, want)
	}
}

// Wherever a controller stops, the one that starts in its place sends the
// worker the calls the first would have: one create and one first boot,
// under the IDs and numbers stored before either left. A create whose
// answer is not stored is asked again before its VM is first started.
func TestAControllerThatStartsAgainSendsTheSameCalls(t *testing.T) {
	for name, c := range map[string]struct {
		during string
		fault  func(*site)
	}{
		"before its calls are stored":            {"create", func(s *site) { s.store.refuse = 1 }},
		"with no answer from the service":        {"create", func(s *site) { s.service.down = ErrUnanswered }},
		"before its selection is stored":         {"create", func(s *site) { s.store.refuse = 2 }},
		"before the limits are read":             {"create", func(s *site) { s.over = errors.New("the limits are not read") }},
		"before the create is stored as leaving": {"create", func(s *site) { s.store.refuse = 3 }},
		"before the create's answer came":        {"create", func(s *site) { s.machine.lose = true }},
		"before the create's answer is stored":   {"create", func(s *site) { s.store.refuse = 4 }},
		"before the boot is stored as leaving":   {"boot", func(s *site) { s.store.refuse = 5 }},
		"before the boot's answer came":          {"boot", func(s *site) { s.machine.lose = true }},
		"before the boot's answer is stored":     {"boot", func(s *site) { s.store.refuse = 6 }},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			p := s.placer(teamA)
			if c.during == "boot" {
				if _, err := p.Create(t.Context(), wanted(), vmSpec()); err != nil {
					t.Fatal(err)
				}
			}
			c.fault(s)
			var err error
			if c.during == "boot" {
				_, err = p.FirstBoot(t.Context(), "run-1", 1)
			} else {
				_, err = p.Create(t.Context(), wanted(), vmSpec())
			}
			if err == nil {
				t.Fatal("the call was answered through the fault")
			}
			s.heal()

			p = s.placer(teamA)
			if c.during == "create" {
				sent := len(s.machine.calls)
				if _, err = p.FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, ErrUnsettled) && !errors.Is(err, ErrNoSelection) {
					t.Fatalf("FirstBoot before the create was asked again: %v", err)
				}
				if len(s.machine.calls) != sent {
					t.Fatal("a first boot was sent for a create with no stored answer")
				}
			}
			reply, err := p.Create(t.Context(), wanted(), vmSpec())
			if err != nil || reply.GetStatus() != hostcall.StatusDone {
				t.Fatalf("Create asked again = %v, %v", reply, err)
			}
			if reply, err = p.FirstBoot(t.Context(), "run-1", 1); err != nil || reply.GetStatus() != hostcall.StatusDone {
				t.Fatalf("FirstBoot asked again = %v, %v", reply, err)
			}
			kept := s.kept()
			want := []string{"create " + kept.Create.ID + " 2", "boot " + kept.Boot.ID + " 3"}
			if got := s.machine.numbers(); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("the worker took the calls %v, want %v", got, want)
			}
			if len(s.machine.made) != 1 || s.machine.booted != 1 || len(s.service.reserved) != 1 {
				t.Errorf("%d VMs were made and %d started, under %d selections", len(s.machine.made), s.machine.booted, len(s.service.reserved))
			}
			for _, statement := range s.machine.stated {
				if statement != s.machine.stated[0] {
					t.Errorf("the worker was sent the statements %+v", s.machine.stated)
				}
			}
			if kept.Create.State != hostcall.StatusDone || kept.Boot.State != hostcall.StatusDone || kept.Worker != workerX {
				t.Errorf("the reservation is %+v", kept)
			}
		})
	}
}

// What is stored of a create is the worker's last answer that says what
// became of it. An answer given while the call still runs says nothing,
// and neither it nor a refusal lets the VM be first started. An answer
// that the create was done stays, whatever a later one says.
func TestOnlyAnAnswerThatTheCreateWasDoneLetsItsVMStart(t *testing.T) {
	s := newSite(t)
	p := s.placer(teamA)
	for _, c := range []struct{ answer, stored string }{
		{hostcall.StatusRunning, Sent},
		{hostcall.StatusRefused, hostcall.StatusRefused},
		{hostcall.StatusRunning, hostcall.StatusRefused},
		{hostcall.StatusInterrupted, hostcall.StatusInterrupted},
		{hostcall.StatusFailed, hostcall.StatusFailed},
	} {
		s.machine.status = c.answer
		reply, err := p.Create(t.Context(), wanted(), vmSpec())
		if err != nil || reply.GetStatus() != c.answer || s.kept().Create.State != c.stored {
			t.Fatalf("Create answered %q = %v, %v, stored as %q", c.answer, reply, err, s.kept().Create.State)
		}
		if _, err = p.FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, ErrUnsettled) {
			t.Fatalf("FirstBoot after the create was answered %q: %v", c.answer, err)
		}
	}
	for _, answer := range []string{hostcall.StatusDone, hostcall.StatusRefused, hostcall.StatusRunning} {
		s.machine.status = answer
		if _, err := p.Create(t.Context(), wanted(), vmSpec()); err != nil || s.kept().Create.State != hostcall.StatusDone {
			t.Fatalf("Create answered %q after it was done: %v, stored as %q", answer, err, s.kept().Create.State)
		}
	}
	if _, err := p.FirstBoot(t.Context(), "run-1", 1); err != nil || s.machine.booted != 1 {
		t.Fatalf("FirstBoot = %v after %d boots", err, s.machine.booted)
	}
	if got := s.machine.numbers(); len(got) != 2 {
		t.Errorf("the worker took the calls %v", got)
	}
}

// A generation that something else called for is not numbered: nothing is
// stored, asked or sent for it. The record is asked once, before the
// calls are stored, and not again. A reservation stored without its calls
// gets none afterwards.
func TestAGenerationSomethingElseCalledForIsNotNumbered(t *testing.T) {
	s := newSite(t)
	s.used = errors.New("a call of this generation is recorded")
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrLane) || !errors.Is(err, s.used) {
		t.Fatalf("Create of a generation in use: %v", err)
	}
	if len(s.store.kept) != 0 || len(s.service.asked) != 0 || len(s.machine.calls) != 0 {
		t.Fatalf("%d reservations were stored and the service asked %d times", len(s.store.kept), len(s.service.asked))
	}
	s.used = nil
	s.machine.lose = true
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err == nil {
		t.Fatal("Create over a cut link was answered")
	}
	s.used = errors.New("asked again")
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err != nil || s.numbered != 2 {
		t.Fatalf("Create asked again = %v, with the record asked %d times", err, s.numbered)
	}

	bare := s.kept()
	bare.Revision, bare.Admit, bare.Create, bare.Boot = bare.Revision+1, 0, Call{}, Call{}
	if err := s.store.Save(bare); err != nil {
		t.Fatal(err)
	}
	sent := len(s.machine.calls)
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrLane) {
		t.Errorf("Create under a reservation with no calls: %v", err)
	}
	if _, err := s.placer(teamA).FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, ErrLane) {
		t.Errorf("FirstBoot under a reservation with no calls: %v", err)
	}
	if s.kept() != bare || len(s.machine.calls) != sent {
		t.Errorf("the reservation is %+v after %d calls", s.kept(), len(s.machine.calls)-sent)
	}
}

// A create that may have reached its worker stays that worker's: with its
// answer lost, a selection of another worker, a view that has the worker
// under another order and a spec that changed each send nothing, and
// leave the create as it was. Asked again as it first was, it goes to the
// same worker as the same call.
func TestACreateThatMayHaveLeftIsNotGivenToAnotherWorker(t *testing.T) {
	s := newSite(t)
	s.machine.lose = true
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err == nil {
		t.Fatal("Create over a cut link was answered")
	}
	before := s.kept()
	if before.Create.State != Sent || before.Worker != workerX {
		t.Fatalf("the reservation is %+v", before)
	}
	other := vmSpec()
	other.Image = "aether/standard:2"
	for name, c := range map[string]struct {
		change func()
		spec   *hostpb.HostSpec
		want   error
	}{
		"another worker selected": {change: func() {
			s.assigned[workerY] = Assignment{Worker: workerY, Epoch: 7, Seq: 4, Ref: refY}
			s.service.edit = func(r *Reply) { r.Statement.Worker, r.OrderRef = workerY, refY }
		}, want: ErrMoved},
		"the worker under a later order": {change: func() {
			s.assigned[workerX] = Assignment{Worker: workerX, Epoch: 7, Seq: 5, Ref: refY}
		}, want: ErrNotAssigned},
		"another spec": {change: func() {}, spec: other, want: ErrReserved},
	} {
		c.change()
		spec := vmSpec()
		if c.spec != nil {
			spec = c.spec
		}
		if _, err := s.placer(teamA).Create(t.Context(), wanted(), spec); !errors.Is(err, c.want) {
			t.Errorf("Create with %s = %v", name, err)
		}
		if _, err := s.placer(teamA).FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, ErrUnsettled) {
			t.Errorf("FirstBoot with %s = %v", name, err)
		}
		s.heal()
		s.assigned = map[string]Assignment{workerX: {Worker: workerX, Epoch: 7, Seq: 4, Ref: refX}}
		if s.kept() != before || len(s.machine.calls) != 1 {
			t.Fatalf("with %s the reservation is %+v after %d calls", name, s.kept(), len(s.machine.calls))
		}
	}
	reply, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec())
	if err != nil || !reply.GetRepeat() || len(s.linked) == 0 || s.linked[len(s.linked)-1].Worker != workerX {
		t.Fatalf("Create asked again = %v, %v", reply, err)
	}
	if got := s.machine.numbers(); fmt.Sprint(got) != fmt.Sprint([]string{"create " + before.Create.ID + " 2"}) {
		t.Errorf("the worker took the calls %v", got)
	}
}

// The time to start passing settles nothing: a create that may have
// reached its worker is closed with its answer still unknown, and nothing
// more is sent under it, to that worker or another.
func TestALateCreateIsClosedWithItsAnswerUnknown(t *testing.T) {
	s := newSite(t)
	s.machine.lose = true
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err == nil {
		t.Fatal("Create over a cut link was answered")
	}
	s.clock = start.Add(placementv1.Life + time.Second)
	for range 2 {
		if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrExpired) {
			t.Fatalf("Create past its time to start: %v", err)
		}
	}
	if _, err := s.placer(teamA).FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, ErrExpired) {
		t.Fatalf("FirstBoot under a closed reservation: %v", err)
	}
	kept := s.kept()
	if !kept.Closed || kept.Create.State != Sent || kept.Boot.State != "" || kept.Worker != workerX || len(s.machine.calls) != 1 || len(s.service.asked) != 1 {
		t.Fatalf("the reservation is %+v after %d calls", kept, len(s.machine.calls))
	}
}

// A create whose answer was lost is stored as made on its caller's word,
// which is the worker's own record, and its first boot then goes out as
// the call that was stored. Nothing is stored for a create that never
// left, nor under a closed reservation.
func TestSettleStoresALostAnswerAsMade(t *testing.T) {
	s := newSite(t)
	if _, err := s.placer(teamA).Select(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.placer(teamA).Settle("run-1", 1); !errors.Is(err, ErrUnsettled) {
		t.Fatalf("Settle of a create that never left: %v", err)
	}
	s.machine.lose = true
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err == nil {
		t.Fatal("Create over a cut link was answered")
	}
	s.clock = start.Add(placementv1.Life + time.Second)
	for range 2 {
		if r, err := s.placer(teamA).Settle("run-1", 1); err != nil || r.Create.State != hostcall.StatusDone || r.Closed {
			t.Fatalf("Settle = %+v, %v", r, err)
		}
	}
	if reply, err := s.placer(teamA).FirstBoot(t.Context(), "run-1", 1); err != nil || reply.GetStatus() != hostcall.StatusDone || s.machine.booted != 1 {
		t.Fatalf("FirstBoot of the settled create = %v, %v", reply, err)
	}

	closed := newSite(t)
	closed.machine.lose = true
	if _, err := closed.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err == nil {
		t.Fatal("Create over a cut link was answered")
	}
	closed.clock = start.Add(placementv1.Life + time.Second)
	if _, err := closed.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrExpired) {
		t.Fatalf("Create past its time to start: %v", err)
	}
	if _, err := closed.placer(teamA).Settle("run-1", 1); !errors.Is(err, ErrExpired) || closed.kept().Create.State != Sent {
		t.Fatalf("Settle under a closed reservation: %v, kept %+v", err, closed.kept())
	}
}

// Close closes a reservation only past its create's time to start, once,
// and no create leaves under it afterwards.
func TestCloseStopsACreateThatNeverLeft(t *testing.T) {
	s := newSite(t)
	if _, err := s.placer(teamA).Select(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.placer(teamA).Close("run-1", 1); err == nil || s.kept().Closed {
		t.Fatalf("Close within the time to start: %v", err)
	}
	s.clock = start.Add(placementv1.Life + time.Second)
	saves := s.store.saves
	for range 2 {
		if r, err := s.placer(teamA).Close("run-1", 1); err != nil || !r.Closed || r.Create.State != "" {
			t.Fatalf("Close = %+v, %v", r, err)
		}
	}
	s.clock = start
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrExpired) {
		t.Fatalf("Create under a closed reservation: %v", err)
	}
	if s.store.saves != saves+1 || len(s.machine.calls) != 0 {
		t.Fatalf("%d saves and %d calls after the close; want one save and no call", s.store.saves-saves, len(s.machine.calls))
	}
}

// Many callers of one Placer make one VM and start it once: each sends
// the call that was stored, and the worker carries it out for the first.
func TestCallersAtOnceSendOneCreateAndOneFirstBoot(t *testing.T) {
	s := newSite(t)
	p := s.placer(teamA)
	const callers = 8
	both := func(call func() (bool, error)) (first int) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		for range callers {
			wg.Go(func() {
				repeat, err := call()
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					t.Errorf("a caller was answered %v", err)
				}
				if !repeat {
					first++
				}
			})
		}
		wg.Wait()
		return first
	}
	created := both(func() (bool, error) {
		reply, err := p.Create(t.Context(), wanted(), vmSpec())
		return reply.GetRepeat(), err
	})
	started := both(func() (bool, error) {
		reply, err := p.FirstBoot(t.Context(), "run-1", 1)
		return reply.GetRepeat(), err
	})
	kept := s.kept()
	want := []string{"create " + kept.Create.ID + " 2", "boot " + kept.Boot.ID + " 3"}
	if got := s.machine.numbers(); fmt.Sprint(got) != fmt.Sprint(want) || created != 1 || started != 1 {
		t.Errorf("the worker took the calls %v, %d creates and %d boots as the first", got, created, started)
	}
	if len(s.machine.made) != 1 || s.machine.booted != 1 || len(s.service.reserved) != 1 || s.store.saves != 6 || kept.Revision != 6 {
		t.Errorf("%d VMs were made and %d started, after %d saves", len(s.machine.made), s.machine.booted, s.store.saves)
	}
}

// A second controller started on the same reservations, while the first
// is between reading one and storing it, takes the reservation first: the
// first's write is refused as stale and it sends nothing under what it
// read. Asked again, it sends the call the second stored.
func TestAStaleWriteOfAReservationIsRefused(t *testing.T) {
	for name, at := range map[string]int{"the first reservation": 1, "the selection": 2, "the create as leaving": 3} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			first, second := s.placer(teamA), s.placer(teamA)
			loads := 0
			s.store.read = func() {
				s.store.mu.Lock()
				loads++
				due := loads == at
				s.store.mu.Unlock()
				if !due {
					return
				}
				s.machine.lose = true
				if _, err := second.Create(t.Context(), wanted(), vmSpec()); err == nil {
					t.Error("the second controller's create over a cut link was answered")
				}
			}
			if _, err := first.Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrStale) {
				t.Fatalf("the first controller's Create = %v", err)
			}
			kept := s.kept()
			if got := s.machine.numbers(); fmt.Sprint(got) != fmt.Sprint([]string{"create " + kept.Create.ID + " 2"}) || len(s.machine.calls) != 1 {
				t.Fatalf("the worker took the calls %v", got)
			}
			s.store.read = nil
			reply, err := first.Create(t.Context(), wanted(), vmSpec())
			if err != nil || !reply.GetRepeat() || len(s.machine.made) != 1 || len(s.service.reserved) != 1 || len(s.machine.numbers()) != 1 {
				t.Fatalf("the first controller's Create asked again = %v, %v", reply, err)
			}
		})
	}
}

// Controllers started at once on one directory of reservations store one
// reservation between them: each write that lost its turn is refused, and
// every call that reaches the worker is the one that was stored.
func TestControllersAtOnceOnOneDirectoryStoreOneReservation(t *testing.T) {
	s := newSite(t)
	cfg := s.placer(teamA).cfg
	cfg.Reservations = Dir(t.TempDir())
	var wg sync.WaitGroup
	for range 8 {
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			for range 64 {
				if _, err = p.Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrStale) {
					break
				}
			}
			if err != nil {
				t.Errorf("a controller's Create = %v", err)
			}
		})
	}
	wg.Wait()
	kept, ok, err := cfg.Reservations.Load(s.scope(teamA).key("run-1", 1))
	if err != nil || !ok || kept.Create.State != hostcall.StatusDone || kept.Revision != 4 {
		t.Fatalf("the reservation = %+v, %v, %v", kept, ok, err)
	}
	if got := s.machine.numbers(); fmt.Sprint(got) != fmt.Sprint([]string{"create " + kept.Create.ID + " 2"}) || len(s.machine.made) != 1 || len(s.service.reserved) != 1 {
		t.Errorf("the worker took the calls %v and made %d VMs under %d selections", got, len(s.machine.made), len(s.service.reserved))
	}
}
