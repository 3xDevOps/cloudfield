package workerplacement

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const holdX = "3333333333333333333333333333333333333333333333333333333333333333"

// holds is a selection service's holds kept in memory: it holds the
// worker it is told to give, once for each create ID, and opens one
// window for each hold.
type holds struct {
	worker string
	seq    int64
	ref    string
	held   []HoldRequest
	opened []FinalizeRequest
	// lose drops the next answer after the service took the request, and
	// down is the answer to everything when set.
	lose bool
	down error
}

func (h *holds) Hold(_ context.Context, r HoldRequest) (Hold, error) {
	if h.down != nil {
		return Hold{}, h.down
	}
	h.held = append(h.held, r)
	if h.lose {
		h.lose = false
		return Hold{}, ErrUnanswered
	}
	return Hold{Worker: h.worker, Under: placementv1.UnderOrder, Seq: h.seq, OrderRef: h.ref, ID: holdX}, nil
}

func (h *holds) Finalize(_ context.Context, r FinalizeRequest) (Reply, error) {
	if h.down != nil {
		return Reply{}, h.down
	}
	h.opened = append(h.opened, r)
	if h.lose {
		h.lose = false
		return Reply{}, ErrUnanswered
	}
	q := Request{
		Version: r.Version, Cell: r.Cell, Team: r.Team, Controller: r.Controller, Epoch: r.Epoch,
		Session: r.Session, Generation: r.Generation, Kind: r.Kind, Class: r.Class, Shape: r.Shape,
		CreateID: r.CreateID, IssuedAt: r.IssuedAt, CreateBy: r.CreateBy, EndBy: r.EndBy,
	}
	return Reply{Statement: q.statement(h.worker, h.seq), OrderRef: h.ref}, nil
}

// holding is team A's controller as it starts, taking holds from h.
func (s *site) holding(h *holds) *Placer {
	p := s.placer(teamA)
	p.cfg.Holder = h
	return p
}

func newHolds() *holds { return &holds{worker: workerX, seq: 4, ref: refX} }

func TestWorkerSandboxRequiresCheckedHoldAndMatchingKind(t *testing.T) {
	for _, kind := range []vmkind.Kind{vmkind.Terminal, vmkind.Assistant} {
		t.Run(string(kind), func(t *testing.T) {
			s, h := newSite(t), newHolds()
			p := s.holding(h)
			p.cfg.Unused = func(context.Context, Scope, string, int64) error { return nil }
			row, _ := vmkind.Of(kind)
			want := wanted()
			want.Kind, want.Session = kind, row.NamePrefix+"0123456789abcdef0123456789abcdef"
			if _, err := p.Select(t.Context(), want, vmSpec()); !errors.Is(err, ErrOff) {
				t.Fatalf("unchecked selection = %v", err)
			}
			p.cfg.check = func(context.Context, Reservation) error { return nil }
			p.cfg.Holder = nil
			if _, err := p.Select(t.Context(), want, vmSpec()); !errors.Is(err, ErrOff) {
				t.Fatalf("selection without a holder = %v", err)
			}
			p.cfg.Holder = h
			for _, other := range []vmkind.Kind{vmkind.SignIn, vmkind.Session, vmkind.Terminal, vmkind.Assistant} {
				wrong := want
				wrong.Kind = other
				if other != kind {
					if _, err := p.Select(t.Context(), wrong, vmSpec()); err == nil {
						t.Fatalf("selected as %s", other)
					}
				}
			}
			want.Generation = 2
			if kind == vmkind.Assistant {
				if _, err := p.Select(t.Context(), want, vmSpec()); err == nil {
					t.Fatal("selected a second Assistant generation")
				}
				want.Generation = 1
			}
			if _, err := p.Create(t.Context(), want, vmSpec()); !errors.Is(err, ErrNoSelection) {
				t.Fatalf("direct create = %v", err)
			}
			r, err := p.Select(t.Context(), want, vmSpec())
			if err != nil || !r.Held || len(h.held) != 1 || h.held[0].Kind != string(kind) {
				t.Fatalf("held = %v, %v", h.held, err)
			}
			if _, err = p.Create(t.Context(), want, vmSpec()); err != nil || len(s.machine.stated) != 1 || s.machine.stated[0].Kind != string(kind) {
				t.Fatalf("create = %v, %v", s.machine.stated, err)
			}
			if _, err = s.holding(h).FirstBoot(t.Context(), want.Session, want.Generation); !errors.Is(err, ErrOff) {
				t.Fatalf("unchecked first boot = %v", err)
			}
			if _, err = p.FirstBoot(t.Context(), want.Session, want.Generation); err != nil || s.machine.booted != 1 {
				t.Fatalf("first boot = %v, boots = %d", err, s.machine.booted)
			}
		})
	}
}

// A staged create holds its worker with no window, however long its stage
// takes, and opens the window only when the create is asked for: the
// statement the worker takes is of that window.
func TestAStagedCreateOpensItsWindowOnlyAtItsCreate(t *testing.T) {
	s, h := newSite(t), newHolds()
	r, err := s.holding(h).Select(t.Context(), wanted(), vmSpec())
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := SpecSum(vmSpec())
	if !r.Held || r.HoldID != holdX || r.Worker != workerX || !r.Request.IssuedAt.IsZero() || !r.Request.CreateBy.IsZero() {
		t.Fatalf("the held reservation is %+v", r)
	}
	if _, stated := r.Statement(); stated || len(h.held) != 1 || h.held[0].Spec != spec || h.held[0].CreateID != r.Request.CreateID || len(s.service.asked) != 0 || len(s.machine.calls) != 0 {
		t.Fatalf("a statement %v, holds %+v, %d selections and %d calls", stated, h.held, len(s.service.asked), len(s.machine.calls))
	}
	s.clock = start.Add(20 * time.Minute)
	if r.Expired(s.clock) {
		t.Fatal("a hold with no window expired")
	}
	if _, err = s.holding(h).Close("run-1", 1); err == nil || s.kept().Closed {
		t.Fatalf("Close of a hold with no window: %v", err)
	}
	reply, err := s.holding(h).Create(t.Context(), wanted(), vmSpec())
	if err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("Create = %v, %v", reply, err)
	}
	if len(h.opened) != 1 || len(s.machine.stated) != 1 || len(s.service.asked) != 0 {
		t.Fatalf("%d windows, %d statements and %d selections", len(h.opened), len(s.machine.stated), len(s.service.asked))
	}
	got, opened := s.machine.stated[0], h.opened[0]
	if !got.IssuedAt.Equal(s.clock) || !got.CreateBy.Equal(s.clock.Add(placementv1.Life)) || got.CreateID != r.Request.CreateID || got.Worker != workerX ||
		!opened.IssuedAt.Equal(s.clock) || !opened.CreateBy.Equal(s.clock.Add(placementv1.Life)) || opened.ID != holdX || opened.HoldRequest != h.held[0] {
		t.Fatalf("the statement is %+v and the window %+v", got, opened)
	}
}

// The window of a held create is stored before the service is first asked
// to open it: after a lost answer, a restart and a lost create, the same
// window is asked for and signed, and past it nothing more is sent.
func TestAHeldCreateHasOneWindowAtEveryAttempt(t *testing.T) {
	s, h := newSite(t), newHolds()
	h.lose = true
	if _, err := s.holding(h).Select(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrUnanswered) {
		t.Fatalf("Select with its answer lost: %v", err)
	}
	if _, err := s.holding(h).Select(t.Context(), wanted(), vmSpec()); err != nil || len(h.held) != 2 || h.held[0] != h.held[1] {
		t.Fatalf("Select again: %v, holds %+v", err, h.held)
	}
	s.clock = start.Add(5 * time.Minute)
	h.lose = true
	if _, err := s.holding(h).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrUnanswered) {
		t.Fatalf("Create with its window's answer lost: %v", err)
	}
	if kept := s.kept(); !kept.Request.IssuedAt.Equal(s.clock) || kept.Create.State != "" || len(s.machine.calls) != 0 {
		t.Fatalf("after the lost answer the reservation is %+v", kept)
	}
	s.clock = s.clock.Add(10 * time.Second)
	s.machine.lose = true
	if _, err := s.holding(h).Create(t.Context(), wanted(), vmSpec()); err == nil {
		t.Fatal("Create over a cut link was answered")
	}
	s.clock = s.clock.Add(10 * time.Second)
	if reply, err := s.holding(h).Create(t.Context(), wanted(), vmSpec()); err != nil || !reply.GetRepeat() {
		t.Fatalf("Create asked again = %v, %v", reply, err)
	}
	if len(h.opened) != 3 || h.opened[0].IssuedAt != h.opened[2].IssuedAt || h.opened[0].CreateBy != h.opened[2].CreateBy || h.opened[0].Hold != h.opened[2].Hold ||
		len(s.machine.stated) != 2 || s.machine.stated[0] != s.machine.stated[1] || !s.machine.stated[0].IssuedAt.Equal(start.Add(5*time.Minute)) {
		t.Fatalf("the windows are %+v and the statements %+v", h.opened, s.machine.stated)
	}

	late := newSite(t)
	if _, err := late.holding(h).Select(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	h.lose = true
	if _, err := late.holding(h).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrUnanswered) {
		t.Fatalf("Create with its window's answer lost: %v", err)
	}
	late.clock = start.Add(placementv1.Life + time.Second)
	opened := len(h.opened)
	if _, err := late.holding(h).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrExpired) || len(h.opened) != opened || !late.kept().Closed {
		t.Fatalf("Create past the stored window: %v, %d more windows", err, len(h.opened)-opened)
	}
}

// A hold that fails selects nothing and falls back to nothing: no
// selection with a window is asked for, no window is stored and nothing
// reaches a worker. A hold that names another worker than the one stored
// is refused.
func TestAFailedHoldSelectsNothing(t *testing.T) {
	s, h := newSite(t), newHolds()
	h.down = ErrUnavailable
	if _, err := s.holding(h).Select(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Select with no worker to hold: %v", err)
	}
	if _, err := s.holding(h).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrNoSelection) {
		t.Fatalf("Create of a held create with no worker held: %v", err)
	}
	if kept := s.kept(); !kept.Held || kept.Worker != "" || !kept.Request.IssuedAt.IsZero() || len(s.service.asked) != 0 || len(s.machine.calls) != 0 {
		t.Fatalf("the reservation is %+v after %d selections and %d calls", kept, len(s.service.asked), len(s.machine.calls))
	}
	if _, err := s.placer(teamA).Select(t.Context(), wanted(), vmSpec()); err == nil || len(s.service.asked) != 0 {
		t.Fatalf("Select of a held create by a placer that takes no holds: %v", err)
	}
	h.down = nil
	if _, err := s.holding(h).Select(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	h.worker = workerY
	if _, err := s.holding(h).Select(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrMoved) {
		t.Fatalf("Select answered with another worker: %v", err)
	}
	if _, err := s.holding(h).Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrMoved) || len(s.machine.calls) != 0 {
		t.Fatalf("Create with its window opened on another worker: %v", err)
	}
}

// A create asked for with no Select before it is selected with its window
// as it is without holds.
func TestADirectCreateTakesNoHold(t *testing.T) {
	s, h := newSite(t), newHolds()
	if reply, err := s.holding(h).Create(t.Context(), wanted(), vmSpec()); err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("Create = %v, %v", reply, err)
	}
	if kept := s.kept(); kept.Held || kept.HoldID != "" || !kept.Request.IssuedAt.Equal(start) || len(h.held) != 0 || len(h.opened) != 0 || len(s.service.asked) != 1 {
		t.Fatalf("the reservation is %+v after %d holds", kept, len(h.held))
	}
}

// A hold and its finalization go to their own paths as flat JSON, and
// are read back as the service answers them.
func TestTheServiceTakesHoldsAtTheirOwnPaths(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		paths, bodies = append(paths, r.URL.Path), append(bodies, body)
		if r.URL.Path == "/test/hold" {
			_ = json.NewEncoder(w).Encode(Hold{Worker: workerX, Under: placementv1.UnderOrder, Seq: 4, OrderRef: refX, ID: holdX})
			return
		}
		w.WriteHeader(http.StatusConflict)
	}))
	t.Cleanup(srv.Close)
	service, err := Service{client: srv.Client(), base: srv.URL}.Holding("/test/hold", "/test/finalize")
	if err != nil {
		t.Fatal(err)
	}
	held, err := service.Hold(t.Context(), HoldRequest{Session: "run-1", Generation: 1, CreateID: "create0000000001", Spec: refY})
	if err != nil || held.ID != holdX || held.Worker != workerX {
		t.Fatalf("Hold = %+v, %v", held, err)
	}
	if _, err = service.Finalize(t.Context(), FinalizeRequest{HoldRequest: HoldRequest{Session: "run-1"}, Hold: held}); !errors.Is(err, ErrConflict) {
		t.Fatalf("Finalize answered 409: %v", err)
	}
	if len(paths) != 2 || paths[0] != "/test/hold" || paths[1] != "/test/finalize" || bodies[0]["spec_sha256"] != refY || bodies[0]["issued_at"] != nil ||
		bodies[1]["hold_id"] != holdX || bodies[1]["worker"] != workerX || bodies[1]["session"] != "run-1" || bodies[1]["create_by"] == nil {
		t.Fatalf("the service took %v with %v", paths, bodies)
	}
	if _, err = service.Holding("hold", "/test/finalize"); err == nil {
		t.Fatal("a hold path that is no path was taken")
	}
}

// An abandoned create leaves for no worker, though the service still holds
// one for it, and one that left is not abandoned.
func TestAnAbandonedCreateNeverLeaves(t *testing.T) {
	s, h := newSite(t), newHolds()
	p := s.holding(h)
	if _, err := p.Select(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if r, err := p.Abandon(t.Context(), "run-1", 1); err != nil || !r.Closed || !s.kept().Closed {
			t.Fatalf("Abandon = %+v, %v; want it closed", r, err)
		}
	}
	if _, err := p.Create(t.Context(), wanted(), vmSpec()); !errors.Is(err, ErrExpired) || len(s.machine.calls) != 0 {
		t.Fatalf("the create of an abandoned reservation = %v, after %d calls", err, len(s.machine.calls))
	}

	s, h = newSite(t), newHolds()
	p = s.holding(h)
	if _, err := p.Select(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Create(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Abandon(t.Context(), "run-1", 1); !errors.Is(err, ErrUnsettled) || s.kept().Closed {
		t.Fatalf("Abandon of a create that left = %v", err)
	}
}

type editorHolds struct {
	*holds
	released []HoldRequest
}

func (h *editorHolds) releaseEditorHold(_ context.Context, r HoldRequest) error {
	h.released = append(h.released, r)
	return h.down
}

type genericHolds struct{ *holds }

func (genericHolds) Release(context.Context, HoldRequest) error { return nil }

func (s *site) editorPlacer(h Holder) (*Placer, Want) {
	p := s.placer(teamA)
	p.cfg.Holder = h
	p.cfg.check = func(context.Context, Reservation) error { return nil }
	p.cfg.Unused = func(context.Context, Scope, string, int64) error { return nil }
	w := wanted()
	row, _ := vmkind.Of(vmkind.Terminal)
	w.Kind, w.Session = vmkind.Terminal, row.NamePrefix+"0123456789abcdef0123456789abcdef"
	return p, w
}

func TestReleaseEditorHoldRetriesTheStoredRequest(t *testing.T) {
	for name, lost := range map[string]bool{"selected": false, "hold reply lost": true} {
		t.Run(name, func(t *testing.T) {
			s, h := newSite(t), &editorHolds{holds: newHolds()}
			p, w := s.editorPlacer(h)
			h.lose = lost
			_, err := p.Select(t.Context(), w, vmSpec())
			if len(h.held) != 1 || lost && !errors.Is(err, ErrUnanswered) || !lost && err != nil {
				t.Fatalf("Select = %v, holds = %v", err, h.held)
			}
			s.clock = w.EndBy.Add(time.Minute)
			s.store.failing = true
			if err = p.ReleaseEditorHold(t.Context(), w, vmSpec()); err == nil || len(h.released) != 0 {
				t.Fatalf("failed close = %v, releases = %v", err, h.released)
			}
			s.store.failing = false
			h.down = ErrUnanswered
			if err = p.ReleaseEditorHold(t.Context(), w, vmSpec()); !errors.Is(err, ErrUnanswered) {
				t.Fatalf("lost release reply = %v", err)
			}
			r, ok, err := p.Reservation(w.Session, w.Generation)
			if err != nil || !ok || !r.Closed || r.selected() == lost {
				t.Fatalf("after lost release reply = %+v, %v", r, err)
			}
			h.down = nil
			p, _ = s.editorPlacer(h)
			if err = p.ReleaseEditorHold(t.Context(), w, vmSpec()); err != nil {
				t.Fatal(err)
			}
			if len(h.released) != 2 || h.released[0] != h.held[0] || h.released[1] != h.held[0] ||
				len(h.held) != 1 || len(h.opened) != 0 || len(s.machine.calls) != 0 {
				t.Fatalf("holds = %v, releases = %v, windows = %d, calls = %d", h.held, h.released, len(h.opened), len(s.machine.calls))
			}
		})
	}
}

func TestReleaseEditorHoldRequiresExactUnopenedHold(t *testing.T) {
	s, h := newSite(t), &editorHolds{holds: newHolds()}
	p, w := s.editorPlacer(h)
	if err := p.ReleaseEditorHold(t.Context(), w, vmSpec()); err == nil || s.store.saves != 0 || len(h.released) != 0 {
		t.Fatalf("missing reservation = %v, saves = %d", err, s.store.saves)
	}
	later := w
	later.Generation++
	for _, other := range []Want{wanted(), later} {
		r, err := p.Select(t.Context(), other, vmSpec())
		if err != nil {
			t.Fatal(err)
		}
		if err = p.ReleaseEditorHold(t.Context(), other, vmSpec()); err == nil || s.store.kept[r.key()] != r || len(h.released) != 0 {
			t.Fatalf("release of %+v = %v, releases = %v", other, err, h.released)
		}
	}
	held, err := p.Select(t.Context(), w, vmSpec())
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Reservation){
		"not held": func(r *Reservation) { r.Held = false },
		"kind":     func(r *Reservation) { r.Request.Kind = string(vmkind.Assistant) },
		"class":    func(r *Reservation) { r.Request.Class += "-other" },
		"end":      func(r *Reservation) { r.Request.EndBy = signed.At(w.EndBy.Add(time.Minute)) },
		"spec":     func(r *Reservation) { r.Spec = refY },
		"partial":  func(r *Reservation) { r.Worker = "" },
		"hold id":  func(r *Reservation) { r.HoldID = "" },
		"scope":    func(r *Reservation) { r.Request.Epoch++ },
		"issued":   func(r *Reservation) { r.Request.IssuedAt = signed.At(start) },
		"window":   func(r *Reservation) { r.Request.CreateBy = signed.At(start.Add(placementv1.Life)) },
		"create":   func(r *Reservation) { r.Create.State = Sent },
		"boot":     func(r *Reservation) { r.Boot.State = Sent },
	} {
		t.Run(name, func(t *testing.T) {
			r := held
			change(&r)
			s.store.kept[held.key()] = r
			if releaseErr := p.ReleaseEditorHold(t.Context(), w, vmSpec()); releaseErr == nil || s.store.kept[held.key()] != r || len(h.released) != 0 {
				t.Fatalf("release = %v, stored = %+v, releases = %v", releaseErr, s.store.kept[held.key()], h.released)
			}
		})
	}
	s.store.kept[held.key()] = held
	p.cfg.Holder = genericHolds{h.holds}
	if _, err = p.Abandon(t.Context(), w.Session, w.Generation); err == nil || s.store.kept[held.key()] != held {
		t.Fatal("abandoned an editor without its placement request")
	}
	if err = p.ReleaseEditorHold(t.Context(), w, vmSpec()); err == nil {
		t.Fatal("generic release counted as editor release")
	}
}
