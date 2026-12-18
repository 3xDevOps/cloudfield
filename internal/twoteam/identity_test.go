package twoteam

import (
	"crypto/ed25519"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
)

func (b *bench) deny(serial uint64, change func(*workercheck.DenyList)) string {
	d := workercheck.DenyList{Cell: cell, Serial: serial}
	change(&d)
	return checktest.Sign(b.identity, workercheck.KindDenyList, d)
}

var g1 = []ruleCase{
	{name: "expired", run: func(t *testing.T) {
		b := newBench(t)
		b.link(b.a)
		late := start.Add(24*time.Hour + workercheck.ClockSkew + time.Second)
		_, _, err := b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, late)
		refused(t, "a certificate past its end", err, workercheck.ErrExpired)
		_, _, err = b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, start.Add(-workercheck.ClockSkew-time.Second))
		refused(t, "a certificate before its start", err, workercheck.ErrNotYetValid)
		_, _, err = b.w.OpenLink(b.cert(b.a, func(c *workercheck.TeamCertificate) { c.NotAfter = start.Add(25 * time.Hour) }), b.a.hostKey, start)
		refused(t, "a certificate that lives 25 hours", err, workercheck.ErrDocument)
	}},
	{name: "self-signed", run: func(t *testing.T) {
		b := newBench(t)
		b.link(b.a)
		cert := workercheck.TeamCertificate{Cell: cell, Team: b.a.team.String(), Controller: b.a.name, HostKey: b.a.hostKey, Epoch: 7, IssuedAt: start, NotAfter: start.Add(time.Hour)}
		for who, key := range map[string]ed25519.PrivateKey{"the controller's own key": newKey(t), "the placement key": b.placement} {
			_, _, err := b.w.OpenLink(checktest.Sign(key, workercheck.KindTeamCertificate, cert), b.a.hostKey, start)
			refused(t, "a certificate signed by "+who, err, workercheck.ErrDocument)
		}
		_, _, err := b.w.OpenLink(checktest.Sign(b.identity, workercheck.KindServeOrder, cert), b.a.hostKey, start)
		refused(t, "a certificate signed as another kind", err, workercheck.ErrDocument)
		_, _, err = b.w.OpenLink(b.cert(b.a, nil), b.b.hostKey, start)
		refused(t, "a certificate shown with another host key", err, workercheck.ErrHostKey)
		_, _, err = b.w.OpenLink(b.cert(b.a, func(c *workercheck.TeamCertificate) { c.Cell = "cell-2" }), b.a.hostKey, start)
		refused(t, "a certificate of another cell", err, workercheck.ErrScope)
		_, _, err = b.w.OpenLink(b.cert(b.a, func(c *workercheck.TeamCertificate) { c.Team = "tcccccccccccc" }), b.a.hostKey, start)
		refused(t, "a certificate of a team this machine does not serve", err, workercheck.ErrNotServed)
		_, _, err = b.w.OpenLink(b.cert(b.a, func(c *workercheck.TeamCertificate) { c.Team = "" }), b.a.hostKey, start)
		refused(t, "a certificate with no team", err, workercheck.ErrDocument)
	}},
	{name: "denied", run: func(t *testing.T) {
		for what, change := range map[string]func(*workercheck.DenyList){
			"controller": func(d *workercheck.DenyList) { d.Controllers = []string{"ctl-a"} },
			"team":       func(d *workercheck.DenyList) { d.Teams = []string{"taaaaaaaaaaaa"} },
		} {
			b := newBench(t)
			if _, err := b.w.DenyList(workercheck.SourceFleet, b.deny(1, change)); err != nil {
				t.Fatal(err)
			}
			_, _, err := b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, start)
			refused(t, "a denied "+what, err, workercheck.ErrDenied)
			b.link(b.b)
		}
	}},
	{name: "stale-epoch", run: func(t *testing.T) {
		b := newBench(t)
		old := b.link(b.a)
		raised := b.a
		raised.epoch = 8
		_, cut, err := b.w.OpenLink(b.cert(raised, nil), raised.hostKey, start)
		if err != nil || len(cut) != 1 || cut[0] != old {
			t.Fatalf("a higher epoch: cut %v, %v; want the old link cut", cut, err)
		}
		_, err = b.w.List(old)
		refused(t, "a call on the link of the old epoch", err, workercheck.ErrLinkClosed)
		_, _, err = b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, start)
		refused(t, "a certificate below the highest epoch seen", err, workercheck.ErrStaleEpoch)
		b.restart()
		_, _, err = b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, start)
		refused(t, "the same after the agent restarts", err, workercheck.ErrStaleEpoch)
		b.link(raised)
	}},
	{name: "denial-cuts-a-live-link", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		cut, err := b.w.DenyList(workercheck.SourceFleet, b.deny(1, func(d *workercheck.DenyList) { d.Controllers = []string{"ctl-a"} }))
		if err != nil || len(cut) != 1 || cut[0] != la {
			t.Fatalf("deny list: cut %v, %v; want team A's link only", cut, err)
		}
		_, err = b.w.List(la)
		refused(t, "a call on the denied link", err, workercheck.ErrLinkClosed)
		_, err = b.w.Create(la, b.grant(b.a, "s1", nil), limits, start)
		refused(t, "a create on the denied link", err, workercheck.ErrLinkClosed)
		refused(t, "a destroy on the denied link", b.w.Destroy(la, "s1"), workercheck.ErrLinkClosed)
		if _, err = b.w.List(lb); err != nil {
			t.Errorf("team B's link after team A's denial: %v", err)
		}
		_, err = b.w.DenyList(workercheck.SourceFleet, b.deny(0, func(*workercheck.DenyList) {}))
		refused(t, "an older deny list", err, workercheck.ErrStale)
	}},
	{name: "fleet-link-down-live-link-stays", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		b.create(l, b.a, "s1")
		// No deny list and no order arrives: the fleet link is down. Two
		// days on the certificate is long expired, and the link still
		// serves a create granted then.
		later := start.Add(48 * time.Hour)
		grant := b.grant(b.a, "s2", func(g *workercheck.PlacementGrant) { g.IssuedAt, g.CreateBy = later, later.Add(time.Minute) })
		if _, err := b.w.Create(l, grant, limits, later); err != nil {
			t.Errorf("a create on the live link two days on: %v", err)
		}
		if !b.w.Current(l) {
			t.Error("the live link was closed with no deny list and no higher epoch")
		}
		// The fleet link is back: the list cuts it.
		cut, err := b.w.DenyList(workercheck.SourceFleet, b.deny(1, func(d *workercheck.DenyList) { d.Teams = []string{b.a.team.String()} }))
		if err != nil || len(cut) != 1 {
			t.Errorf("the deny list once the fleet link is back: cut %v, %v", cut, err)
		}
	}},
	{name: "fleet-link-down-expired-new-link-refused", run: func(t *testing.T) {
		b := newBench(t)
		b.link(b.a)
		_, _, err := b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, start.Add(48*time.Hour))
		refused(t, "a new link on the expired certificate", err, workercheck.ErrExpired)
	}},
}

var g2 = []ruleCase{
	{name: "no-grant", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		b.create(l, b.a, "s1")
		_, err := b.w.Create(l, "", limits, start)
		refused(t, "a create with no grant", err, workercheck.ErrDocument)
		forged := checktest.Sign(b.identity, workercheck.KindPlacementGrant, workercheck.PlacementGrant{ID: "x", Cell: cell, Worker: worker, Team: b.a.team.String(), Epoch: 7, Session: "s2", Generation: 1, Shape: limits, IssuedAt: start, CreateBy: start.Add(time.Minute)})
		_, err = b.w.Create(l, forged, limits, start)
		refused(t, "a grant signed by the identity key", err, workercheck.ErrDocument)
		if _, err := b.w.VM(l, "s2"); err == nil {
			t.Error("a refused create left a record")
		}
	}},
	{name: "other-machine", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		b.create(l, b.a, "s1")
		_, err := b.w.Create(l, b.grant(b.a, "s2", func(g *workercheck.PlacementGrant) { g.Worker = "w2" }), limits, start)
		refused(t, "a grant for another machine", err, workercheck.ErrScope)
		_, err = b.w.Create(l, b.grant(b.a, "s2", func(g *workercheck.PlacementGrant) { g.Cell = "cell-2" }), limits, start)
		refused(t, "a grant for another cell", err, workercheck.ErrScope)
	}},
	{name: "other-team", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		forB := b.grant(b.b, "s1", nil)
		_, err := b.w.Create(la, forB, limits, start)
		refused(t, "team B's grant on team A's link", err, workercheck.ErrOtherTeam)
		if made, okErr := b.w.Create(lb, forB, limits, start); okErr != nil || made.Repeat {
			t.Errorf("control: the same grant on team B's link: %v", okErr)
		}
		_, err = b.w.Create(la, b.grant(b.a, "s2", func(g *workercheck.PlacementGrant) { g.Epoch = 6 }), limits, start)
		refused(t, "a grant at another epoch", err, workercheck.ErrStaleEpoch)
	}},
	{name: "expired", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		grant := b.grant(b.a, "s1", nil)
		_, err := b.w.Create(l, grant, limits, start.Add(91*time.Second))
		refused(t, "a grant 91 s after it was issued", err, workercheck.ErrExpired)
		if _, err = b.w.Create(l, grant, limits, start.Add(90*time.Second)); err != nil {
			t.Errorf("control: the same grant at 90 s: %v", err)
		}
		_, err = b.w.Create(l, b.grant(b.a, "s2", func(g *workercheck.PlacementGrant) { g.CreateBy = start.Add(time.Hour) }), limits, start)
		refused(t, "a grant that lives an hour", err, workercheck.ErrDocument)
	}},
	{name: "replayed", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		grant := b.grant(b.a, "s1", nil)
		if made, err := b.w.Create(l, grant, limits, start); err != nil || made.Repeat {
			t.Fatalf("control: first use: %v", err)
		}
		made, err := b.w.Create(l, grant, limits, start)
		if err != nil || !made.Repeat {
			t.Errorf("the same grant again: repeat %v, %v; want a repeat that starts nothing", made.Repeat, err)
		}
		b.grants--
		_, err = b.w.Create(l, b.grant(b.a, "s9", nil), limits, start)
		refused(t, "the grant id again with another body", err, workercheck.ErrGrantUsed)
		_, err = b.w.Create(l, b.grant(b.a, "s1", nil), limits, start)
		refused(t, "a second grant for a generation that exists", err, workercheck.ErrGeneration)
		b.restart()
		l = b.link(b.a)
		b.grants = 0
		_, err = b.w.Create(l, b.grant(b.a, "s9", nil), limits, start)
		refused(t, "the used grant id after the agent restarts", err, workercheck.ErrGrantUsed)
		if list, _ := b.w.List(l); len(list) != 1 {
			t.Errorf("after the replays the team has %d VMs, want 1", len(list))
		}
	}},
	{name: "over-the-limits", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		for what, change := range map[string]func(*workercheck.Shape){
			"vcpus":  func(s *workercheck.Shape) { s.VCPUs = limits.VCPUs + 1 },
			"memory": func(s *workercheck.Shape) { s.MemoryBytes = limits.MemoryBytes + 1 },
			"disk":   func(s *workercheck.Shape) { s.DiskBytes = limits.DiskBytes + 1 },
			"zero":   func(s *workercheck.Shape) { s.VCPUs = 0 },
		} {
			_, err := b.w.Create(l, b.grant(b.a, "s1", func(g *workercheck.PlacementGrant) { change(&g.Shape) }), limits, start)
			refused(t, "a shape over the limits: "+what, err, workercheck.ErrOverLimits)
		}
		if _, err := b.w.Create(l, b.grant(b.a, "s1", func(g *workercheck.PlacementGrant) { g.Shape = limits }), limits, start); err != nil {
			t.Errorf("control: a shape exactly at the limits: %v", err)
		}
	}},
	{name: "another-workers-lease", pending: "placement leases are not built"},
}

var g3 = []ruleCase{
	{name: "other-teams-session-is-no-such-session", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		b.create(la, b.a, "s1")
		if rec, err := b.w.VM(la, "s1"); err != nil || rec.Team != b.a.team.String() {
			t.Fatalf("control: team A's call on its own session: %+v, %v", rec, err)
		}
		_, other := b.w.VM(lb, "s1")
		_, unknown := b.w.VM(lb, "never-made")
		if other != workercheck.ErrNoSuchSession || other != unknown {
			t.Errorf("another team's session answers %v, an unknown one %v; want the one answer %v", other, unknown, workercheck.ErrNoSuchSession)
		}
		if err := b.w.Destroy(lb, "s1"); err != workercheck.ErrNoSuchSession {
			t.Errorf("team B's destroy of team A's session: %v", err)
		}
		// A second controller that holds a certificate for team A does not
		// reach the first one's VM.
		twin := b.a
		twin.name = "ctl-a2"
		if _, err := b.w.VM(b.link(twin), "s1"); err != workercheck.ErrNoSuchSession {
			t.Errorf("another controller of the team: %v", err)
		}
		// Nor does team B's controller when it carries the name of team
		// A's.
		named := b.b
		named.name = b.a.name
		if _, err := b.w.VM(b.link(named), "s1"); err != workercheck.ErrNoSuchSession {
			t.Errorf("team B's controller under team A's controller name: %v", err)
		}
		if _, err := b.w.VM(la, "s1"); err != nil {
			t.Errorf("team A's session after the attempts: %v", err)
		}
	}},
	{name: "egress-call", pending: needsSessions},
	{name: "guest-stream", pending: needsSessions},
}

var g4 = []ruleCase{
	{name: "list-and-report-hold-only-own-team", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		b.create(la, b.a, "a1")
		b.create(lb, b.b, "b1")
		b.create(lb, b.b, "b2")
		list, err := b.w.List(la)
		if err != nil || len(list) != 1 || list[0].Session != "a1" {
			t.Errorf("team A's list: %+v, %v", list, err)
		}
		report, err := b.w.Report(la, false, &teamslice.Refused{Class: teamslice.ClassCPU})
		want := workercheck.Report{VMs: 1, Reason: teamslice.ClassCPU}
		if err != nil || report != want {
			t.Errorf("team A's report: %+v, %v; want %+v", report, err, want)
		}
		// The report has no field that could carry a machine figure.
		for i := range reflect.TypeFor[workercheck.Report]().NumField() {
			f := reflect.TypeFor[workercheck.Report]().Field(i)
			if !slices.Contains([]string{"VMs", "Fenced", "Room", "Reason"}, f.Name) {
				t.Errorf("the report gained the field %s", f.Name)
			}
		}
		if strings.ContainsAny((&teamslice.Refused{Class: teamslice.ClassMemory}).Error(), "0123456789") {
			t.Error("a refusal for room names a figure")
		}
	}},
	{name: "group-freeze-leaves-other-team", run: groupFreeze},
	{name: "malformed-call-does-not-stop-the-agent", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		valid := b.grant(b.a, "s1", nil)
		for _, token := range []string{"", ".", "a.b", "!!!!.????", valid[:len(valid)/2], valid + "x", strings.Repeat("A", 1<<20), valid + "." + valid, "\x00\xff." + valid} {
			if _, err := b.w.Create(la, token, limits, start); err == nil {
				t.Errorf("a malformed grant of %d bytes was taken", len(token))
			}
			if _, _, err := b.w.OpenLink(token, b.a.hostKey, start); err == nil {
				t.Errorf("a malformed certificate of %d bytes was taken", len(token))
			}
			if _, _, err := b.w.Order(workercheck.SourceFleet, token, start); err == nil {
				t.Errorf("a malformed order of %d bytes was taken", len(token))
			}
		}
		if _, err := b.w.VM(nil, "s1"); err == nil {
			t.Error("a call with no link was answered")
		}
		b.create(lb, b.b, "b1")
		b.create(la, b.a, "s1")
	}},
}

var g5 = []ruleCase{
	{name: "refused-on-a-controller-link", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		order := checktest.Sign(b.placement, workercheck.KindMachineOrder, workercheck.MachineOrder{
			ID: "o1", Cell: cell, Worker: worker, Order: workercheck.OrderRemoveTeam, Team: b.b.team.String(), IssuedAt: start, NotAfter: start.Add(time.Minute),
		})
		deny := b.deny(1, func(d *workercheck.DenyList) { d.Teams = []string{b.b.team.String()} })
		serve := b.serve(b.a.team, 9, 2)

		_, _, err := b.w.Order(workercheck.SourceController, order, start)
		refused(t, "a machine order on a controller link", err, workercheck.ErrNotFleetLink)
		_, err = b.w.DenyList(workercheck.SourceController, deny)
		refused(t, "a deny list on a controller link", err, workercheck.ErrNotFleetLink)
		_, err = b.w.ServeOrder(workercheck.SourceController, serve)
		refused(t, "a serve order on a controller link", err, workercheck.ErrNotFleetLink)
		if !b.w.Current(la) || !b.w.Current(lb) {
			t.Fatal("a refused order changed a link")
		}

		got, cut, err := b.w.Order(workercheck.SourceFleet, order, start)
		if err != nil || got.Order != workercheck.OrderRemoveTeam || len(cut) != 1 || cut[0] != lb {
			t.Fatalf("control: the same order on the fleet link: %+v, cut %v, %v", got, cut, err)
		}
		_, _, err = b.w.Order(workercheck.SourceFleet, order, start)
		refused(t, "the order a second time", err, workercheck.ErrGrantUsed)
		_, _, err = b.w.OpenLink(b.cert(b.b, nil), b.b.hostKey, start)
		refused(t, "the removed team's next link", err, workercheck.ErrNotServed)
		if !b.w.Current(la) {
			t.Error("removing team B closed team A's link")
		}
		other := checktest.Sign(b.identity, workercheck.KindMachineOrder, workercheck.MachineOrder{ID: "o2", Cell: cell, Worker: worker, Order: workercheck.OrderDrain, IssuedAt: start, NotAfter: start.Add(time.Minute)})
		_, _, err = b.w.Order(workercheck.SourceFleet, other, start)
		refused(t, "a machine order signed by the identity key", err, workercheck.ErrDocument)
	}},
}

var g6 = []ruleCase{
	{name: "one-session-id-two-teams", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		b.create(la, b.a, "same")
		b.create(lb, b.b, "same")
		ra, errA := b.w.VM(la, "same")
		rb, errB := b.w.VM(lb, "same")
		if errA != nil || errB != nil || ra.Team == rb.Team || ra.Grant == rb.Grant {
			t.Fatalf("two teams with one session id: %+v %v, %+v %v", ra, errA, rb, errB)
		}
		if err := b.w.Destroy(la, "same"); err != nil {
			t.Fatal(err)
		}
		if _, err := b.w.VM(lb, "same"); err != nil {
			t.Errorf("team B's session after team A destroyed its own of that id: %v", err)
		}
		// The slice and the folder. The VM's unit name is the runtime's and
		// is shown with sessions on a worker.
		for what, name := range map[string]func(c controller) (string, error){
			"slice":  func(c controller) (string, error) { return teamslice.Name(c.team) },
			"cgroup": func(c controller) (string, error) { return teamslice.Path("/sys/fs/cgroup", c.team) },
			"folder": func(c controller) (string, error) { return teamslice.Dir("/data", c.team) },
		} {
			na, errA := name(b.a)
			nb, errB := name(b.b)
			if errA != nil || errB != nil || na == nb || strings.HasPrefix(na, nb) || strings.HasPrefix(nb, na) {
				t.Errorf("%s: %q and %q (%v, %v) are not apart", what, na, nb, errA, errB)
			}
		}
	}},
}

var g10 = []ruleCase{
	{name: "misattributed-report", run: func(t *testing.T) {
		var placed workercheck.Placed
		placed.Place("s1", "w1")
		if !placed.From("w1", "s1") {
			t.Fatal("control: the report of the worker the session was placed on does not count")
		}
		for _, from := range []string{"w2", "", "W1"} {
			if placed.From(from, "s1") {
				t.Errorf("a report on s1 from %q counts", from)
			}
		}
		if placed.From("w1", "s2") {
			t.Error("a report on a session never placed counts")
		}
		placed.Forget("s1")
		if placed.From("w1", "s1") {
			t.Error("a report on a forgotten session counts")
		}
	}},
	{name: "hostile-packs-and-layers", pending: needsSessions},
	{name: "fuzzed-replies", pending: needsSessions},
}
