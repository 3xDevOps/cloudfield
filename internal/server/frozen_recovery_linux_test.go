package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestFrozenDestination(t *testing.T) {
	scope := workerplacement.Scope{Operator: "operator", Cell: "cell", Team: "team", Controller: "controller", Epoch: 4}
	image := strings.Repeat("1", 64)
	src := workerplacement.Reservation{Worker: "worker-one", ImageDigest: image,
		Request: workerplacement.Request{Session: "run", CreateID: "first-create", Generation: 2}}
	dst := workerplacement.Reservation{Revision: 2, Operator: scope.Operator, Held: true, HoldID: strings.Repeat("2", 64),
		Worker: "worker-two", Seq: 4, Spec: strings.Repeat("3", 64), OrderRef: strings.Repeat("4", 64), ImageDigest: image,
		Request: workerplacement.Request{Version: placementv1.Version, Cell: scope.Cell, Team: scope.Team, Controller: scope.Controller, Epoch: scope.Epoch,
			Session: "run", Generation: 3, Kind: "session", CreateID: "second-create", EndBy: signed.At(time.Now().Add(time.Hour))},
		Admit: 1, Create: workerplacement.Call{Seq: 2, ID: "create"}, Boot: workerplacement.Call{Seq: 3, ID: "boot"}}
	replay := FrozenReplay{Prior: src, Next: dst, Pin: draft.Request{Session: "run"}, Publication: draft.Result{Digest: image}}
	live := dst
	read := func(_ context.Context, session string, generation int64) (workerplacement.Scope, workerplacement.Reservation, error) {
		if session != "run" || generation != 3 {
			t.Fatal("looked up a different destination")
		}
		return scope, live, nil
	}
	if got, err := replay.destination(t.Context(), read); err != nil || got != scope {
		t.Fatalf("staging destination: %v, %v", got, err)
	}
	for name, change := range map[string]func(*workerplacement.Reservation){
		"worker":        func(d *workerplacement.Reservation) { d.Worker = src.Worker },
		"team":          func(d *workerplacement.Reservation) { d.Request.Team = "other" },
		"controller":    func(d *workerplacement.Reservation) { d.Request.Controller = "other" },
		"epoch":         func(d *workerplacement.Reservation) { d.Request.Epoch-- },
		"generation":    func(d *workerplacement.Reservation) { d.Request.Generation-- },
		"image":         func(d *workerplacement.Reservation) { d.ImageDigest = strings.Repeat("5", 64) },
		"reused create": func(d *workerplacement.Reservation) { d.Request.CreateID = src.Request.CreateID },
		"sent":          func(d *workerplacement.Reservation) { d.Create.State = workerplacement.Sent },
		"closed":        func(d *workerplacement.Reservation) { d.Closed = true },
		"expired":       func(d *workerplacement.Reservation) { d.Request.EndBy = signed.At(time.Now().Add(-time.Minute)) },
		"opened":        func(d *workerplacement.Reservation) { d.Request.IssuedAt = signed.At(time.Now()) },
		"hold":          func(d *workerplacement.Reservation) { d.HoldID = "" },
		"order":         func(d *workerplacement.Reservation) { d.OrderRef = "" },
		"boot":          func(d *workerplacement.Reservation) { d.Boot.ID = d.Create.ID },
	} {
		bad := replay
		change(&bad.Next)
		live = bad.Next
		if _, err := bad.destination(t.Context(), read); err == nil {
			t.Fatalf("accepted %s", name)
		}
	}
	live = dst
	live.Revision++
	if _, err := replay.destination(t.Context(), read); err == nil {
		t.Fatal("staged under a changed reservation")
	}
}
