//go:build linux

package server

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/workerplacement"
)

// replacementCase is a session whose sandbox of generation 2 on worker-a
// is replaced by one of generation 3 on worker-b, prepared from the same
// layout, home and sockets with a new pack and environment.
type replacementCase struct {
	scope    workerplacement.Scope
	src      replacedSandbox
	dst      workerplacement.Reservation
	prepared vm.Prepared
}

func newReplacementCase(t *testing.T) replacementCase {
	t.Helper()
	scope := workerplacement.Scope{Operator: "example-operator", Cell: "cell-1", Team: "team-a", Controller: "controller-a", Epoch: 3}
	spec := func(pack, env string) *hostpb.HostSpec {
		return &hostpb.HostSpec{
			Image: "aether/standard:1", User: "1000:1000", Env: []string{env}, StateDisk: true, Cache: true,
			Checkouts: []*hostpb.CheckoutStage{{PackDigest: pack, Commit: "c1", Branch: "work", BaseBranch: "main", Target: "/work", Uid: 1000, Gid: 1000}},
			Home:      []*hostpb.HomeShare{{Target: "/home/dev"}},
		}
	}
	sum := func(s *hostpb.HostSpec) string {
		t.Helper()
		got, err := workerplacement.SpecSum(s)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	layout := func(s *hostpb.HostSpec) string {
		t.Helper()
		got, err := vm.Layout(s)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	reservation := func(worker string, generation int64, create, state string, s *hostpb.HostSpec) workerplacement.Reservation {
		return workerplacement.Reservation{
			Operator: scope.Operator, Worker: worker, Seq: 4, OrderRef: "ref", Spec: sum(s),
			Request: workerplacement.Request{Cell: scope.Cell, Team: scope.Team, Controller: scope.Controller, Session: packsRun, Generation: generation, CreateID: create},
			Create:  workerplacement.Call{ID: "c", Seq: 2, State: state},
		}
	}
	files := func() *home.Config {
		return &home.Config{UID: 1000, GID: 1000, Shares: []home.Share{{Source: "/data/homes/ada"}}}
	}
	old, next := spec("sha256:aa", "A=1"), spec("sha256:bb", "A=2")
	return replacementCase{
		scope: scope,
		src: replacedSandbox{
			Worker: "worker-a", Generation: 2, Reservation: reservation("worker-a", 2, "create-2", hostcall.StatusDone, old), Stored: true,
			Layout: layout(old), Files: files(), Ports: map[uint32]string{1025: "/data/coord.sock"},
		},
		dst:      reservation("worker-b", 3, "create-3", "", next),
		prepared: vm.Prepared{Spec: next, Files: files(), Ports: map[uint32]string{1025: "/data/coord.sock"}, Layout: layout(next)},
	}
}

// A prepared replacement is taken only for the exact source and
// destination records, with the source's layout, home and sockets. A new
// pack and environment change nothing of that; anything else does.
func TestAPreparedReplacementMatchesWhatItReplaces(t *testing.T) {
	t.Parallel()
	whole := newReplacementCase(t)
	if err := checkReplacement(whole.scope, packsRun, whole.src, whole.dst, whole.prepared); err != nil {
		t.Fatal(err)
	}
	respec := func(c *replacementCase, change func(*hostpb.HostSpec)) {
		next := proto.CloneOf(c.prepared.Spec)
		change(next)
		c.prepared.Spec = next
		c.prepared.Layout, _ = vm.Layout(next)
		c.dst.Spec, _ = workerplacement.SpecSum(next)
	}
	for name, change := range map[string]func(*replacementCase){
		"a source that is not stored":       func(c *replacementCase) { c.src.Stored = false },
		"a source never made":               func(c *replacementCase) { c.src.Reservation.Create.State = workerplacement.Sent },
		"a source on another worker":        func(c *replacementCase) { c.src.Worker = "worker-c" },
		"a source of another generation":    func(c *replacementCase) { c.src.Generation = 1 },
		"a source of another session":       func(c *replacementCase) { c.src.Reservation.Request.Session = "run-0000000002" },
		"a source of another controller":    func(c *replacementCase) { c.src.Reservation.Request.Controller = "controller-b" },
		"a source of another team":          func(c *replacementCase) { c.src.Reservation.Request.Team = "team-b" },
		"no source layout":                  func(c *replacementCase) { c.src.Layout = "" },
		"no destination worker":             func(c *replacementCase) { c.dst.Worker = "" },
		"the source's own worker":           func(c *replacementCase) { c.dst.Worker = "worker-a" },
		"a closed destination":              func(c *replacementCase) { c.dst.Closed = true },
		"a destination already sent":        func(c *replacementCase) { c.dst.Create.State = workerplacement.Sent },
		"a destination already made":        func(c *replacementCase) { c.dst.Create.State = hostcall.StatusDone },
		"the source's own generation":       func(c *replacementCase) { c.dst.Request.Generation = 2 },
		"an earlier generation":             func(c *replacementCase) { c.dst.Request.Generation = 1 },
		"the source's own create":           func(c *replacementCase) { c.dst.Request.CreateID = "create-2" },
		"no destination create":             func(c *replacementCase) { c.dst.Request.CreateID = "" },
		"a destination of another session":  func(c *replacementCase) { c.dst.Request.Session = "run-0000000002" },
		"a destination of another team":     func(c *replacementCase) { c.dst.Request.Team = "team-b" },
		"a destination of another cell":     func(c *replacementCase) { c.dst.Request.Cell = "cell-2" },
		"a destination of another operator": func(c *replacementCase) { c.dst.Operator = "other" },
		"a destination of another key":      func(c *replacementCase) { c.dst.Request.Controller = "controller-b" },
		"a destination for another spec":    func(c *replacementCase) { c.dst.Spec = "other" },
		"nothing prepared":                  func(c *replacementCase) { c.prepared.Spec = nil },
		"a layout the spec does not have":   func(c *replacementCase) { c.prepared.Layout = c.prepared.Layout[1:] + "0" },
		"another image":                     func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Image = "aether/other:1" }) },
		"another user":                      func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.User = "0:0" }) },
		"no state disk":                     func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.StateDisk = false }) },
		"no cache":                          func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Cache = false }) },
		"sudo":                              func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Sudo = true }) },
		"another checkout target":           func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Checkouts[0].Target = "/other" }) },
		"another checkout owner":            func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Checkouts[0].Uid = 0 }) },
		"another base commit":               func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Checkouts[0].Commit = "c2" }) },
		"another branch":                    func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Checkouts[0].Branch = "other" }) },
		"another home entry":                func(c *replacementCase) { respec(c, func(s *hostpb.HostSpec) { s.Home[0].Target = "/home/other" }) },
		"a home entry more": func(c *replacementCase) {
			respec(c, func(s *hostpb.HostSpec) { s.Home = append(s.Home, &hostpb.HomeShare{Target: "/x"}) })
		},
		"no home files":       func(c *replacementCase) { c.prepared.Files = nil },
		"another home source": func(c *replacementCase) { c.prepared.Files.Shares[0].Source = "/data/homes/eve" },
		"another home owner":  func(c *replacementCase) { c.prepared.Files.UID = 0 },
		"a home share more": func(c *replacementCase) {
			c.prepared.Files.Shares = append(c.prepared.Files.Shares, home.Share{Source: "/x"})
		},
		"another socket": func(c *replacementCase) { c.prepared.Ports[1025] = "/data/other.sock" },
		"another port":   func(c *replacementCase) { c.prepared.Ports = map[uint32]string{1026: "/data/coord.sock"} },
		"a socket more":  func(c *replacementCase) { c.prepared.Ports[1026] = "/data/more.sock" },
		"no sockets":     func(c *replacementCase) { c.prepared.Ports = nil },
	} {
		c := newReplacementCase(t)
		change(&c)
		if err := checkReplacement(c.scope, packsRun, c.src, c.dst, c.prepared); err == nil {
			t.Errorf("a replacement with %s was taken", name)
		}
	}
	// A later epoch of the same controller key still replaces its own.
	later := newReplacementCase(t)
	later.scope.Epoch = 9
	if err := checkReplacement(later.scope, packsRun, later.src, later.dst, later.prepared); err != nil {
		t.Fatalf("at a later epoch: %v", err)
	}
}
