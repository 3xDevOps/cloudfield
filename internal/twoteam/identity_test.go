package twoteam

import (
	"context"
	"crypto/ed25519"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	limitsv1 "github.com/3xDevOps/cloudfield/wire/limits/v1"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

func (b *bench) deny(serial uint64, change func(*workercheck.DenyList)) string {
	d := workercheck.DenyList{Version: 1, Operator: operatorName, CellID: cell, Seq: serial, IssuedAt: signed.At(start)}
	change(&d)
	return checktest.Sign(b.identity, signed.DenyList, d)
}

var g1 = []ruleCase{
	{name: "expired", run: func(t *testing.T) {
		b := newBench(t)
		b.link(b.a)
		late := start.Add(24*time.Hour + signed.ClockTolerance + time.Second)
		_, _, err := b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, late)
		refused(t, "a certificate past its end", err, workercheck.ErrExpired)
		_, _, err = b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, start.Add(-signed.ClockTolerance-time.Second))
		refused(t, "a certificate before its start", err, workercheck.ErrNotYetValid)
		_, _, err = b.w.OpenLink(b.cert(b.a, func(c *workercheck.TeamCertificate) { c.NotAfter = signed.At(start.Add(25 * time.Hour)) }), b.a.hostKey, start)
		refused(t, "a certificate that lives 25 hours", err, workercheck.ErrDocument)
	}},
	{name: "self-signed", run: func(t *testing.T) {
		b := newBench(t)
		b.link(b.a)
		cert := workercheck.TeamCertificate{
			Version: 1, Operator: operatorName, CellID: cell, TeamID: b.a.team.String(), Epoch: 7, PublicKey: b.a.name,
			IssuedAt: signed.At(start), NotAfter: signed.At(start.Add(time.Hour)),
		}
		for who, key := range map[string]ed25519.PrivateKey{"the controller's own key": newKey(t), "the placement key": b.placement} {
			_, _, err := b.w.OpenLink(checktest.Sign(key, signed.TeamCertificate, cert), b.a.hostKey, start)
			refused(t, "a certificate signed by "+who, err, workercheck.ErrDocument)
		}
		_, _, err := b.w.OpenLink(checktest.Sign(b.identity, signed.ServeOrder, cert), b.a.hostKey, start)
		refused(t, "a certificate signed as another kind", err, workercheck.ErrDocument)
		_, _, err = b.w.OpenLink(b.cert(b.a, nil), b.b.hostKey, start)
		refused(t, "a certificate shown with another host key", err, workercheck.ErrHostKey)
		_, _, err = b.w.OpenLink(b.cert(b.a, func(c *workercheck.TeamCertificate) { c.CellID = "cell-2" }), b.a.hostKey, start)
		refused(t, "a certificate of another cell", err, workercheck.ErrScope)
		_, _, err = b.w.OpenLink(b.cert(b.a, func(c *workercheck.TeamCertificate) { c.TeamID = "tcccccccccccc" }), b.a.hostKey, start)
		refused(t, "a certificate of a team this machine does not serve", err, workercheck.ErrNotServed)
		_, _, err = b.w.OpenLink(b.cert(b.a, func(c *workercheck.TeamCertificate) { c.TeamID = "" }), b.a.hostKey, start)
		refused(t, "a certificate with no team", err, workercheck.ErrDocument)
		_, _, err = b.w.OpenLink(b.cert(b.a, func(c *workercheck.TeamCertificate) { c.Operator = "another" }), b.a.hostKey, start)
		refused(t, "a certificate of another operator", err, workercheck.ErrScope)
		_, _, err = b.w.OpenLink(b.cert(b.a, func(c *workercheck.TeamCertificate) { c.PublicKey = "not a key" }), b.a.hostKey, start)
		refused(t, "a certificate with no key", err, workercheck.ErrDocument)
	}},
	{name: "denied", run: func(t *testing.T) {
		for what, change := range map[string]func(*bench, *workercheck.DenyList){
			"controller": func(b *bench, d *workercheck.DenyList) { d.Controllers = []string{b.a.name} },
			"team":       func(b *bench, d *workercheck.DenyList) { d.Teams = []string{b.a.team.String()} },
			"machine":    func(_ *bench, d *workercheck.DenyList) { d.Workers = []string{worker} },
		} {
			b := newBench(t)
			if err := b.denied(b.deny(1, func(d *workercheck.DenyList) { change(b, d) })); err != nil {
				t.Fatal(err)
			}
			if what == "machine" {
				_, _, err := b.w.OpenLink(b.cert(b.b, nil), b.b.hostKey, start)
				refused(t, "a link to a denied machine", err, workercheck.ErrDenied)
				continue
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
		at8 := b.link(raised)
		// A serve order at a higher epoch closes the link below it, and
		// its connection is ended before the order is acknowledged.
		if err = b.assign(b.serve(b.a.team, 9, 2)); err != nil || b.w.Current(at8) || !slices.Contains(b.closed, at8) {
			t.Errorf("a serve order at epoch 9: %v; the link at 8 is live %v, closed %v", err, b.w.Current(at8), b.closed)
		}
	}},
	{name: "denial-cuts-a-live-link", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		first := b.deny(1, func(d *workercheck.DenyList) { d.Controllers = []string{b.a.name} })
		apply := func(operatorName, cellID string, kind signed.Kind, keys ...ed25519.PrivateKey) error {
			return b.w.ApplyDenyList(context.Background(), operatorName, cellID, string(kind), first, public(keys...)(start), start)
		}
		refused(t, "the list handed over for another cell", apply(operatorName, "cell-b", signed.DenyList, b.identity), workercheck.ErrScope)
		refused(t, "the list handed over for another operator", apply("another", cell, signed.DenyList, b.identity), workercheck.ErrScope)
		refused(t, "the list handed over as a serve order", apply(operatorName, cell, signed.ServeOrder, b.identity), workercheck.ErrDocument)
		refused(t, "the list with the placement and limits keys", apply(operatorName, cell, signed.DenyList, b.placement, b.limits), workercheck.ErrDocument)
		refused(t, "a list of another cell", b.denied(b.deny(1, func(d *workercheck.DenyList) { d.CellID = "cell-b" })), workercheck.ErrScope)
		refused(t, "a list issued a minute on", b.denied(b.deny(1, func(d *workercheck.DenyList) { d.IssuedAt = signed.At(start.Add(time.Minute)) })), workercheck.ErrNotYetValid)
		// Nowhere to store it: nothing is acknowledged and nothing closes.
		b.store.fail = true
		if err := b.denied(first); err == nil {
			t.Fatal("a deny list was taken with nowhere to store it")
		}
		b.store.fail = false
		if !b.w.Current(la) || len(b.closed) != 0 {
			t.Fatal("a deny list that was refused or not stored closed a link")
		}
		if err := b.denied(first); err != nil || len(b.closed) != 1 || b.closed[0] != la {
			t.Fatalf("deny list: closed %v, %v; want team A's link only, before the list is acknowledged", b.closed, err)
		}
		_, err := b.w.List(la)
		refused(t, "a call on the denied link", err, workercheck.ErrLinkClosed)
		_, err = b.w.Create(la, b.grant(b.a, "s1", nil), req("s1"), start)
		refused(t, "a create on the denied link", err, workercheck.ErrLinkClosed)
		refused(t, "a destroy on the denied link", b.w.Destroy(la, "s1", 1), workercheck.ErrLinkClosed)
		if _, err = b.w.List(lb); err != nil {
			t.Errorf("team B's link after team A's denial: %v", err)
		}
		refused(t, "a deny list numbered 0", b.denied(b.deny(0, func(*workercheck.DenyList) {})), workercheck.ErrDocument)
		if err = b.denied(b.deny(2, func(d *workercheck.DenyList) { d.Controllers = []string{b.a.name} })); err != nil {
			t.Fatal(err)
		}
		refused(t, "an older deny list", b.denied(first), workercheck.ErrStale)
		refused(t, "another list under the number held", b.denied(b.deny(2, func(d *workercheck.DenyList) { d.Teams = []string{b.b.team.String()} })), workercheck.ErrConflict)
		if !b.w.Current(lb) {
			t.Error("a refused list closed team B's link")
		}

		// The agent restarts: the list holds before anything arrives, and
		// the same list again is taken and changes nothing.
		b.restart()
		_, _, err = b.w.OpenLink(b.cert(b.a, nil), b.a.hostKey, start)
		refused(t, "the denied controller after the agent restarts", err, workercheck.ErrDenied)
		lb = b.link(b.b)
		before := b.store.state
		if err = b.denied(b.deny(2, func(d *workercheck.DenyList) { d.Controllers = []string{b.a.name} })); err != nil || !reflect.DeepEqual(before, b.store.state) || !b.w.Current(lb) {
			t.Errorf("the list held, sent again after the restart: %v", err)
		}
		refused(t, "the older list after the restart", b.denied(first), workercheck.ErrStale)
	}},
	{name: "fleet-link-down-live-link-stays", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		b.create(l, b.a, "s1")
		// No deny list and no order arrives: the fleet link is down. Two
		// days on the certificate is long expired, and the link still
		// serves a create granted then.
		later := start.Add(48 * time.Hour)
		grant := b.grant(b.a, "s2", func(g *placementv1.Grant) {
			g.IssuedAt, g.CreateBy, g.EndBy = signed.At(later), signed.At(later.Add(time.Minute)), signed.At(later.Add(2*time.Hour))
		})
		ask := req("s2")
		ask.EndsAt = later.Add(time.Hour)
		if _, err := b.w.Create(l, grant, ask, later); err != nil {
			t.Errorf("a create on the live link two days on: %v", err)
		}
		if !b.w.Current(l) {
			t.Error("the live link was closed with no deny list and no higher epoch")
		}
		// The fleet link is back: the list cuts it.
		if err := b.denied(b.deny(1, func(d *workercheck.DenyList) { d.Teams = []string{b.a.team.String()} })); err != nil || !slices.Contains(b.closed, l) {
			t.Errorf("the deny list once the fleet link is back: closed %v, %v", b.closed, err)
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
		_, err := b.w.Create(l, "", req("s2"), start)
		refused(t, "a create with no grant", err, workercheck.ErrDocument)
		_, err = b.w.Create(l, b.grantBy(b.identity, b.a, "s2", nil), req("s2"), start)
		refused(t, "a grant signed by the identity key", err, workercheck.ErrDocument)
		_, err = b.w.Create(l, b.grantBy(b.a.key, b.a, "s2", nil), req("s2"), start)
		refused(t, "a grant signed by the controller", err, workercheck.ErrDocument)
		_, err = b.w.Create(l, b.grant(b.a, "s2", func(g *placementv1.Grant) { g.KeyID = "0000000000000000" }), req("s2"), start)
		refused(t, "a grant that names another key", err, workercheck.ErrDocument)
		if _, err := b.w.VM(l, "s2"); err == nil {
			t.Error("a refused create left a record")
		}
	}},
	{name: "other-machine", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		b.create(l, b.a, "s1")
		_, err := b.w.Create(l, b.grant(b.a, "s2", func(g *placementv1.Grant) { g.Worker = "w2" }), req("s2"), start)
		refusedFor(t, "a grant for another machine", err, "another machine")
		_, err = b.w.Create(l, b.grant(b.a, "s2", func(g *placementv1.Grant) { g.Cell = "cell-2" }), req("s2"), start)
		refusedFor(t, "a grant for another cell", err, "another cell")
	}},
	{name: "other-team", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		forB := b.grant(b.b, "s1", nil)
		_, err := b.w.Create(la, forB, req("s1"), start)
		refusedFor(t, "team B's grant on team A's link", err, "another team")
		if made, okErr := b.w.Create(lb, forB, req("s1"), start); okErr != nil || made.Repeat {
			t.Errorf("control: the same grant on team B's link: %v", okErr)
		}
		_, err = b.w.Create(la, b.grant(b.a, "s2", func(g *placementv1.Grant) { g.Controller = "ctl-a2" }), req("s2"), start)
		refusedFor(t, "a grant issued to another controller of the team", err, "another controller")
		for _, epoch := range []int64{6, 8} {
			_, err = b.w.Create(la, b.grant(b.a, "s2", func(g *placementv1.Grant) { g.Epoch = epoch }), req("s2"), start)
			refused(t, "a grant at another epoch than the link's", err, workercheck.ErrStaleEpoch)
		}
	}},
	{name: "request-beyond-the-grant", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		for what, c := range map[string]struct {
			change func(*workercheck.Request)
			why    string
		}{
			"another session": {func(r *workercheck.Request) { r.Session = "s2" }, "something else"},
			"another kind":    {func(r *workercheck.Request) { r.Kind = "builder" }, "something else"},
			"another class":   {func(r *workercheck.Request) { r.Class = "big" }, "something else"},
			"more CPU":        {func(r *workercheck.Request) { r.Shape.CPUMillis = 4001 }, "over the grant's"},
			"more memory":     {func(r *workercheck.Request) { r.Shape.MemoryBytes = 8*gib + 1 }, "over the grant's"},
			"a later end":     {func(r *workercheck.Request) { r.EndsAt = start.Add(2*time.Hour + time.Second) }, "outlive"},
			"no end":          {func(r *workercheck.Request) { r.EndsAt = time.Time{} }, "outlive"},
		} {
			ask := req("s1")
			c.change(&ask)
			_, err := b.w.Create(l, b.grant(b.a, "s1", nil), ask, start)
			refusedFor(t, "a create that asks for "+what, err, c.why)
		}
		ask := req("s1")
		ask.Shape, ask.EndsAt = workercheck.Shape{CPUMillis: 4000, MemoryBytes: 8 * gib}, start.Add(2*time.Hour)
		if _, err := b.w.Create(l, b.grant(b.a, "s1", nil), ask, start); err != nil {
			t.Errorf("control: a create for exactly what was granted: %v", err)
		}
	}},
	{name: "expired", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		grant := b.grant(b.a, "s1", nil)
		_, err := b.w.Create(l, grant, req("s1"), start.Add(91*time.Second))
		refusedFor(t, "a grant 91 s after it was issued", err, "expired")
		_, err = b.w.Create(l, grant, req("s1"), start.Add(-31*time.Second))
		refusedFor(t, "a grant 31 s before it was issued", err, "not yet valid")
		if _, err = b.w.Create(l, grant, req("s1"), start.Add(90*time.Second)); err != nil {
			t.Errorf("control: the same grant at 90 s: %v", err)
		}
		_, err = b.w.Create(l, b.grant(b.a, "s2", func(g *placementv1.Grant) { g.CreateBy = signed.At(start.Add(time.Hour)) }), req("s2"), start)
		refused(t, "a grant that lives an hour", err, workercheck.ErrDocument)
	}},
	{name: "replayed", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		id := func(g *placementv1.Grant) { g.GrantID = "firstgrant000001" }
		grant := b.grant(b.a, "s1", id)
		if made, err := b.w.Create(l, grant, req("s1"), start); err != nil || made.Repeat {
			t.Fatalf("control: first use: %v", err)
		}
		made, err := b.w.Create(l, grant, req("s1"), start)
		if err != nil || !made.Repeat {
			t.Errorf("the same grant again: repeat %v, %v; want a repeat that starts nothing", made.Repeat, err)
		}
		smaller := req("s1")
		smaller.Shape.CPUMillis = 1000
		if _, err = b.w.Create(l, grant, smaller, start); err == nil {
			t.Error("the same grant again with another request was taken")
		}
		_, err = b.w.Create(l, b.grant(b.a, "s9", id), req("s9"), start)
		refused(t, "the grant id again with another body", err, workercheck.ErrGrantUsed)
		_, err = b.w.Create(l, b.grant(b.a, "s1", nil), req("s1"), start)
		refusedFor(t, "a second grant for a generation that exists", err, "generation 1 is below 2")
		b.restart()
		l = b.link(b.a)
		_, err = b.w.Create(l, b.grant(b.a, "s9", id), req("s9"), start)
		refused(t, "the used grant id after the agent restarts", err, workercheck.ErrGrantUsed)
		_, err = b.w.Create(l, b.grant(b.a, "s1", nil), req("s1"), start)
		refusedFor(t, "the generation that exists, after the agent restarts", err, "generation 1 is below 2")
		if _, err = b.w.Create(l, b.grant(b.a, "s1", func(g *placementv1.Grant) { g.Generation = 2 }), req("s1"), start); err != nil {
			t.Errorf("control: a grant for the next generation: %v", err)
		}
		if list, _ := b.w.List(l); len(list) != 1 || list[0].Generation != 2 {
			t.Errorf("after the replays the team has %+v, want one VM at generation 2", list)
		}
	}},
	{name: "over-the-limits", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		for what, change := range map[string]func(*workercheck.Shape){
			"cpu":    func(s *workercheck.Shape) { s.CPUMillis = limits.CPUMillis + 1 },
			"memory": func(s *workercheck.Shape) { s.MemoryBytes = limits.MemoryBytes + 1 },
		} {
			_, err := b.w.Create(l, b.grant(b.a, "s1", func(g *placementv1.Grant) { change(&g.Shape) }), req("s1"), start)
			refused(t, "a granted shape over the limits: "+what, err, workercheck.ErrOverLimits)
		}
		_, err := b.w.Create(l, b.grant(b.a, "s1", func(g *placementv1.Grant) { g.Shape.CPUMillis = 0 }), req("s1"), start)
		refused(t, "a grant with no CPU ceiling", err, workercheck.ErrDocument)
		if _, err := b.w.Create(l, b.grant(b.a, "s1", func(g *placementv1.Grant) { g.Shape = limits }), req("s1"), start); err != nil {
			t.Errorf("control: a shape exactly at the limits: %v", err)
		}
	}},
	{name: "one-grant-id-two-teams", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		same := func(g *placementv1.Grant) { g.GrantID = "sameidsameid0001" }
		if _, err := b.w.Create(lb, b.grant(b.b, "s1", same), req("s1"), start); err != nil {
			t.Fatalf("control: team B's grant: %v", err)
		}
		if made, err := b.w.Create(la, b.grant(b.a, "s1", same), req("s1"), start); err != nil || made.Repeat {
			t.Errorf("team A's grant under an id team B used: repeat %v, %v", made.Repeat, err)
		}
		_, err := b.w.Create(la, b.grant(b.a, "s2", same), req("s2"), start)
		refused(t, "control: team A's own second use of the id", err, workercheck.ErrGrantUsed)
	}},
	{name: "statement-under-a-serve-order", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		under := func(c controller, session string, seq int64, change func(*workercheck.CreateStatement)) string {
			return b.statement(c, session, workercheck.UnderOrder, seq, change)
		}
		_, err := b.w.CreateUnderOrder(l, under(b.a, "s1", 1, nil), req("s1"), start)
		refused(t, "a statement on a worker that takes only grants", err, workercheck.ErrNoStatements)

		b.statements = true
		b.restart()
		la, lb := b.link(b.a), b.link(b.b)
		id := func(s *workercheck.CreateStatement) { s.CreateID = "firstcreate00001" }
		first := under(b.a, "s1", 1, id)
		for _, c := range []struct{ session, token string }{{"s1", first}, {"s2", under(b.a, "s2", 1, nil)}} {
			if made, mErr := b.w.CreateUnderOrder(la, c.token, req(c.session), start); mErr != nil || made.Repeat {
				t.Fatalf("control: create of %s under one serve order: repeat %v, %v", c.session, made.Repeat, mErr)
			}
		}
		if made, mErr := b.w.CreateUnderOrder(la, first, req("s1"), start); mErr != nil || !made.Repeat {
			t.Errorf("the same statement again: repeat %v, %v; want a repeat that starts nothing", made.Repeat, mErr)
		}
		edit := func(change func(*workercheck.CreateStatement)) error {
			_, editErr := b.w.CreateUnderOrder(la, under(b.a, "s3", 1, change), req("s3"), start)
			return editErr
		}
		refusedFor(t, "a statement for another machine", edit(func(s *workercheck.CreateStatement) { s.Worker = "w2" }), "another machine")
		refusedFor(t, "a statement for another team", edit(func(s *workercheck.CreateStatement) { s.Team = b.b.team.String() }), "another team")
		refused(t, "a statement at another epoch", edit(func(s *workercheck.CreateStatement) { s.Epoch = 6 }), workercheck.ErrStaleEpoch)
		refused(t, "a statement over the limits", edit(func(s *workercheck.CreateStatement) { s.Shape.CPUMillis = limits.CPUMillis + 1 }), workercheck.ErrOverLimits)
		refused(t, "a statement under another serve order", edit(func(s *workercheck.CreateStatement) { s.Seq = 2 }), workercheck.ErrStale)
		refused(t, "a statement under a lease", edit(func(s *workercheck.CreateStatement) { s.Under = workercheck.UnderLease }), workercheck.ErrStale)
		refused(t, "a used id with another body", edit(id), workercheck.ErrGrantUsed)
		refused(t, "a statement that gives an hour to start", edit(func(s *workercheck.CreateStatement) { s.CreateBy = signed.At(start.Add(time.Hour)) }), workercheck.ErrDocument)
		refused(t, "a statement with no id", edit(func(s *workercheck.CreateStatement) { s.CreateID = "" }), workercheck.ErrDocument)
		refused(t, "a statement of another version", edit(func(s *workercheck.CreateStatement) { s.Version = 2 }), workercheck.ErrDocument)
		_, err = b.w.CreateUnderOrder(la, under(b.a, "s3", 1, nil), req("s3"), start.Add(91*time.Second))
		refusedFor(t, "a statement 91 s after it was issued", err, "expired")
		_, err = b.w.CreateUnderOrder(la, under(b.b, "s3", 1, func(s *workercheck.CreateStatement) { s.Team, s.Controller = b.a.team.String(), b.a.name }), req("s3"), start)
		refused(t, "a statement for team A signed by team B's controller", err, workercheck.ErrDocument)
		_, err = b.w.CreateUnderOrder(lb, under(b.a, "s3", 1, nil), req("s3"), start)
		refused(t, "team A's statement on team B's link", err, workercheck.ErrDocument)
		_, err = b.w.Create(la, under(b.a, "s3", 1, nil), req("s3"), start)
		refused(t, "a statement sent as a placement grant", err, workercheck.ErrDocument)

		closed := b.link(b.a)
		b.w.CloseLink(closed)
		_, err = b.w.CreateUnderOrder(closed, under(b.a, "s3", 1, nil), req("s3"), start)
		refused(t, "a statement on a closed link", err, workercheck.ErrLinkClosed)

		// The agent restarts: the used statement is still used.
		b.restart()
		la = b.link(b.a)
		_, err = b.w.CreateUnderOrder(la, under(b.a, "s9", 1, id), req("s9"), start)
		refused(t, "a used id after the agent restarts", err, workercheck.ErrGrantUsed)
		if made, mErr := b.w.CreateUnderOrder(la, first, req("s1"), start); mErr != nil || !made.Repeat {
			t.Errorf("the first statement after the restart: repeat %v, %v", made.Repeat, mErr)
		}

		// The next order replaces this one: statements under the old one
		// end, and what exists stays.
		if err = b.assign(b.serve(b.a.team, b.a.epoch, 2)); err != nil {
			t.Fatal(err)
		}
		_, err = b.w.CreateUnderOrder(la, under(b.a, "s4", 1, nil), req("s4"), start)
		refused(t, "a statement under the replaced order", err, workercheck.ErrStale)
		if _, err = b.w.CreateUnderOrder(la, under(b.a, "s4", 2, nil), req("s4"), start); err != nil {
			t.Errorf("control: a statement under the new order: %v", err)
		}
		if list, _ := b.w.List(la); len(list) != 3 {
			t.Errorf("team A has %d VMs, want the 3 it created", len(list))
		}
	}},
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
		if err := b.w.Destroy(lb, "s1", 1); err != workercheck.ErrNoSuchSession {
			t.Errorf("team B's destroy of team A's session: %v", err)
		}
		// A second controller that holds a certificate for team A does not
		// reach the first one's VM.
		twin := newController(t, b.a.team, b.a.epoch)
		if _, err := b.w.VM(b.link(twin), "s1"); err != workercheck.ErrNoSuchSession {
			t.Errorf("another controller of the team: %v", err)
		}
		// Nor does team B's controller when it carries the name of team
		// A's.
		named := b.a
		named.team = b.b.team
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
			if _, err := b.w.Create(la, token, req("s1"), start); err == nil {
				t.Errorf("a malformed grant of %d bytes was taken", len(token))
			}
			if _, _, err := b.w.OpenLink(token, b.a.hostKey, start); err == nil {
				t.Errorf("a malformed certificate of %d bytes was taken", len(token))
			}
			if err := b.remove(token, start); err == nil {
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
		// What the fleet link carries, each valid there.
		withdraw := b.order(b.b.team, workercheck.ActionWithdraw, 7, 2)
		order := b.removal("remove-b", b.b.team, 7, 2)
		deny := b.deny(1, func(d *workercheck.DenyList) { d.Teams = []string{b.b.team.String()} })
		lower := b.limitsOf(b.b.team, 2, func(d *limitsv1.Document) { d.Limits.VCPUs = 1 })

		// A controller link takes a certificate when it opens and a grant,
		// a lease or a statement with a create. None of the fleet's
		// documents passes as one of those.
		for what, doc := range map[string]string{"a serve order": withdraw, "a machine order": order, "a deny list": deny, "limits": lower} {
			_, _, err := b.w.OpenLink(doc, b.a.hostKey, start)
			refused(t, what+" shown as a certificate", err, workercheck.ErrDocument)
			_, err = b.w.Create(la, doc, req("s1"), start)
			refused(t, what+" sent as a grant", err, workercheck.ErrDocument)
			_, err = b.w.CreateUnderLease(la, doc, b.statement(b.a, "s1", workercheck.UnderLease, 9, nil), req("s1"), start)
			refused(t, what+" sent as a lease", err, workercheck.ErrDocument)
			_, err = b.w.CreateUnderLease(la, b.lease(b.a, 9, nil), doc, req("s1"), start)
			refused(t, what+" sent as a create statement", err, workercheck.ErrDocument)
		}

		// Nor does a controller's own signature make one.
		own := func(kind signed.Kind, payload any) string { return checktest.Sign(b.a.key, kind, payload) }
		refused(t, "a serve order signed by a controller", b.assign(own(signed.ServeOrder, workercheck.ServeOrder{
			Version: 1, Operator: operatorName, CellID: cell, WorkerID: worker, TeamID: b.b.team.String(), Epoch: 7,
			Action: workercheck.ActionWithdraw, Seq: 2, IssuedAt: signed.At(start),
		})), workercheck.ErrDocument)
		refused(t, "a machine order signed by a controller", b.remove(own(signed.MachineOrder, workercheck.RemoveTeamOrder{
			Version: 1, Operator: operatorName, CellID: cell, WorkerID: worker, OrderID: "remove-b", Action: workercheck.ActionRemoveTeam,
			TeamID: b.b.team.String(), Epoch: 7, WithdrawalSeq: 2, IssuedAt: signed.At(start), NotAfter: signed.At(start.Add(time.Minute)),
		}), start), workercheck.ErrDocument)
		refused(t, "a deny list signed by a controller", b.denied(own(signed.DenyList, workercheck.DenyList{
			Version: 1, Operator: operatorName, CellID: cell, Seq: 1, IssuedAt: signed.At(start), Teams: []string{b.b.team.String()},
		})), workercheck.ErrDocument)
		refused(t, "limits signed by a controller", b.policy(signed.Limits, own(signed.Limits, limitsv1.Document{
			Version: 1, MinReader: 1, Operator: operatorName, TeamID: b.a.team.String(), Seq: 2, IssuedAt: signed.At(start), NotAfter: signed.At(start.Add(time.Hour)),
			Limits: operator.Limits{VCPUs: 64},
		})), workercheck.ErrDocument)

		// One purpose's key signs nothing of another's.
		asKind := func(kind signed.Kind) error {
			return b.w.ApplyAssignment(context.Background(), operatorName, cell, string(kind), withdraw, public(b.identity)(start), start)
		}
		refused(t, "a serve order handed over as a machine order", asKind(signed.MachineOrder), workercheck.ErrDocument)
		refused(t, "a serve order taken as a removal", b.remove(withdraw, start), workercheck.ErrDocument)
		refused(t, "a removal taken as a serve order", b.assign(order), workercheck.ErrDocument)
		refused(t, "a serve order signed by the placement key", b.assign(checktest.Sign(b.placement, signed.ServeOrder, workercheck.ServeOrder{
			Version: 1, Operator: operatorName, CellID: cell, WorkerID: worker, TeamID: b.b.team.String(), Epoch: 7,
			Action: workercheck.ActionWithdraw, Seq: 2, IssuedAt: signed.At(start),
		})), workercheck.ErrDocument)
		refused(t, "a machine order signed by the identity key", b.remove(checktest.Sign(b.identity, signed.MachineOrder, workercheck.RemoveTeamOrder{
			Version: 1, Operator: operatorName, CellID: cell, WorkerID: worker, OrderID: "remove-b", Action: workercheck.ActionRemoveTeam,
			TeamID: b.b.team.String(), Epoch: 7, WithdrawalSeq: 2, IssuedAt: signed.At(start), NotAfter: signed.At(start.Add(time.Minute)),
		}), start), workercheck.ErrDocument)
		otherCell := b.w.ApplyAssignment(context.Background(), operatorName, "cell-b", string(signed.ServeOrder), withdraw, public(b.identity)(start), start)
		refused(t, "a serve order handed over for another cell", otherCell, workercheck.ErrScope)
		if !b.w.Current(la) || !b.w.Current(lb) || len(b.e.done()) != 0 {
			t.Fatal("a refused document changed a link or the machine")
		}
		b.create(lb, b.b, "still-assigned")
		err := b.w.Destroy(lb, "still-assigned", 1)
		if err != nil {
			t.Fatal(err)
		}

		// Control: each one as the fleet link hands it over.
		if err = b.assign(withdraw); err != nil {
			t.Fatalf("control: the serve order: %v", err)
		}
		if err = b.policy(signed.Limits, lower); err != nil {
			t.Fatalf("control: the limits: %v", err)
		}
		if err = b.remove(order, start); err != nil || b.w.Current(lb) {
			t.Fatalf("control: the machine order: %v, team B's link live %v", err, b.w.Current(lb))
		}
		_, _, err = b.w.OpenLink(b.cert(b.b, nil), b.b.hostKey, start)
		refused(t, "the removed team's next link", err, workercheck.ErrNotServed)
		if !b.w.Current(la) {
			t.Error("removing team B closed team A's link")
		}
		if err = b.denied(deny); err != nil {
			t.Errorf("control: the deny list: %v", err)
		}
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
		if err := b.w.Destroy(la, "same", 1); err != nil {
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
	{name: "destroy-names-the-generation-it-removed", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		b.create(la, b.a, "same")
		b.create(lb, b.b, "same")
		next := func(g *placementv1.Grant) { g.Generation = 2 }
		if _, err := b.w.Create(la, b.grant(b.a, "same", next), req("same"), start); err != nil {
			t.Fatalf("control: team A's next generation: %v", err)
		}
		// Generation 1's removal ends after generation 2 took its place.
		refused(t, "a destroy of the generation that was replaced", b.w.Destroy(la, "same", 1), workercheck.ErrGeneration)
		for _, generation := range []int64{0, -1, 3} {
			refused(t, "a destroy of generation "+strconv.FormatInt(generation, 10), b.w.Destroy(la, "same", generation), workercheck.ErrGeneration)
		}
		if err := b.w.Destroy(lb, "other", 1); err != workercheck.ErrNoSuchSession {
			t.Errorf("a destroy of a session that was never made: %v", err)
		}
		if rec, err := b.w.VM(la, "same"); err != nil || rec.Generation != 2 {
			t.Fatalf("after the refused destroys team A has %+v, %v; want generation 2", rec, err)
		}
		// Team B's session of the same id is at generation 1, and team A
		// naming its own generation 2 on team B's link removes nothing.
		refused(t, "team B's destroy at team A's generation", b.w.Destroy(lb, "same", 2), workercheck.ErrGeneration)
		if rec, err := b.w.VM(lb, "same"); err != nil || rec.Generation != 1 {
			t.Fatalf("team B has %+v, %v; want its generation 1", rec, err)
		}

		// Control: each team's own generation.
		if err := b.w.Destroy(la, "same", 2); err != nil {
			t.Fatalf("control: team A's destroy of generation 2: %v", err)
		}
		if _, err := b.w.VM(la, "same"); err != workercheck.ErrNoSuchSession {
			t.Errorf("team A's session after its destroy: %v", err)
		}
		if rec, err := b.w.VM(lb, "same"); err != nil || rec.Generation != 1 {
			t.Errorf("team B's session after team A's destroy: %+v, %v", rec, err)
		}
		b.restart()
		lb = b.link(b.b)
		if err := b.w.Destroy(lb, "same", 1); err != nil {
			t.Errorf("control: team B's destroy of generation 1 after the agent restarts: %v", err)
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
