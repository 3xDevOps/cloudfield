package fleetsession

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hosttunnel"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// walls is the slices and the taps of a machine, as a fence acts on them.
// It writes down each act with its team.
type walls struct {
	mu   sync.Mutex
	acts []string
}

func (w *walls) act(what string, key teamkey.Key) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.acts = append(w.acts, what+" "+key.String())
	return nil
}

func (w *walls) Freeze(_ context.Context, key teamkey.Key) error { return w.act("freeze", key) }
func (w *walls) Thaw(key teamkey.Key) error                      { return w.act("thaw", key) }
func (w *walls) BlockNew(key teamkey.Key) error                  { return w.act("block", key) }
func (w *walls) Cut(key teamkey.Key) error                       { return w.act("cut", key) }
func (w *walls) Restore(key teamkey.Key) error                   { return w.act("restore", key) }

func (w *walls) did() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.acts)
}

func fenced(t *testing.T, s *Sessions, times workercheck.FenceTimes) *walls {
	t.Helper()
	w := &walls{}
	f, err := workercheck.NewFence(times, w, w)
	if err != nil {
		t.Fatal(err)
	}
	s.BindFence(f)
	return w
}

func groupOf(t *testing.T, h *lot, ctx context.Context, action string) *hostpb.GroupReply {
	t.Helper()
	reply, err := h.service.Group(ctx, &hostpb.GroupRequest{Action: action})
	if err != nil {
		t.Fatalf("the group, asked to %s: %v", action, err)
	}
	return reply
}

// A team that is held at the machine's fence gets no operation on its VMs
// until its own controller thaws it, on a link the checks hold open.
// Another team's operations go on meanwhile, and another team's thaw
// lifts nothing of it.
func TestOnlyATeamsOwnControllerThawsItsVMs(t *testing.T) {
	h := newLot(t, true)
	_, before := h.on(teamA, testKey(22))
	if guard, err := h.s.Guard(before); err == nil || guard != nil {
		t.Fatalf("a machine with no fence gave a link the guard %v, %v", guard, err)
	}
	if err := h.s.Recover(t.Context()); err == nil {
		t.Fatal("a machine with no fence recovered its teams")
	}
	w := fenced(t, h.s, workercheck.DefaultFenceTimes)

	ctx, l := h.on(teamA, firstOfA)
	other, otherLink := h.on(teamB, onlyOfB)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	guard, err := h.s.Guard(l)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := h.s.Guard(otherLink)
	if err != nil {
		t.Fatal(err)
	}
	if guard.Link() == 0 || guard.Link() == theirs.Link() || guard.Unconfirmed() != "" {
		t.Errorf("two links' guards are numbered %d and %d", guard.Link(), theirs.Link())
	}
	if err = errors.Join(guard.Up(), guard.Answered()); err != nil {
		t.Fatalf("an open link's guard: %v", err)
	}
	if state := groupOf(t, h, ctx, "state"); state.GetFrozen() || state.GetFenced() {
		t.Fatalf("a team whose controller answers is fenced: %v", state)
	}

	// Only team A has a VM here: it alone is held.
	if err = h.s.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, want := w.did(), []string{"cut " + teamA, "freeze " + teamA}; !slices.Equal(got, want) {
		t.Fatalf("recovering acted on %v, want %v", got, want)
	}
	if state := groupOf(t, h, ctx, "state"); !state.GetFrozen() || !state.GetFenced() {
		t.Errorf("a held team reads as %v", state)
	}
	if state := groupOf(t, h, other, "state"); state.GetFrozen() || state.GetFenced() {
		t.Errorf("a team with nothing here reads as %v", state)
	}
	if _, err = h.service.FirstBoot(ctx, bootCall("op-boot", 3)); !linkwire.IsTeamHeld(err) {
		t.Errorf("a held team's first boot: %v", err)
	}
	if _, err = h.service.Call(ctx, &hostpb.CallRequest{OpId: "op-stop", RunId: "run-1", Generation: 1, Seq: 3, Op: "stop"}); !linkwire.IsTeamHeld(err) {
		t.Errorf("a held team's call on its VM: %v", err)
	}
	if _, _, err = h.service.Streams(teamkey.Key(teamA)).(hosttunnel.Router).OpenStream("run-1", 1, nil); err == nil || !strings.Contains(err.Error(), "held") {
		t.Errorf("a held team's VM opened a stream: %v", err)
	}
	if h.yard.did()[len(h.yard.did())-1] != "create "+teamA+"-run-1" {
		t.Errorf("a held team's VM was acted on: %v", h.yard.did())
	}
	if reply := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Errorf("another team's create while this one is held = %v", reply)
	}
	if _, err = h.service.Egress(ctx, &hostpb.EgressRequest{RunId: "run-1", Generation: 7}); status.Code(err) != codes.FailedPrecondition || linkwire.IsTeamHeld(err) {
		t.Errorf("another answer of the same code reads as a held team: %v", err)
	}

	// A heartbeat lifts no hold, and neither does another team's thaw.
	if err = guard.Answered(); err != nil {
		t.Fatal(err)
	}
	groupOf(t, h, other, "thaw")
	if state := groupOf(t, h, ctx, "state"); !state.GetFrozen() {
		t.Fatalf("a heartbeat or another team's thaw lifted the hold: %v", state)
	}
	if _, err = h.service.Group(ctx, &hostpb.GroupRequest{Action: "freeze"}); status.Code(err) != codes.Unimplemented {
		t.Errorf("a controller's freeze: %v", err)
	}

	if state := groupOf(t, h, ctx, "thaw"); state.GetFrozen() || state.GetFenced() {
		t.Fatalf("a team's own thaw left it as %v", state)
	}
	if got := w.did(); !slices.Equal(got[len(got)-2:], []string{"thaw " + teamA, "restore " + teamA}) {
		t.Errorf("the thaw acted on %v", got)
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Errorf("the first boot after the thaw = %v", reply)
	}

	h.s.CloseLink(l)
	if err = guard.Answered(); !errors.Is(err, workercheck.ErrLinkClosed) {
		t.Errorf("a heartbeat on a link that ended: %v", err)
	}
	if err = guard.Up(); !errors.Is(err, workercheck.ErrLinkClosed) {
		t.Errorf("a link that ended came up: %v", err)
	}
	if _, err = h.service.Group(ctx, &hostpb.GroupRequest{Action: "thaw"}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a thaw on a link that ended: %v", err)
	}
}

// A team whose controller answers nothing is frozen by the fence the
// session path keeps moving, and a team whose controller answers is not.
func TestASilentTeamIsFrozenWhileItsNeighbourRuns(t *testing.T) {
	h := newLot(t, true)
	w := fenced(t, h.s, workercheck.FenceTimes{BlockAfter: 800 * time.Millisecond, LinkGrace: 900 * time.Millisecond, PlannedGap: 900 * time.Millisecond, PlannedEvery: time.Hour})
	_, silent := h.on(teamA, firstOfA)
	_, answering := h.on(teamB, onlyOfB)
	guard, err := h.s.Guard(answering)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var moves atomic.Int32
	go func() {
		defer close(done)
		h.s.KeepFence(ctx, func() { moves.Add(1) })
	}()
	beat := time.NewTicker(50 * time.Millisecond)
	defer beat.Stop()
	deadline := time.After(10 * time.Second)
	for !slices.Contains(w.did(), "freeze "+silent.Team.String()) {
		select {
		case <-beat.C:
			if err = guard.Answered(); err != nil {
				t.Fatal(err)
			}
		case <-deadline:
			t.Fatalf("a silent team was not frozen: %v", w.did())
		}
	}
	cancel()
	<-done
	if moves.Load() == 0 {
		t.Error("the fence moved and its keeper was not told")
	}
	for _, act := range w.did() {
		if strings.HasSuffix(act, " "+teamB) {
			t.Errorf("the fence acted on a team whose controller answers: %s", act)
		}
	}
}
