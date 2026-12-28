package workerplacement

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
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

// memory keeps reservations for as long as the test runs, each Save at the
// revision that follows the one it keeps, and fails every Save while
// failing is set.
type memory struct {
	mu      sync.Mutex
	kept    map[Key]Reservation
	saves   int
	failing bool
	// refuse is the number of the one Save to fail, counted from the first
	// that was kept.
	refuse int
	// read runs after each Load, with nothing held.
	read func()
}

func (m *memory) Load(k Key) (Reservation, bool, error) {
	m.mu.Lock()
	r, ok := m.kept[k]
	read := m.read
	m.mu.Unlock()
	if read != nil {
		read()
	}
	return r, ok, nil
}

func (m *memory) Save(r Reservation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failing || m.refuse == m.saves+1 {
		return errors.New("disk full")
	}
	if kept := m.kept[r.key()]; r.Revision != kept.Revision+1 {
		return fmt.Errorf("%w: revision %d is kept", ErrStale, kept.Revision)
	}
	m.saves++
	m.kept[r.key()] = r
	return nil
}

// selection is a selection service kept in memory: it reserves the worker
// it is told to give, once for each create ID of a team, and answers a
// request it has seen as it first did.
type selection struct {
	mu     sync.Mutex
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
	s.mu.Lock()
	defer s.mu.Unlock()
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
// with the controller's key, as a worker does, makes each create ID's VM
// once and starts it once for each boot's call ID.
type machine struct {
	t          *testing.T
	controller ed25519.PublicKey
	mu         sync.Mutex
	stated     []placementv1.Statement
	// calls is every create and boot received, in order.
	calls   []*hostpb.CallRequest
	made    map[string]bool
	started map[string]bool
	booted  int
	// lose drops the answer to the next call after the worker took it.
	lose bool
	// status is the worker's answer to a create, done when empty.
	status string
}

// lost reports, once, that the answer to the call being taken is to drop.
func (m *machine) lost() bool {
	lose := m.lose
	m.lose = false
	return lose
}

func (m *machine) Create(_ context.Context, statement string, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := placementv1.OpenStatement(statement, m.controller)
	if err != nil {
		m.t.Errorf("the worker cannot open the statement: %v", err)
		return nil, err
	}
	m.stated, m.calls = append(m.stated, s), append(m.calls, req)
	repeat := m.made[s.CreateID]
	m.made[s.CreateID] = true
	if m.lost() {
		return nil, errors.New("the link is cut")
	}
	status := hostcall.StatusDone
	if m.status != "" {
		status = m.status
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: status, Repeat: repeat}, nil
}

func (m *machine) FirstBoot(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, req)
	repeat := m.started[req.GetOpId()]
	if !repeat {
		m.started[req.GetOpId()] = true
		m.booted++
	}
	if m.lost() {
		return nil, errors.New("the link is cut")
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone, Repeat: repeat}, nil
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
	// unverified is the answer of Authorized when set, over that of
	// Limits and used that of Unused.
	unverified, over, used error
	// mu is held while a hook writes what follows.
	mu sync.Mutex
	// numbered counts the times Unused was asked.
	numbered int
	// last and unknown are the answer of Called.
	last    int64
	unknown error
	limited []Request
	linked  []Assignment
}

func newSite(t *testing.T) *site {
	key := seeded(2)
	return &site{
		t: t, clock: start, key: key, store: &memory{kept: map[Key]Reservation{}},
		service:  &selection{worker: workerX, seq: 4, ref: refX, reserved: map[string]Reply{}},
		machine:  &machine{t: t, controller: public(key), made: map[string]bool{}, started: map[string]bool{}},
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
			s.mu.Lock()
			defer s.mu.Unlock()
			s.limited = append(s.limited, r)
			return s.over
		},
		Unused: func(_ context.Context, scope Scope, session string, generation int64) error {
			if scope != s.scope(team) || session != "run-1" || generation != 1 {
				s.t.Errorf("the calls of generation %d of %q were asked about for %+v", generation, session, scope)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			s.numbered++
			return s.used
		},
		Called: func(_ context.Context, scope Scope, session string, generation int64) (int64, error) {
			if scope != s.scope(team) || session != "run-1" || generation != 1 {
				s.t.Errorf("the numbers of generation %d of %q were asked for %+v", generation, session, scope)
			}
			return s.last, s.unknown
		},
		Worker: func(_ context.Context, scope Scope, a Assignment) (Calls, error) {
			if scope != s.scope(team) {
				s.t.Errorf("a link was asked for %+v", scope)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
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

func vmSpec() *hostpb.HostSpec {
	return &hostpb.HostSpec{Image: "cloudfield/standard:1", CpuLimit: 1.5, MemoryLimitBytes: 2 << 30}
}

// kept is team A's reservation of generation 1 of run-1 as it is stored.
func (s *site) kept() Reservation {
	s.t.Helper()
	r, ok, err := s.store.Load(s.scope(teamA).key("run-1", 1))
	if err != nil || !ok {
		s.t.Fatalf("the reservation = %v, %v", ok, err)
	}
	return r
}

// A create is asked of the selection service with every field of the
// statement to come, checked against the team's assignments and limits,
// and reaches the worker as the statement the controller signed for the
// worker and the order selected.
func TestCreateSignsTheSelectionItAskedFor(t *testing.T) {
	s := newSite(t)
	reply, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec())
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
	if fmt.Sprint(s.limited) != fmt.Sprint([]Request{want, want}) || fmt.Sprint(s.linked) != fmt.Sprint([]Assignment{s.assigned[workerX]}) {
		t.Fatalf("limits were asked for %v and links for %v", s.limited, s.linked)
	}
	kept := s.kept()
	whole := Reservation{
		Revision: 4, Operator: "o", Request: want, Worker: workerX, Seq: 4, OrderRef: refX, Spec: kept.Spec,
		Admit: 1, Create: Call{ID: kept.Create.ID, Seq: 2, State: hostcall.StatusDone}, Boot: Call{ID: kept.Boot.ID, Seq: 3},
	}
	if kept != whole || len(kept.Spec) != 64 || s.store.saves != 4 {
		t.Fatalf("after %d saves the reservation is %+v", s.store.saves, kept)
	}
}

// Asked again after a lost answer, after a restart and long after the
// service last answered, a create is the same request and the same
// statement: the service reserves once and the worker makes one VM.
func TestCreateAskedAgainReservesAndMakesOnce(t *testing.T) {
	s := newSite(t)
	s.machine.lose = true
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err == nil {
		t.Fatal("Create over a cut link was answered")
	}
	s.service.down = ErrUnanswered
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrUnanswered) {
		t.Fatalf("Create with no answer from the service: %v", err)
	}
	s.service.down = nil
	s.clock = s.clock.Add(placementv1.Life)
	reply, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec())
	if err != nil || !reply.GetRepeat() {
		t.Fatalf("Create asked again = %v, %v", reply, err)
	}
	if len(s.service.asked) != 3 || s.service.asked[0] != s.service.asked[1] || s.service.asked[1] != s.service.asked[2] || len(s.service.reserved) != 1 {
		t.Fatalf("the service reserved %d times for %+v", len(s.service.reserved), s.service.asked)
	}
	if len(s.machine.stated) != 2 || s.machine.stated[0] != s.machine.stated[1] || len(s.machine.made) != 1 {
		t.Fatalf("the worker made %d VMs under %+v", len(s.machine.made), s.machine.stated)
	}
	if s.store.saves != 4 || s.numbered != 1 {
		t.Fatalf("the reservation was saved %d times, and its calls numbered %d times", s.store.saves, s.numbered)
	}
}

// Two teams create the same generation of a session of the same name:
// each has a reservation, a create ID and a statement of its own.
func TestEachTeamHasItsOwnReservation(t *testing.T) {
	s := newSite(t)
	for _, team := range []string{teamA, teamB} {
		if _, err := s.placer(team).Create(t.Context(), wanted(), vmSpec()); err != nil {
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
			if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrReply) {
				t.Fatalf("Create = %v", err)
			}
			kept, _, _ := s.store.Load(s.scope(teamA).key("run-1", 1))
			if kept.selected() || len(s.limited) != 1 || len(s.linked) != 0 || len(s.machine.stated) != 0 {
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
			if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err == nil {
				t.Fatal("Create over a cut link was answered")
			}
			s.assigned[workerY] = Assignment{Worker: workerY, Epoch: 7, Seq: 4, Ref: refY}
			s.assigned[workerX] = Assignment{Worker: workerX, Epoch: 7, Seq: 5, Ref: refY}
			s.service.edit = edit
			if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrMoved) {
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
			if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrNotAssigned) {
				t.Fatalf("Create = %v", err)
			}
			if len(s.limited) != 1 || len(s.linked) != 0 || len(s.machine.stated) != 0 {
				t.Fatal("a statement was signed")
			}
		})
	}
}

func TestCreateSignsNothingOverTheTeamsLimits(t *testing.T) {
	s := newSite(t)
	s.over = errors.New("over the team's memory")
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, s.over) {
		t.Fatalf("Create = %v", err)
	}
	if len(s.limited) != 1 || len(s.linked) != 0 || len(s.machine.stated) != 0 {
		t.Fatal("a statement was signed")
	}
	// Limits that refuse, or cannot be read, before the service is asked
	// leave no worker reserved for a create that nothing will send.
	if len(s.service.asked) != 0 || len(s.service.reserved) != 0 {
		t.Fatalf("the service was asked %d times and reserved %d workers for a create over the limits", len(s.service.asked), len(s.service.reserved))
	}

	// Limits that change while the service selects are read again before
	// anything is signed.
	s.over = nil
	since := errors.New("over the team's memory since the selection")
	s.service.edit = func(*Reply) { s.over = since }
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, since) {
		t.Fatalf("Create with limits that changed during the selection = %v", err)
	}
	if len(s.limited) != 3 || len(s.service.asked) != 1 || len(s.linked) != 0 || len(s.machine.stated) != 0 {
		t.Fatalf("limits were read %d times around %d selections, and a statement was signed", len(s.limited), len(s.service.asked))
	}
}

// Past its time to start a create asks nobody, and a generation is not
// reserved again for another VM.
func TestCreateIsNotStartedLateNorAsAnotherVM(t *testing.T) {
	s := newSite(t)
	s.service.down = ErrUnavailable
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Create with no worker to give: %v", err)
	}
	s.service.down = nil
	for name, other := range map[string]func(*Want, *hostpb.HostSpec){
		"another class":  func(w *Want, _ *hostpb.HostSpec) { w.Class = "large" },
		"another end":    func(w *Want, _ *hostpb.HostSpec) { w.EndBy = w.EndBy.Add(time.Hour) },
		"another memory": func(_ *Want, spec *hostpb.HostSpec) { spec.MemoryLimitBytes <<= 1 },
		"another CPU":    func(_ *Want, spec *hostpb.HostSpec) { spec.CpuLimit = 4 },
		"another image":  func(_ *Want, spec *hostpb.HostSpec) { spec.Image = "cloudfield/standard:2" },
		"another user":   func(_ *Want, spec *hostpb.HostSpec) { spec.User = "root" },
	} {
		want, spec := wanted(), vmSpec()
		other(&want, spec)
		if _, err := s.placer(teamA).Create(t.Context(), want, spec); !errors.Is(err, ErrReserved) {
			t.Errorf("Create of %s = %v", name, err)
		}
	}
	s.clock = s.clock.Add(placementv1.Life + time.Second)
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrExpired) {
		t.Fatalf("Create past its time to start: %v", err)
	}
	if len(s.service.asked) != 1 || len(s.machine.stated) != 0 || s.store.saves != 2 {
		t.Fatalf("the service was asked %d times and the worker %d, after %d saves", len(s.service.asked), len(s.machine.stated), s.store.saves)
	}
}

// A create asked for past its time to start closes its reservation for
// good: with the clock back inside the window nothing more is asked or
// sent under it. The VM its create was answered as made is still first
// started, once.
func TestALateCreateClosesItsReservation(t *testing.T) {
	s := newSite(t)
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	s.clock = start.Add(placementv1.Life + time.Second)
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrExpired) {
		t.Fatalf("Create past its time to start: %v", err)
	}
	s.clock = start
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrExpired) {
		t.Fatalf("Create under a closed reservation: %v", err)
	}
	if _, err := s.placer(teamA).FirstBoot(t.Context(), "run-1", 1); err != nil {
		t.Fatalf("FirstBoot of a made VM under a closed reservation: %v", err)
	}
	kept, _, _ := s.store.Load(s.scope(teamA).key("run-1", 1))
	if !kept.Closed || kept.Worker != workerX || len(s.service.asked) != 1 || len(s.machine.stated) != 1 || s.machine.booted != 1 || s.store.saves != 7 {
		t.Fatalf("after %d saves the reservation is %+v; the service was asked %d times and the worker %d", s.store.saves, kept, len(s.service.asked), len(s.machine.stated))
	}
}

// A reservation is its controller's alone: one that holds another
// certificate, or is another operator's, neither creates nor first starts
// under it.
func TestAReservationIsOfTheControllerThatMadeIt(t *testing.T) {
	s := newSite(t)
	whole := s.placer(teamA).cfg
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err != nil {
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
		if _, err = p.Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrReserved) {
			t.Errorf("Create at %s = %v", name, err)
		}
		if _, err = p.FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, ErrReserved) {
			t.Errorf("FirstBoot at %s = %v", name, err)
		}
	}
	other := whole
	other.Scope.Operator = "p"
	p, err := New(other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, ErrNoSelection) {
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
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err == nil || len(s.service.asked) != 0 {
		t.Fatalf("Create = %v after %d requests", err, len(s.service.asked))
	}
	s.store.failing = false
	s.service.edit = func(*Reply) { s.store.failing = true }
	if _, err := s.placer(teamA).Create(t.Context(), wanted(), vmSpec()); err == nil || len(s.machine.stated) != 0 || len(s.linked) != 0 {
		t.Fatalf("Create = %v after %d statements", err, len(s.machine.stated))
	}
}

func TestCreateTakesOnlyAVMOfAGenerationOfAWholeSession(t *testing.T) {
	for name, change := range map[string]func(*Want, **hostpb.HostSpec){
		"no CPU ceiling":          func(_ *Want, spec **hostpb.HostSpec) { (*spec).CpuLimit = 0 },
		"no memory ceiling":       func(_ *Want, spec **hostpb.HostSpec) { (*spec).MemoryLimitBytes = 0 },
		"no spec":                 func(_ *Want, spec **hostpb.HostSpec) { *spec = nil },
		"half a run ID":           func(w *Want, _ **hostpb.HostSpec) { w.Session = "1" },
		"generation zero":         func(w *Want, _ **hostpb.HostSpec) { w.Generation = 0 },
		"an end before the start": func(w *Want, _ **hostpb.HostSpec) { w.EndBy = start.Add(placementv1.Life) },
	} {
		s := newSite(t)
		want, spec := wanted(), vmSpec()
		change(&want, &spec)
		if _, err := s.placer(teamA).Create(t.Context(), want, spec); err == nil || len(s.store.kept) != 0 || len(s.service.asked) != 0 {
			t.Errorf("Create of %s = %v, with %d reservations", name, err, len(s.store.kept))
		}
	}
}

// A first boot goes to the worker selected for its create, while the
// team's assignments still have that worker under the same order.
func TestFirstBootGoesWhereItsCreateWent(t *testing.T) {
	s := newSite(t)
	p := s.placer(teamA)
	if _, err := p.FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, ErrNoSelection) {
		t.Fatalf("FirstBoot before any create: %v", err)
	}
	if _, err := p.Create(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.placer(teamB).FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, ErrNoSelection) {
		t.Fatalf("FirstBoot of another team's create: %v", err)
	}
	reply, err := s.placer(teamA).FirstBoot(t.Context(), "run-1", 1)
	if err != nil || reply.GetStatus() != hostcall.StatusDone || s.machine.booted != 1 || s.linked[len(s.linked)-1] != s.assigned[workerX] {
		t.Fatalf("FirstBoot = %v, %v", reply, err)
	}
	s.assigned[workerX] = Assignment{Worker: workerX, Epoch: 7, Seq: 5, Ref: refY}
	if _, err = p.FirstBoot(t.Context(), "run-1", 1); !errors.Is(err, ErrNotAssigned) || s.machine.booted != 1 {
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
	if _, err = p.Create(t.Context(), wanted(), vmSpec()); err == nil || s.kept().Create.State != Sent {
		t.Fatalf("Create took an answer to another call: %v, and stored %q", err, s.kept().Create.State)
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
		"no record of calls":   func(c *Config) { c.Unused = nil },
		"no numbers of calls":  func(c *Config) { c.Called = nil },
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

// What a Placer gives of a create is what it stored of it: nothing before
// the create was asked for, a request with no statement while no worker
// is selected, then the very statement the worker was sent. A controller
// at another epoch is given none of it.
func TestAReservationIsReadAsItWasStored(t *testing.T) {
	s := newSite(t)
	p := s.placer(teamA)
	if _, ok, err := p.Reservation("run-1", 1); ok || err != nil {
		t.Fatalf("Reservation before any create = %v, %v", ok, err)
	}
	s.service.down = ErrUnavailable
	if _, err := p.Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Create with no worker to give: %v", err)
	}
	r, ok, err := p.Reservation("run-1", 1)
	if err != nil || !ok || r != s.kept() {
		t.Fatalf("Reservation with no worker selected = %+v, %v, %v", r, ok, err)
	}
	if st, selected := r.Statement(); selected {
		t.Fatalf("a reservation with no worker selected states %+v", st)
	}
	s.heal()
	if _, err = p.Create(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	if r, ok, err = p.Reservation("run-1", 1); err != nil || !ok || r != s.kept() || r.Create.State != statusDone {
		t.Fatalf("Reservation after the create = %+v, %v, %v", r, ok, err)
	}
	if st, selected := r.Statement(); !selected || len(s.machine.stated) != 1 || st != s.machine.stated[0] {
		t.Fatalf("the reservation states %+v, %v, and the worker was sent %+v", st, selected, s.machine.stated)
	}
	if _, ok, err = p.Reservation("run-1", 2); ok || err != nil {
		t.Fatalf("Reservation of a generation never asked for = %v, %v", ok, err)
	}
	later := p.cfg
	later.Scope.Epoch++
	if p, err = New(later); err != nil {
		t.Fatal(err)
	}
	if _, ok, err = p.Reservation("run-1", 1); ok || !errors.Is(err, ErrReserved) {
		t.Fatalf("Reservation at a later epoch = %v, %v", ok, err)
	}
}

// Select stores a selection after every check a create makes before it is
// signed, and sends no worker anything. The create that follows asks the
// service the same request and is sent that selection.
func TestSelectStoresASelectionAndSendsNoWorkerAnything(t *testing.T) {
	s := newSite(t)
	p := s.placer(teamA)
	r, err := p.Select(t.Context(), wanted(), vmSpec())
	if err != nil || r != s.kept() || r.Worker != workerX || r.Seq != 4 || r.OrderRef != refX || r.Create.State != "" {
		t.Fatalf("Select = %+v, %v", r, err)
	}
	if again, againErr := p.Select(t.Context(), wanted(), vmSpec()); againErr != nil || again != r {
		t.Fatalf("Select asked again = %+v, %v", again, againErr)
	}
	s.over = errors.New("over the team's limits")
	if _, err = p.Select(t.Context(), wanted(), vmSpec()); err == nil || len(s.service.asked) != 2 {
		t.Fatalf("Select over the limits = %v, and the service was asked %d times", err, len(s.service.asked))
	}
	s.heal()
	s.unverified = errors.New("no current view")
	if _, err = p.Select(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrNotAssigned) {
		t.Fatalf("Select with no current assignment = %v", err)
	}
	s.heal()
	if len(s.machine.stated) != 0 || len(s.linked) != 0 || s.kept() != r {
		t.Fatalf("selecting sent the worker %d creates, asked for %d links, and stored %+v", len(s.machine.stated), len(s.linked), s.kept())
	}

	if _, err = p.Create(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	for i, asked := range s.service.asked {
		if asked != r.Request {
			t.Errorf("request %d to the service was %+v", i, asked)
		}
	}
	if st, _ := r.Statement(); len(s.machine.stated) != 1 || s.machine.stated[0] != st {
		t.Fatalf("the worker was sent %+v", s.machine.stated)
	}
}
