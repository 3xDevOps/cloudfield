//go:build linux

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerlifecycle"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// controllerStops ends a replacement where the controller's process would
// end: nothing after that point runs, its own giving up included.
type controllerStops struct{}

// A session whose worker is lost is restored once on another worker, also
// when the controller stops between making the replacement and keeping
// its handover. What that controller stored is all the next one goes on:
// the session's row, the made create, the disks its worker kept and the
// held route. Nothing is selected, staged or made a second time, the
// stored state and checkout are the ones the destination was given, and
// asking again once the session moved changes nothing.
func TestALostWorkersSessionIsRestoredOnceAcrossAControllerStop(t *testing.T) {
	c := newParkedCase(t)
	ctx, s, run, id, proof := c.ctx, c.e.s, c.run, c.id, c.proof
	src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: run, Generation: 1}
	digest := func(data string) string {
		sum := sha256.Sum256([]byte(data))
		return hex.EncodeToString(sum[:])
	}
	route := func() workerRoute {
		s.routes.mu.Lock()
		defer s.routes.mu.Unlock()
		return s.routes.routes[id]
	}
	placed := func(when, worker string, generation int64) {
		t.Helper()
		p, placedErr := s.db.WorkerPlacement(ctx, run)
		if placedErr != nil || p.State != store.WorkerPlaced || p.Worker != worker || p.Generation != generation {
			t.Fatalf("%s the session is %+v, %v; want placed on %s at generation %d", when, p, placedErr, worker, generation)
		}
		newest, madeErr := s.db.WorkerGenerationMade(ctx, run)
		if madeErr != nil || newest != generation {
			t.Fatalf("%s the newest generation a worker made is %d, %v; want %d", when, newest, madeErr, generation)
		}
	}
	sandboxes := func(end *linkEnd) int {
		n := 0
		end.set(func(l *linkEnd) { n = len(l.made) })
		return n
	}

	placed("before the loss", "w0", 1)
	if _, reserved, reservedErr := s.placer.Reservation(id, 2); reservedErr != nil || reserved {
		t.Fatalf("before the loss generation 2 is reserved: %v, %v", reserved, reservedErr)
	}
	if on0, on1 := sandboxes(c.lost), sandboxes(c.taking); on0 != 1 || on1 != 0 {
		t.Fatalf("before the loss w0 made %d sandboxes and w1 %d; want 1 and 0", on0, on1)
	}

	// The controller stops once w1 made the sandbox and it is held in
	// place of the lost one, before the handover is kept.
	stops := 0
	confirm := s.replace.Confirm
	s.replace.Confirm = func(ctx context.Context, from, to WorkerCreate, lostAt time.Time) error {
		if stops == 0 && c.held() {
			stops++
			panic(controllerStops{})
		}
		return confirm(ctx, from, to, lostAt)
	}
	cutShort := func() (stopped bool) {
		defer func() {
			r := recover()
			if _, stopped = r.(controllerStops); !stopped && r != nil {
				panic(r)
			}
		}()
		_, _ = s.lifecycle.Replace(ctx, run)
		return false
	}
	proof.armed, proof.allow = true, 99
	if !cutShort() {
		t.Fatal("the replacement ran to its end; want it cut short once its destination was made and held")
	}

	// What stands is the session on w0, one sandbox made on w1 from the
	// stored disks, and the hold: no handover.
	placed("after the controller stopped", "w0", 1)
	if _, handedErr := s.db.RunHandover(ctx, run, 1); !errors.Is(handedErr, store.ErrNotFound) {
		t.Fatalf("a handover was recorded: %v", handedErr)
	}
	made := c.stored(t)
	if made.Worker != "w1" || made.Create.State != hostcall.StatusDone {
		t.Fatalf("the destination's reservation is %+v; want its create stored as made on w1", made)
	}
	calls, stages := c.taking.took()
	if calls != "create" || len(stages) != 1 {
		t.Fatalf("w1 took the calls %q and %d stages; want one stage and the create", calls, len(stages))
	}
	h := stages[0]
	if h.Op != linkwire.OpStage || h.Run != id || h.Generation != 2 || h.Create != made.Request.CreateID || h.Pack == nil ||
		h.State == nil || h.State.Size != int64(len(c.state)) || h.State.Digest != digest(c.state) ||
		h.Park == nil || h.Park.Size != int64(len(c.parked)) || h.Park.Digest != digest(c.parked) {
		t.Fatalf("the stage w1 took is %+v; want the stored state disk and parked checkout", h)
	}
	attempt, kept, err := s.replacements().load(id)
	if err != nil || !kept || !attempt.Staged || attempt.FromWorker != "w0" || attempt.FromGeneration != 1 ||
		attempt.ToWorker != "w1" || attempt.ToGeneration != 2 || attempt.CreateID != made.Request.CreateID {
		t.Fatalf("what is kept of the replacement is %+v, %v, %v; want its disks staged for that create", attempt, kept, err)
	}
	selections := c.e.site.selected.Load()

	// The next controller reads the routes as they were stored: the held
	// sandbox carries nothing until it is held again.
	routes := s.routes
	reopened, err := newWorkerStreams(c.e.dir, routes.dir, routes.homes, routes.reach, routes.placed, routes.reserved, routes.handed)
	if err != nil {
		t.Fatal(err)
	}
	stored := reopened.routes[id]
	if stored.Worker != "w0" || stored.Generation != 1 || stored.Held == nil || stored.Held.Worker != "w1" ||
		stored.Held.Generation != 2 || stored.Held.Served || !maps.Equal(stored.Sockets, c.ports) {
		t.Fatalf("the stored route is %+v with %+v; want w0's, with generation 2 on w1 held unserved", stored, stored.Held)
	}
	routes.mu.Lock()
	routes.route(id, stored)
	routes.mu.Unlock()

	// The same replacement, prepared anew, is finished on the sandbox
	// that exists.
	proof.armed = true
	restored, err := s.lifecycle.Replace(ctx, run)
	if err != nil {
		t.Fatalf("the replacement after the stop: %v", err)
	}
	if restored.Manifest != c.point.Manifest {
		t.Fatalf("the session was restored from %+v, not the stored point %+v", restored, c.point)
	}
	placed("after the replacement", "w1", 2)
	handover, err := s.db.RunHandover(ctx, run, 1)
	if err != nil || handover.FromMachine != "w0" || handover.ToMachine != "w1" || handover.ToGeneration != 2 ||
		!handover.LostAt.Equal(proof.lostAt) || handover.Point.Manifest != c.point.Manifest {
		t.Fatalf("the handover kept is %+v, %v", handover, err)
	}
	moved := route()
	if moved.Worker != "w1" || moved.Generation != 2 || moved.Spec != made.Spec || moved.Held != nil || moved.Stopped || !maps.Equal(moved.Sockets, c.ports) {
		t.Fatalf("after the handover the route is %+v with %+v; want w1's own", moved, moved.Held)
	}
	closesWithin(t, "the lost sandbox's stream after the handover", c.lostEnd)

	// Asked again, as by a caller that never saw the answer: the session
	// is not on a lost worker any more, the pair that was replaced is not
	// assembled again, and its streams are confirmed as they are.
	proof.armed = true
	if _, err = s.lifecycle.Replace(ctx, run); !errors.Is(err, workerlifecycle.ErrNotLost) {
		t.Fatalf("a second replacement = %v; want ErrNotLost", err)
	}
	if _, _, err = s.replacement(ctx, src, proof.lostAt); err == nil {
		t.Fatal("the replacement of the generation that left was assembled again")
	}
	if err = s.lifecycle.Route(ctx, run); err != nil {
		t.Fatalf("Route after the handover: %v", err)
	}
	if again := route(); !reflect.DeepEqual(again, moved) {
		t.Fatalf("asking again changed the route to %+v", again)
	}
	placed("asked again", "w1", 2)

	// One selection, one stage, one create and one sandbox on w1 in all,
	// under the create that was reserved first, and no later generation.
	if now := c.stored(t); now.Request.CreateID != made.Request.CreateID || now.Worker != "w1" || now.Create.State != hostcall.StatusDone {
		t.Fatalf("the destination's reservation is now %+v; want the same made create on w1", now)
	}
	if _, reserved, reservedErr := s.placer.Reservation(id, 3); reservedErr != nil || reserved {
		t.Fatalf("generation 3 is reserved: %v, %v", reserved, reservedErr)
	}
	if asked := c.e.site.selected.Load(); asked != selections {
		t.Fatalf("the selection service was asked %d more times after the stop", asked-selections)
	}
	calls, stages = c.taking.took()
	if calls != "create" || len(stages) != 1 || len(c.taking.refusals()) != 0 || sandboxes(c.taking) != 1 {
		t.Fatalf("w1 took the calls %q, %d stages and %d refused ones and made %d sandboxes in all; want nothing after the stop",
			calls, len(stages), len(c.taking.refusals()), sandboxes(c.taking))
	}

	// The point the session was restored from is still stored whole.
	if err = s.recovery.CheckState(ctx, c.point); err != nil {
		t.Fatalf("the stored point after the replacement: %v", err)
	}

	// Only its later boot starts the sandbox, on w1, and the worker that
	// was lost reaches nothing of the session and was sent nothing.
	if err = c.call("boot", 2, nil); err != nil {
		t.Fatalf("the boot of the sandbox that took over: %v", err)
	}
	if calls, _ = c.taking.took(); calls != "create boot" {
		t.Fatalf("w1 took the calls %q; want the one create, then the boot", calls)
	}
	if _, got := streamTo(t, c.taking.client, id, 2, 1025); got != "coord:hello" {
		t.Fatalf("the sandbox that took over reached %q on its socket", got)
	}
	for _, generation := range []int64{1, 2} {
		if _, _, openErr := c.lost.client.OpenChannel(hostproto.ChannelStream, streamTarget(t, id, generation, 1025)); openErr == nil {
			t.Fatalf("the lost worker opened a stream of generation %d after the handover", generation)
		}
	}
	if calls, stages = c.lost.took(); calls != "create boot" || len(stages) != 1 {
		t.Fatalf("the lost worker was sent the calls %q and %d stages in all", calls, len(stages))
	}
}
