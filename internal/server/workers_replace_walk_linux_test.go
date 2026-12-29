//go:build linux

package server

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

func TestReplacementWalkFromALaterSource(t *testing.T) {
	c := newParkedCase(t)
	s, ctx := c.e.s, c.ctx
	src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: c.run, Generation: 4}
	want := map[int64]string{}
	for g := int64(5); g <= 8; g++ {
		if next, err := s.destination(ctx, src); err != nil || next != g {
			t.Fatalf("destination = %d, %v, want %d", next, err, g)
		}
		r, err := s.placer.Select(ctx, workerplacement.Want{Session: c.id, Generation: g, Class: "std", EndBy: time.Now().Add(time.Hour)}, c.specAt(g, "A=next"))
		if err != nil || r.Worker != "w1" || r.Request.CreateID == "" {
			t.Fatalf("selection at %d = %q, %v", g, r.Worker, err)
		}
		c.keep(t, r, func(r *workerplacement.Reservation) { r.Create.State = workerplacement.Sent })
		c.proof.lost = nil
		if next, err := s.destination(ctx, src); err == nil || next != 0 {
			t.Fatalf("pending generation %d gave %d, %v", g, next, err)
		}
		want[g] = r.Request.CreateID
		c.proof.lost = map[string]bool{"w1": true}
	}
	for range 2 {
		if next, err := s.destination(ctx, src); next != 0 || err == nil || !strings.Contains(err.Error(), "4 generations of session "+c.id+" after 4 were given up") {
			t.Fatalf("after four attempts got %d, %v", next, err)
		}
		if got, err := s.replacements().passed(c.id); err != nil || !maps.Equal(got, want) {
			t.Fatalf("passed = %v, %v, want %v", got, err, want)
		}
		c.proof.lost = nil
	}
}

func TestReplacementKeepsAnEarlierHold(t *testing.T) {
	c := newParkedCase(t)
	s := c.e.s
	r, _ := c.selected(t)
	c.keep(t, c.stored(t), func(r *workerplacement.Reservation) { r.Create.State = hostcall.StatusDone })
	if err := s.streams.Hold(c.ctx, c.run, 1, "w1", 2, r.Spec); err != nil {
		t.Fatal(err)
	}
	for g := int64(5); g <= 7; g++ {
		if err := s.unheld(c.ctx, c.run, g); err != nil {
			t.Fatal(err)
		}
	}
	s.routes.mu.Lock()
	defer s.routes.mu.Unlock()
	route := s.routes.routes[c.id]
	if route.Generation != 1 || route.Held == nil || route.Held.Generation != 2 {
		t.Fatalf("route = %+v, want source 1 holding 2", route)
	}
}
