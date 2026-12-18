package twoteam

import (
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// underLease tries a create of session for c on l under lease, numbered
// seq, with c's statement after change.
func (b *bench) underLease(l *workercheck.Link, c controller, session, lease string, seq int64, change func(*placementv1.Statement)) (workercheck.Created, error) {
	return b.w.CreateUnderLease(l, lease, b.statement(c, session, workercheck.UnderLease, seq, change), req(session), start)
}

// The cases share one lease: 12 hours, numbered 9, one resident of class
// std on each of this worker and w2.
var g2Lease = []ruleCase{
	{name: "lease-create", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		lease := b.lease(b.a, 9, nil)
		statement := b.statement(b.a, "s1", workercheck.UnderLease, 9, nil)
		if made, err := b.w.CreateUnderLease(l, lease, statement, req("s1"), start); err != nil || made.Repeat {
			t.Fatalf("control: a create under the lease: repeat %v, %v", made.Repeat, err)
		}
		if made, err := b.w.CreateUnderLease(l, lease, statement, req("s1"), start); err != nil || !made.Repeat {
			t.Errorf("the same lease and statement again: repeat %v, %v; want a repeat that starts nothing", made.Repeat, err)
		}
		if rec, err := b.w.VM(l, "s1"); err != nil || rec.Generation != 1 || rec.Class != "std" {
			t.Errorf("the record: %+v, %v", rec, err)
		}

		fresh := func() *bench { return newBench(t) }
		for what, c := range map[string]struct {
			lease func(b *bench) string
			want  error
		}{
			"signed by the identity key": {func(b *bench) string {
				return checktest.Sign(b.identity, signed.PlacementLease, placementv1.Lease{
					Version: 1, Cell: cell, Team: b.a.team.String(), Epoch: 7, Class: "std", Seq: 9,
					KeyID: placementv1.KeyID(b.identity.Public().(ed25519.PublicKey)), Workers: []placementv1.LeaseWorker{{Worker: worker, Residents: 1}, {Worker: "w2", Residents: 1}},
					IssuedAt: signed.At(start), NotAfter: signed.At(start.Add(12 * time.Hour)),
				})
			}, workercheck.ErrDocument},
			"that lives 13 hours": {func(b *bench) string {
				return b.lease(b.a, 9, func(p *placementv1.Lease) { p.NotAfter = signed.At(start.Add(13 * time.Hour)) })
			}, workercheck.ErrDocument},
			"for one machine": {func(b *bench) string {
				return b.lease(b.a, 9, func(p *placementv1.Lease) { p.Workers = []placementv1.LeaseWorker{{Worker: worker, Residents: 1}} })
			}, workercheck.ErrDocument},
			"for one machine named twice": {func(b *bench) string {
				return b.lease(b.a, 9, func(p *placementv1.Lease) {
					p.Workers = []placementv1.LeaseWorker{{Worker: worker, Residents: 1}, {Worker: worker, Residents: 1}}
				})
			}, workercheck.ErrDocument},
			"with a machine named twice": {func(b *bench) string {
				return b.lease(b.a, 9, func(p *placementv1.Lease) {
					p.Workers = []placementv1.LeaseWorker{{Worker: worker, Residents: 1}, {Worker: "w2", Residents: 1}, {Worker: "w2", Residents: 1}}
				})
			}, workercheck.ErrDocument},
			"for no resident": {func(b *bench) string {
				return b.lease(b.a, 9, func(p *placementv1.Lease) { p.Workers[0].Residents = 0 })
			}, workercheck.ErrDocument},
			"of another version": {func(b *bench) string {
				return b.lease(b.a, 9, func(p *placementv1.Lease) { p.Version = 2 })
			}, workercheck.ErrDocument},
			"of another class": {func(b *bench) string {
				return b.lease(b.a, 9, func(p *placementv1.Lease) { p.Class = "big" })
			}, workercheck.ErrGrant},
			"of team B": {func(b *bench) string { return b.lease(b.b, 9, nil) }, workercheck.ErrGrant},
		} {
			other := fresh()
			_, err := other.underLease(other.link(other.a), other.a, "s1", c.lease(other), 9, nil)
			refused(t, "a lease "+what, err, c.want)
		}

		b = fresh()
		l = b.link(b.a)
		lease = b.lease(b.a, 9, nil)
		at := func(now time.Time) error {
			ask := req("s1")
			ask.EndsAt = now.Add(time.Hour)
			_, atErr := b.w.CreateUnderLease(l, lease, b.statement(b.a, "s1", workercheck.UnderLease, 9, func(s *placementv1.Statement) {
				s.IssuedAt, s.CreateBy, s.EndBy = signed.At(now), signed.At(now.Add(time.Minute)), signed.At(now.Add(2*time.Hour))
			}), ask, now)
			return atErr
		}
		err := at(start.Add(12*time.Hour + 31*time.Second))
		refused(t, "a lease 31 s past its end", err, workercheck.ErrExpired)
		refused(t, "a lease 31 s before its start", at(start.Add(-31*time.Second)), workercheck.ErrNotYetValid)
		_, err = b.w.CreateUnderLease(l, lease, b.statement(b.b, "s1", workercheck.UnderLease, 9, func(s *placementv1.Statement) {
			s.Team, s.Controller = b.a.team.String(), b.a.name
		}), req("s1"), start)
		refused(t, "a statement for team A signed by team B's controller", err, workercheck.ErrDocument)
		closed := b.link(b.a)
		b.w.CloseLink(closed)
		_, err = b.underLease(closed, b.a, "s1", lease, 9, nil)
		refused(t, "a lease on a closed link", err, workercheck.ErrLinkClosed)
		if list, _ := b.w.List(l); len(list) != 0 {
			t.Errorf("the refused creates left %+v", list)
		}
		if err = at(start.Add(12*time.Hour + 30*time.Second)); err != nil {
			t.Errorf("control: the lease 30 s past its end: %v", err)
		}
	}},
	{name: "another-workers-lease", run: func(t *testing.T) {
		b := newBench(t)
		l := b.link(b.a)
		elsewhere := b.lease(b.a, 9, func(p *placementv1.Lease) {
			p.Workers = []placementv1.LeaseWorker{{Worker: "w2", Residents: 1}, {Worker: "w3", Residents: 1}}
		})
		_, err := b.underLease(l, b.a, "s1", elsewhere, 9, nil)
		refused(t, "a lease that names other machines", err, workercheck.ErrScope)
		_, err = b.underLease(l, b.a, "s1", b.lease(b.a, 9, func(p *placementv1.Lease) { p.Cell = "cell-2" }), 9, nil)
		refused(t, "a lease of another cell", err, workercheck.ErrScope)
		lease := b.lease(b.a, 9, nil)
		_, err = b.underLease(l, b.a, "s1", lease, 9, func(s *placementv1.Statement) { s.Worker = "w3" })
		refusedFor(t, "a statement bound to a third machine", err, "another machine")
		b.leased(l, b.a, "s1", lease, 9)
	}},
	{name: "lease-resident-cap", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		lease := b.lease(b.a, 9, nil)
		b.leased(la, b.a, "s1", lease, 9)
		// Team B's sandbox of the class is not team A's resident.
		b.create(lb, b.b, "b1")
		_, err := b.underLease(la, b.a, "s2", lease, 9, nil)
		refused(t, "a second resident at once", err, workercheck.ErrLeaseFull)
		// The lease issued again adds no room.
		again := b.lease(b.a, 10, nil)
		_, err = b.underLease(la, b.a, "s2", again, 10, nil)
		refused(t, "a second resident under the lease issued again", err, workercheck.ErrLeaseFull)
		b.restart()
		la = b.link(b.a)
		_, err = b.underLease(la, b.a, "s2", again, 10, nil)
		refused(t, "a second resident after the agent restarts", err, workercheck.ErrLeaseFull)
		if err = b.w.Destroy(la, "s1", 1); err != nil {
			t.Fatal(err)
		}
		b.leased(la, b.a, "s2", again, 10)

		// A sandbox made under a grant holds a place too.
		b = newBench(t)
		la = b.link(b.a)
		b.create(la, b.a, "granted")
		_, err = b.underLease(la, b.a, "s1", b.lease(b.a, 9, nil), 9, nil)
		refused(t, "a resident beside one made under a grant", err, workercheck.ErrLeaseFull)
		two := b.lease(b.a, 10, func(p *placementv1.Lease) { p.Workers[0].Residents = 2 })
		b.leased(la, b.a, "s1", two, 10)
	}},
	{name: "lease-sequence", run: func(t *testing.T) {
		b := newBench(t)
		la, lb := b.link(b.a), b.link(b.b)
		nine := b.lease(b.a, 9, func(p *placementv1.Lease) { p.Workers[0].Residents = 4 })
		eight := b.lease(b.a, 8, func(p *placementv1.Lease) { p.Workers[0].Residents = 4 })
		id := func(s *placementv1.Statement) { s.CreateID = "leasecreate00001" }
		if _, err := b.underLease(la, b.a, "s1", nine, 9, id); err != nil {
			t.Fatalf("control: lease 9: %v", err)
		}
		_, err := b.underLease(la, b.a, "s2", eight, 8, nil)
		refused(t, "lease 8 after lease 9", err, workercheck.ErrStale)
		_, err = b.underLease(la, b.a, "s2", nine, 8, nil)
		refused(t, "a statement under lease 8 sent with lease 9", err, workercheck.ErrStale)
		_, err = b.underLease(la, b.a, "s2", nine, 9, func(s *placementv1.Statement) { s.Under = workercheck.UnderOrder })
		refused(t, "a serve order statement sent with a lease", err, workercheck.ErrStale)
		_, err = b.underLease(la, b.a, "s1", nine, 9, func(s *placementv1.Statement) { id(s); s.Generation = 2 })
		refused(t, "a used create id with another body", err, workercheck.ErrGrantUsed)
		_, err = b.underLease(la, b.a, "s1", nine, 9, nil)
		refusedFor(t, "a second statement for a generation that exists", err, "generation 1 is below 2")
		// One number never means two leases, here with more room.
		wider := b.lease(b.a, 9, func(p *placementv1.Lease) { p.Workers[0].Residents = 40 })
		_, err = b.underLease(la, b.a, "s2", wider, 9, nil)
		refused(t, "another lease numbered 9", err, workercheck.ErrConflict)
		// Team B's lease numbers are its own.
		b.leased(lb, b.b, "b1", b.lease(b.b, 1, nil), 1)
		b.restart()
		la = b.link(b.a)
		_, err = b.underLease(la, b.a, "s2", eight, 8, nil)
		refused(t, "lease 8 after the agent restarts", err, workercheck.ErrStale)
		_, err = b.underLease(la, b.a, "s2", wider, 9, nil)
		refused(t, "another lease numbered 9 after the agent restarts", err, workercheck.ErrConflict)
		b.leased(la, b.a, "s2", nine, 9)
	}},
	{name: "lease-epoch-change", run: func(t *testing.T) {
		b := newBench(t)
		old := b.link(b.a)
		lease := b.lease(b.a, 9, nil)
		b.leased(old, b.a, "s1", lease, 9)
		raised := b.a
		raised.epoch = 8
		l, _, err := b.w.OpenLink(b.cert(raised, nil), raised.hostKey, start)
		if err != nil {
			t.Fatal(err)
		}
		_, err = b.underLease(old, b.a, "s2", lease, 9, nil)
		refused(t, "the lease on the link of the old epoch", err, workercheck.ErrLinkClosed)
		_, err = b.underLease(l, raised, "s2", lease, 9, nil)
		refused(t, "the old epoch's lease on the new link", err, workercheck.ErrGrant)
		_, err = b.underLease(l, b.a, "s2", lease, 9, nil)
		refused(t, "the old epoch's lease and statement on the new link", err, workercheck.ErrGrant)
		// The new epoch's leases count from their own first number.
		b.leased(l, raised, "s2", b.lease(raised, 1, func(p *placementv1.Lease) { p.Workers[0].Residents = 2 }), 1)
	}},
}
