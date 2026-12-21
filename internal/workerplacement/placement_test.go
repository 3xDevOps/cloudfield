package workerplacement

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const (
	teamA   = "tabcdefghijkl"
	teamB   = "tmnopqrstuvwx"
	workerX = "w1"
	workerY = "w2"
	refX    = "1111111111111111111111111111111111111111111111111111111111111111"
	refY    = "2222222222222222222222222222222222222222222222222222222222222222"
)

var start = time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)

func seeded(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

func public(key ed25519.PrivateKey) ed25519.PublicKey { return key.Public().(ed25519.PublicKey) }

// memory keeps reservations for as long as the test runs, and fails every
// Save while failing is set.
type memory struct {
	kept    map[Key]Reservation
	saves   int
	failing bool
}

func (m *memory) Load(k Key) (Reservation, bool, error) {
	r, ok := m.kept[k]
	return r, ok, nil
}

func (m *memory) Save(r Reservation) error {
	if m.failing {
		return errors.New("disk full")
	}
	m.saves++
	m.kept[r.key()] = r
	return nil
}

// selection is a selection service kept in memory: it reserves the worker
// it is told to give, once for each create ID of a team, and answers a
// request it has seen as it first did.
type selection struct {
	worker string
	seq    int64
	ref    string
	// asked is every request received, and reserved the first answer to
	// each create ID of each team.
	asked    []Request
	reserved map[string]Reply
	// edit changes an answer on its way out, and down is the answer to
	// everything when set.
	edit func(*Reply)
	down error
}

func (s *selection) Select(_ context.Context, r Request) (Reply, error) {
	s.asked = append(s.asked, r)
	if s.down != nil {
		return Reply{}, s.down
	}
	key := r.Team + "/" + r.CreateID
	reply, ok := s.reserved[key]
	if !ok {
		reply = Reply{Statement: r.statement(s.worker, s.seq), OrderRef: s.ref}
		s.reserved[key] = reply
	}
	if s.edit != nil {
		s.edit(&reply)
	}
	return reply, nil
}

// machine is a worker's create and first boot. It opens each statement
// with the controller's key, as a worker does, and makes each create ID's
// VM once.
type machine struct {
	t          *testing.T
	controller ed25519.PublicKey
	stated     []placementv1.Statement
	made       map[string]bool
	booted     int
	// lose drops the answer to the next create after the worker took it.
	lose bool
}

func (m *machine) Create(_ context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	s, err := placementv1.OpenStatement(statement, m.controller)
	if err != nil {
		m.t.Errorf("the worker cannot open the statement: %v", err)
		return nil, err
	}
	m.stated = append(m.stated, s)
	repeat := m.made[s.CreateID]
	m.made[s.CreateID] = true
	if m.lose {
		m.lose = false
		return nil, errors.New("the link is cut")
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone, Repeat: repeat}, nil
}

func (m *machine) FirstBoot(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	m.booted++
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone}, nil
}

// site is one controller of team A with a worker assigned to its team, the
// selection service that gives that worker, and what the controller's
// hooks were asked.
type site struct {
	t        *testing.T
	clock    time.Time
	key      ed25519.PrivateKey
	store    *memory
	service  *selection
	machine  *machine
	assigned map[string]Assignment
	// unverified is the answer of Authorized when set, and over that of
	// Limits.
	unverified, over error
	limited          []Request
	linked           []Assignment
}

func newSite(t *testing.T) *site {
	key := seeded(2)
	return &site{
		t: t, clock: start, key: key, store: &memory{kept: map[Key]Reservation{}},
		service:  &selection{worker: workerX, seq: 4, ref: refX, reserved: map[string]Reply{}},
		machine:  &machine{t: t, controller: public(key), made: map[string]bool{}},
		assigned: map[string]Assignment{workerX: {Worker: workerX, Epoch: 7, Seq: 4, Ref: refX}},
	}
}

func (s *site) scope(team string) Scope {
	return Scope{Operator: "o", Cell: "c1", Team: team, Controller: placementv1.ControllerName(public(s.key)), Epoch: 7}
}

// placer is the controller of team as it starts: it remembers only what
// its reservations keep.
func (s *site) placer(team string) *Placer {
	s.t.Helper()
	p, err := New(Config{
		Scope: s.scope(team), Key: s.key, Selector: s.service, Reservations: s.store,
		Authorized: func(_ context.Context, scope Scope, worker string) (Assignment, error) {
			if scope != s.scope(team) {
				s.t.Errorf("assignments were asked for %+v", scope)
			}
			if s.unverified != nil {
				return Assignment{}, s.unverified
			}
			a, ok := s.assigned[worker]
			if !ok {
				return Assignment{}, errors.New("no such worker in the view")
			}
			return a, nil
		},
		Limits: func(_ context.Context, scope Scope, r Request) error {
			if scope != s.scope(team) {
				s.t.Errorf("limits were asked for %+v", scope)
			}
			s.limited = append(s.limited, r)
			return s.over
		},
		Worker: func(_ context.Context, scope Scope, a Assignment) (Calls, error) {
			if scope != s.scope(team) {
				s.t.Errorf("a link was asked for %+v", scope)
			}
			s.linked = append(s.linked, a)
			return s.machine, nil
		},
		Now: func() time.Time { return s.clock },
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return p
}

func wanted() Want {
	return Want{Session: "run-1", Generation: 1, Class: "standard", EndBy: start.Add(time.Hour)}
}

func createCall(id string, seq int64) *hostpb.CallRequest {
	return &hostpb.CallRequest{OpId: id, RunId: "run-1", Generation: 1, Seq: seq, Op: "create", Spec: &hostpb.HostSpec{
		Image: "aether/standard:1", CpuLimit: 1.5, MemoryLimitBytes: 2 << 30,
	}}
}

func bootCall(id string, seq int64) *hostpb.CallRequest {
	return &hostpb.CallRequest{OpId: id, RunId: "run-1", Generation: 1, Seq: seq, Op: "boot"}
}

// A create is asked of the selection service with every field of the
// statement to come, checked against the team's assignments and limits,
// and reaches the worker as the statement the controller signed for the
// worker and the order selected.
func TestCreateSignsTheSelectionItAskedFor(t *testing.T) {
	s := newSite(t)
	reply, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2))
	if err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Fatalf("Create = %v, %v", reply, err)
	}
	want := Request{
		Version: 1, Cell: "c1", Team: teamA, Controller: placementv1.ControllerName(public(s.key)), Epoch: 7,
		Session: "run-1", Generation: 1, Kind: "session", Class: "standard", Shape: placementv1.Shape{CPUMillis: 1500, MemoryBytes: 2 << 30},
		IssuedAt: signed.At(start), CreateBy: signed.At(start.Add(placementv1.Life)), EndBy: signed.At(start.Add(time.Hour)),
	}
	if len(s.service.asked) != 1 {
		t.Fatalf("the service was asked %d times", len(s.service.asked))
	}
	asked := s.service.asked[0]
	if len(asked.CreateID) != 32 {
		t.Fatalf("the create ID is %q", asked.CreateID)
	}
	want.CreateID = asked.CreateID
	if asked != want {
		t.Fatalf("the service was asked\n%+v, want\n%+v", asked, want)
	}
	if len(s.machine.stated) != 1 || s.machine.stated[0] != want.statement(workerX, 4) {
		t.Fatalf("the worker was sent %+v", s.machine.stated)
	}
	if fmt.Sprint(s.limited) != fmt.Sprint([]Request{want}) || fmt.Sprint(s.linked) != fmt.Sprint([]Assignment{s.assigned[workerX]}) {
		t.Fatalf("limits were asked for %v and links for %v", s.limited, s.linked)
	}
	kept, ok, _ := s.store.Load(s.scope(teamA).key("run-1", 1))
	if !ok || kept != (Reservation{Operator: "o", Request: want, Worker: workerX, Seq: 4, OrderRef: refX}) || s.store.saves != 2 {
		t.Fatalf("after %d saves the reservation is %+v", s.store.saves, kept)
	}
}

// Asked again after a lost answer, after a restart and long after the
// service last answered, a create is the same request and the same
// statement: the service reserves once and the worker makes one VM.
func TestCreateAskedAgainReservesAndMakesOnce(t *testing.T) {
	s := newSite(t)
	s.machine.lose = true
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); err == nil {
		t.Fatal("Create over a cut link was answered")
	}
	s.service.down = ErrUnanswered
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); !errors.Is(err, ErrUnanswered) {
		t.Fatalf("Create with no answer from the service: %v", err)
	}
	s.service.down = nil
	s.clock = s.clock.Add(placementv1.Life)
	reply, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-2", 4))
	if err != nil || !reply.GetRepeat() || reply.GetOpId() != "op-2" {
		t.Fatalf("Create asked again = %v, %v", reply, err)
	}
	if len(s.service.asked) != 3 || s.service.asked[0] != s.service.asked[1] || s.service.asked[1] != s.service.asked[2] || len(s.service.reserved) != 1 {
		t.Fatalf("the service reserved %d times for %+v", len(s.service.reserved), s.service.asked)
	}
	if len(s.machine.stated) != 2 || s.machine.stated[0] != s.machine.stated[1] || len(s.machine.made) != 1 {
		t.Fatalf("the worker made %d VMs under %+v", len(s.machine.made), s.machine.stated)
	}
	if s.store.saves != 2 {
		t.Fatalf("the reservation was saved %d times", s.store.saves)
	}
}

// Two teams create the same generation of a session of the same name:
// each has a reservation, a create ID and a statement of its own.
func TestEachTeamHasItsOwnReservation(t *testing.T) {
	s := newSite(t)
	for _, team := range []string{teamA, teamB} {
		if _, err := s.placer(team).Create(t.Context(), wanted(), createCall("op-1", 2)); err != nil {
			t.Fatalf("team %s: %v", team, err)
		}
	}
	a, b := s.machine.stated[0], s.machine.stated[1]
	if a.Team != teamA || b.Team != teamB || a.CreateID == b.CreateID || len(s.service.reserved) != 2 || len(s.store.kept) != 2 {
		t.Fatalf("the teams' statements are %+v and %+v", a, b)
	}
}

// An answer that is not the request with a worker and a serve order
// filled in is no selection: nothing is stored of it, checked or signed.
func TestCreateRefusesAnAnswerThatIsNotItsSelection(t *testing.T) {
	for name, edit := range map[string]func(*Reply){
		"another team":         func(r *Reply) { r.Statement.Team = teamB },
		"another cell":         func(r *Reply) { r.Statement.Cell = "c2" },
		"another controller":   func(r *Reply) { r.Statement.Controller = placementv1.ControllerName(public(seeded(9))) },
		"another epoch":        func(r *Reply) { r.Statement.Epoch++ },
		"another session":      func(r *Reply) { r.Statement.Session = "run-2" },
		"another generation":   func(r *Reply) { r.Statement.Generation++ },
		"another kind":         func(r *Reply) { r.Statement.Kind = "bare" },
		"another class":        func(r *Reply) { r.Statement.Class = "large" },
		"a larger VM":          func(r *Reply) { r.Statement.Shape.MemoryBytes <<= 1 },
		"another create ID":    func(r *Reply) { r.Statement.CreateID = strings.Repeat("0", 32) },
		"a later start":        func(r *Reply) { r.Statement.CreateBy = signed.At(r.Statement.CreateBy.Add(time.Second)) },
		"an earlier issue":     func(r *Reply) { r.Statement.IssuedAt = signed.At(r.Statement.IssuedAt.Add(-time.Second)) },
		"a later end":          func(r *Reply) { r.Statement.EndBy = signed.At(r.Statement.EndBy.Add(time.Hour)) },
		"another version":      func(r *Reply) { r.Statement.Version++ },
		"under a lease":        func(r *Reply) { r.Statement.Under = placementv1.UnderLease },
		"no worker":            func(r *Reply) { r.Statement.Worker = "" },
		"no order":             func(r *Reply) { r.Statement.Seq = 0 },
		"no reference":         func(r *Reply) { r.OrderRef = "" },
		"an upper-case hash":   func(r *Reply) { r.OrderRef = strings.ToUpper(strings.Repeat("ab", 32)) },
		"a reference too long": func(r *Reply) { r.OrderRef += "0" },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.service.edit = edit
			if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); !errors.Is(err, ErrReply) {
				t.Fatalf("Create = %v", err)
			}
			kept, _, _ := s.store.Load(s.scope(teamA).key("run-1", 1))
			if kept.selected() || len(s.limited) != 0 || len(s.linked) != 0 || len(s.machine.stated) != 0 {
				t.Fatalf("the answer was acted on: %+v", kept)
			}
		})
	}
}

// A create that was selected a worker is never taken to another, nor to
// the same worker under another order.
func TestCreateRefusesASelectionThatMoved(t *testing.T) {
	for name, edit := range map[string]func(*Reply){
		"another worker":    func(r *Reply) { r.Statement.Worker = workerY },
		"another order":     func(r *Reply) { r.Statement.Seq++ },
		"another reference": func(r *Reply) { r.OrderRef = refY },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.machine.lose = true
			if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); err == nil {
				t.Fatal("Create over a cut link was answered")
			}
			s.assigned[workerY] = Assignment{Worker: workerY, Epoch: 7, Seq: 4, Ref: refY}
			s.assigned[workerX] = Assignment{Worker: workerX, Epoch: 7, Seq: 5, Ref: refY}
			s.service.edit = edit
			if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); !errors.Is(err, ErrMoved) {
				t.Fatalf("Create = %v", err)
			}
			kept, _, _ := s.store.Load(s.scope(teamA).key("run-1", 1))
			if kept.Worker != workerX || kept.Seq != 4 || kept.OrderRef != refX || len(s.machine.stated) != 1 {
				t.Fatalf("the reservation is %+v after %d statements", kept, len(s.machine.stated))
			}
		})
	}
}

// A selection the team's verified assignments do not bear out, in the
// worker, the epoch, the order or its reference, is not signed.
func TestCreateSignsNothingTheAssignmentsDoNotBearOut(t *testing.T) {
	for name, change := range map[string]func(*site){
		"no current view":   func(s *site) { s.unverified = errors.New("no current read since start") },
		"not in the view":   func(s *site) { delete(s.assigned, workerX) },
		"another worker":    func(s *site) { s.assigned[workerX] = Assignment{Worker: workerY, Epoch: 7, Seq: 4, Ref: refX} },
		"an earlier epoch":  func(s *site) { s.assigned[workerX] = Assignment{Worker: workerX, Epoch: 6, Seq: 4, Ref: refX} },
		"a later order":     func(s *site) { s.assigned[workerX] = Assignment{Worker: workerX, Epoch: 7, Seq: 5, Ref: refX} },
		"another reference": func(s *site) { s.assigned[workerX] = Assignment{Worker: workerX, Epoch: 7, Seq: 4, Ref: refY} },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			change(s)
			if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); !errors.Is(err, ErrNotAssigned) {
				t.Fatalf("Create = %v", err)
			}
			if len(s.limited) != 0 || len(s.linked) != 0 || len(s.machine.stated) != 0 {
				t.Fatal("a statement was signed")
			}
		})
	}
}

func TestCreateSignsNothingOverTheTeamsLimits(t *testing.T) {
	s := newSite(t)
	s.over = errors.New("over the team's memory")
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); !errors.Is(err, s.over) {
		t.Fatalf("Create = %v", err)
	}
	if len(s.limited) != 1 || len(s.linked) != 0 || len(s.machine.stated) != 0 {
		t.Fatal("a statement was signed")
	}
}

// Past its time to start a create asks nobody, and a generation is not
// reserved again for another VM.
func TestCreateIsNotStartedLateNorAsAnotherVM(t *testing.T) {
	s := newSite(t)
	s.service.down = ErrUnavailable
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Create with no worker to give: %v", err)
	}
	s.service.down = nil
	for name, other := range map[string]func(*Want, *hostpb.CallRequest){
		"another class":  func(w *Want, _ *hostpb.CallRequest) { w.Class = "large" },
		"another end":    func(w *Want, _ *hostpb.CallRequest) { w.EndBy = w.EndBy.Add(time.Hour) },
		"another memory": func(_ *Want, r *hostpb.CallRequest) { r.Spec.MemoryLimitBytes <<= 1 },
		"another CPU":    func(_ *Want, r *hostpb.CallRequest) { r.Spec.CpuLimit = 4 },
	} {
		want, req := wanted(), createCall("op-1", 2)
		other(&want, req)
		if _, err := s.placer(teamA).Create(t.Context(), want, req); !errors.Is(err, ErrReserved) {
			t.Errorf("Create of %s = %v", name, err)
		}
	}
	s.clock = s.clock.Add(placementv1.Life + time.Second)
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); !errors.Is(err, ErrExpired) {
		t.Fatalf("Create past its time to start: %v", err)
	}
	if len(s.service.asked) != 1 || len(s.machine.stated) != 0 || s.store.saves != 2 {
		t.Fatalf("the service was asked %d times and the worker %d, after %d saves", len(s.service.asked), len(s.machine.stated), s.store.saves)
	}
}

// A create asked for past its time to start closes its reservation for
// good: with the clock back inside the window, and after a create that
// made its VM, nothing more is asked, sent or first started under it.
func TestALateCreateClosesItsReservation(t *testing.T) {
	s := newSite(t)
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); err != nil {
		t.Fatal(err)
	}
	s.clock = start.Add(placementv1.Life + time.Second)
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); !errors.Is(err, ErrExpired) {
		t.Fatalf("Create past its time to start: %v", err)
	}
	s.clock = start
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-2", 4)); !errors.Is(err, ErrExpired) {
		t.Fatalf("Create under a closed reservation: %v", err)
	}
	if _, err := s.placer(teamA).FirstBoot(t.Context(), "run-1", 1, bootCall("op-3", 5)); !errors.Is(err, ErrExpired) {
		t.Fatalf("FirstBoot under a closed reservation: %v", err)
	}
	kept, _, _ := s.store.Load(s.scope(teamA).key("run-1", 1))
	if !kept.Closed || kept.Worker != workerX || len(s.service.asked) != 1 || len(s.machine.stated) != 1 || s.machine.booted != 0 || s.store.saves != 3 {
		t.Fatalf("after %d saves the reservation is %+v; the service was asked %d times and the worker %d", s.store.saves, kept, len(s.service.asked), len(s.machine.stated))
	}
}

// A reservation is its controller's alone: one that holds another
// certificate, or is another operator's, neither creates nor first starts
// under it.
func TestAReservationIsOfTheControllerThatMadeIt(t *testing.T) {
	s := newSite(t)
	whole := s.placer(teamA).cfg
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); err != nil {
		t.Fatal(err)
	}
	later := seeded(9)
	for name, edit := range map[string]func(*Config){
		"a later epoch": func(c *Config) { c.Scope.Epoch++ },
		"another key": func(c *Config) {
			c.Key, c.Scope.Controller = later, placementv1.ControllerName(public(later))
		},
	} {
		cfg := whole
		edit(&cfg)
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = p.Create(t.Context(), wanted(), createCall("op-2", 4)); !errors.Is(err, ErrReserved) {
			t.Errorf("Create at %s = %v", name, err)
		}
		if _, err = p.FirstBoot(t.Context(), "run-1", 1, bootCall("op-3", 5)); !errors.Is(err, ErrReserved) {
			t.Errorf("FirstBoot at %s = %v", name, err)
		}
	}
	other := whole
	other.Scope.Operator = "p"
	p, err := New(other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.FirstBoot(t.Context(), "run-1", 1, bootCall("op-3", 5)); !errors.Is(err, ErrNoSelection) {
		t.Errorf("FirstBoot by another operator's controller = %v", err)
	}
	if len(s.service.asked) != 1 || len(s.machine.stated) != 1 || s.machine.booted != 0 {
		t.Errorf("the service was asked %d times and the worker %d", len(s.service.asked), len(s.machine.stated))
	}
}

// Nothing is asked for a create whose identity could not be stored, nor
// signed for a selection that could not be.
func TestCreateStopsWhereItsReservationIsNotStored(t *testing.T) {
	s := newSite(t)
	s.store.failing = true
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); err == nil || len(s.service.asked) != 0 {
		t.Fatalf("Create = %v after %d requests", err, len(s.service.asked))
	}
	s.store.failing = false
	s.service.edit = func(*Reply) { s.store.failing = true }
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), createCall("op-1", 2)); err == nil || len(s.machine.stated) != 0 || len(s.linked) != 0 {
		t.Fatalf("Create = %v after %d statements", err, len(s.machine.stated))
	}
}

func TestCreateTakesOnlyACreateOfItsSession(t *testing.T) {
	for name, c := range map[string]struct {
		want func(*Want)
		req  func(*hostpb.CallRequest)
	}{
		"a boot":                  {req: func(r *hostpb.CallRequest) { r.Op = "boot" }},
		"another session":         {req: func(r *hostpb.CallRequest) { r.RunId = "run-2" }},
		"another generation":      {req: func(r *hostpb.CallRequest) { r.Generation = 2 }},
		"no CPU ceiling":          {req: func(r *hostpb.CallRequest) { r.Spec.CpuLimit = 0 }},
		"no memory ceiling":       {req: func(r *hostpb.CallRequest) { r.Spec.MemoryLimitBytes = 0 }},
		"no spec":                 {req: func(r *hostpb.CallRequest) { r.Spec = nil }},
		"half a run ID":           {want: func(w *Want) { w.Session = "1" }, req: func(r *hostpb.CallRequest) { r.RunId = "1" }},
		"generation zero":         {want: func(w *Want) { w.Generation = 0 }, req: func(r *hostpb.CallRequest) { r.Generation = 0 }},
		"an end before the start": {want: func(w *Want) { w.EndBy = start.Add(placementv1.Life) }},
	} {
		s := newSite(t)
		want, req := wanted(), createCall("op-1", 2)
		if c.want != nil {
			c.want(&want)
		}
		if c.req != nil {
			c.req(req)
		}
		if _, err := s.placer(teamA).Create(t.Context(), want, req); err == nil || len(s.store.kept) != 0 || len(s.service.asked) != 0 {
			t.Errorf("Create of %s = %v, with %d reservations", name, err, len(s.store.kept))
		}
	}
}

// A first boot goes to the worker selected for its create, while the
// team's assignments still have that worker under the same order.
func TestFirstBootGoesWhereItsCreateWent(t *testing.T) {
	s := newSite(t)
	p := s.placer(teamA)
	if _, err := p.FirstBoot(t.Context(), "run-1", 1, bootCall("op-2", 3)); !errors.Is(err, ErrNoSelection) {
		t.Fatalf("FirstBoot before any create: %v", err)
	}
	if _, err := p.Create(t.Context(), wanted(), createCall("op-1", 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.FirstBoot(t.Context(), "run-1", 1, createCall("op-2", 3)); err == nil {
		t.Fatal("FirstBoot took a create")
	}
	if _, err := s.placer(teamB).FirstBoot(t.Context(), "run-1", 1, bootCall("op-2", 3)); !errors.Is(err, ErrNoSelection) {
		t.Fatalf("FirstBoot of another team's create: %v", err)
	}
	reply, err := s.placer(teamA).FirstBoot(t.Context(), "run-1", 1, bootCall("op-2", 3))
	if err != nil || reply.GetStatus() != hostcall.StatusDone || s.machine.booted != 1 || s.linked[len(s.linked)-1] != s.assigned[workerX] {
		t.Fatalf("FirstBoot = %v, %v", reply, err)
	}
	s.assigned[workerX] = Assignment{Worker: workerX, Epoch: 7, Seq: 5, Ref: refY}
	if _, err = p.FirstBoot(t.Context(), "run-1", 1, bootCall("op-3", 4)); !errors.Is(err, ErrNotAssigned) || s.machine.booted != 1 {
		t.Fatalf("FirstBoot under a later order: %v", err)
	}
}

// answersAs is a worker whose answers name another call.
type answersAs struct{ *machine }

func (a answersAs) Create(ctx context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	reply, err := a.machine.Create(ctx, statement, req)
	reply.OpId = "op-other"
	return reply, err
}

func TestAnAnswerToAnotherCallIsNoAnswer(t *testing.T) {
	s := newSite(t)
	cfg := s.placer(teamA).cfg
	cfg.Worker = func(context.Context, Scope, Assignment) (Calls, error) { return answersAs{s.machine}, nil }
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.Create(t.Context(), wanted(), createCall("op-1", 2)); err == nil {
		t.Fatal("Create took an answer to another call")
	}
}

func TestNewRefusesAPlacerThatLacksAPart(t *testing.T) {
	s := newSite(t)
	whole := s.placer(teamA).cfg
	for name, edit := range map[string]func(*Config){
		"no selection service": func(c *Config) { c.Selector = nil },
		"no reservations":      func(c *Config) { c.Reservations = nil },
		"no assignments":       func(c *Config) { c.Authorized = nil },
		"no limits":            func(c *Config) { c.Limits = nil },
		"no workers":           func(c *Config) { c.Worker = nil },
		"no clock":             func(c *Config) { c.Now = nil },
		"no operator":          func(c *Config) { c.Scope.Operator = "" },
		"no team":              func(c *Config) { c.Scope.Team = "" },
		"epoch zero":           func(c *Config) { c.Scope.Epoch = 0 },
		"no key":               func(c *Config) { c.Key = nil },
		"another key":          func(c *Config) { c.Key = seeded(9) },
	} {
		cfg := whole
		edit(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("New with %s made a placer", name)
		}
	}
}
