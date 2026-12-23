package localfleet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/workerplacement"
	fleetv1 "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const (
	// reportLife is how long a machine's last report says it is ready:
	// three reports.
	reportLife = 45 * time.Second
	// pickLife is how long a session that was picked for a machine counts
	// there before its create holds room itself, and hereLife how long one
	// picked for this server does before the server's own load shows it.
	pickLife = 10 * time.Minute
	hereLife = 30 * time.Second
)

// claim is the room of a session that was picked for a place and holds
// none there yet. The session's create there takes its place.
type claim struct {
	session string
	machine string
	cpu     int64
	memory  int64
	until   time.Time
}

// used is what the sessions of id hold on it: each one's ceilings, once,
// from its reservation or else from its pick, and no more CPUs than the
// place has. But is left out. mu is held.
func (i *Issuer) used(id, but string, cpus int64, now time.Time) (cpu, memory int64, sessions int) {
	counted := map[string]bool{but: true}
	for _, r := range i.st.Reservations {
		if r.Machine == id && !counted[r.Ask.Session] {
			counted[r.Ask.Session] = true
			cpu, memory, sessions = cpu+min(r.Ask.Shape.CPUMillis, cpus), memory+r.Ask.Shape.MemoryBytes, sessions+1
		}
	}
	i.claims = slices.DeleteFunc(i.claims, func(c claim) bool { return !now.Before(c.until) })
	for _, c := range i.claims {
		if c.machine == id {
			cpu, memory, sessions = cpu+min(c.cpu, cpus), memory+c.memory, sessions+1
		}
	}
	return cpu, memory, sessions
}

// ready is why m takes nothing now, or empty.
func (i *Issuer) ready(m Machine, now time.Time) string {
	i.mu.Lock()
	l, assigned := i.live[m.ID], i.st.Machines[m.ID].assigned()
	i.mu.Unlock()
	switch {
	case m.Gone != nil:
		return "it was removed"
	case l.at.IsZero() || now.Sub(l.at) > reportLife:
		return "it is not connected"
	case !strings.EqualFold(l.report.BuildSHA256, i.cfg.Build):
		return "it runs another build than this server and is to be updated first"
	case l.report.State == fleetv1.StateDraining || l.report.State == fleetv1.StateDrained:
		return "it is draining"
	case l.report.State == fleetv1.StateTesting && l.report.Reason == fleetv1.ReasonSessionImage:
		return "it is still copying the image its sessions start from"
	case l.report.State == fleetv1.StateTesting:
		return "its own checks have not ended yet"
	case l.report.State != fleetv1.StateReady:
		return "its own check failed (" + l.report.State + " " + l.report.Reason + "): run `cfd-server host status` on it"
	case !assigned:
		return "it is not turned on yet"
	}
	if err := i.cfg.Machines.Linked(m.ID); err != nil {
		slog.Debug("localfleet: a machine takes no create now", "machine", m.ID, "error", err)
		return "its link to this server is not ready"
	}
	return ""
}

// loadOf is how full m is for one more session, but's own room left out.
func (i *Issuer) loadOf(m Machine, but string, now time.Time) Load {
	full := i.ready(m, now)
	measured, ok := i.cfg.Machines.Measured(m.ID)
	i.mu.Lock()
	defer i.mu.Unlock()
	r := i.live[m.ID].report
	cpu, memory, sessions := i.used(m.ID, but, int64(r.Cores)*1000, now)
	l := Load{CPUMillis: int64(r.Cores) * 1000, MemoryBytes: int64(r.MemoryBytes), UsedCPUMillis: cpu, UsedMemoryBytes: memory, Full: full}
	switch {
	case full != "":
	case !ok:
		l.Full = "it has not reported its free memory and disk"
	case m.SessionCap > 0 && sessions >= m.SessionCap:
		l.Full = fmt.Sprintf("it holds %d sessions, its limit", sessions)
	case measured.DiskFree <= measured.DiskFloor:
		l.Full = "its disk is full"
	}
	if ok {
		// What runs there that is no session counts too. A session may
		// use less than its ceiling now, so the larger of the two holds.
		floor := int64(measured.MemoryFloor)
		l.UsedMemoryBytes = max(memory+floor, l.MemoryBytes-int64(measured.MemoryAvailable)+floor)
	}
	return l
}

// room is why l cannot take n, or empty. CPUs refuse nothing: they are
// shared, and a VM that asks for more than its machine has is made with
// what it has.
func (l Load) room(n Need) string {
	switch {
	case l.Full != "":
		return l.Full
	case l.UsedMemoryBytes+n.MemoryBytes > l.MemoryBytes:
		return "it has not enough free memory"
	}
	return ""
}

// share is how many times over l covers what it would hold with n there:
// the scarcer of CPU and memory. The higher, the more of the place the
// session gets.
func (l Load) share(n Need) float64 {
	return min(float64(l.CPUMillis)/float64(max(l.UsedCPUMillis+min(n.CPUMillis, l.CPUMillis), 1)), float64(l.MemoryBytes)/float64(max(l.UsedMemoryBytes+n.MemoryBytes, 1)))
}

// TakesNone is why a machine that is turned on takes no new session now,
// in a sentence for a person, and empty while it does or is not turned on.
func (i *Issuer) TakesNone(ctx context.Context, id string) string {
	m, err := i.member(ctx, id)
	if err != nil || m.Mode != modeAny && m.Mode != modePinned {
		return ""
	}
	why := i.loadOf(m, "", i.cfg.Now()).room(Need{MemoryBytes: 1})
	if why == "" {
		return ""
	}
	return "Takes no new session: " + why + "."
}

// Pick is where a new session goes: a machine's id, or empty for this
// server. It is asked once, at the launch, and its answer is stored with
// the session. Without a pin the place with the largest share for the
// session is picked, the server among them, and where nothing has room it
// is the server, which refuses or queues as it does alone. A machine that
// is pinned and cannot take the session is an ErrPinned.
func (i *Issuer) Pick(ctx context.Context, n Need) (string, error) {
	if n.Pin == protocol.RunMachineServer || n.Pin == "" && len(n.Among) == 0 {
		return "", nil
	}
	i.picking.Lock()
	defer i.picking.Unlock()
	machines, err := i.cfg.Machines.List(ctx)
	if err != nil {
		return "", fmt.Errorf("read the joined machines: %w", err)
	}
	now := i.cfg.Now()
	if n.Pin != "" {
		at := slices.IndexFunc(machines, func(m Machine) bool { return m.ID == n.Pin })
		if at < 0 {
			return "", pinRefused{n.Pin, "no such machine is joined to this server"}
		}
		m := machines[at]
		switch m.Mode {
		case modeAny, modePinned:
		case modeJoined:
			return "", pinRefused{m.Name, "it is not turned on yet"}
		default:
			return "", pinRefused{m.Name, "it is turned off and takes no new session"}
		}
		if why := i.loadOf(m, "", now).room(n); why != "" {
			return "", pinRefused{m.Name, why}
		}
		i.claim(m.ID, n, now.Add(pickLife))
		return m.ID, nil
	}
	here, err := i.cfg.Machines.Here(ctx)
	if err != nil {
		slog.Warn("localfleet: this server's own load is not known; a joined machine with room is picked first", "error", err)
		here = Load{Full: "its load is not known"}
	}
	i.mu.Lock()
	cpu, memory, _ := i.used("", "", here.CPUMillis, now)
	i.mu.Unlock()
	here.UsedCPUMillis, here.UsedMemoryBytes = here.UsedCPUMillis+cpu, here.UsedMemoryBytes+memory
	best, share := "", 0.0
	if here.room(n) == "" {
		share = here.share(n)
	}
	for _, m := range machines {
		if m.Mode != modeAny || !slices.Contains(n.Among, m.ID) {
			continue
		}
		if l := i.loadOf(m, "", now); l.room(n) == "" && l.share(n) > share {
			best, share = m.ID, l.share(n)
		}
	}
	life := pickLife
	if best == "" {
		life = hereLife
	}
	i.claim(best, n, now.Add(life))
	return best, nil
}

// Unpick gives back the room Pick counted for session, whose launch ended
// before the choice was stored or went on elsewhere.
func (i *Issuer) Unpick(session string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.claims = slices.DeleteFunc(i.claims, func(c claim) bool { return session != "" && c.session == session })
}

// claimed is the index of n's claim on id, or -1. A launch that named no
// session is known by its size. mu is held.
func (i *Issuer) claimed(id string, n Need) int {
	return slices.IndexFunc(i.claims, func(c claim) bool {
		return c.machine == id && (c.session == n.Session || c.session == "" && c.cpu == n.CPUMillis && c.memory == n.MemoryBytes)
	})
}

func (i *Issuer) claim(id string, n Need, until time.Time) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.claims = append(i.claims, claim{session: n.Session, machine: id, cpu: n.CPUMillis, memory: n.MemoryBytes, until: until})
}

// Hold is workerplacement.Holder: room for a create on the machine the
// server stored for its session, and on no other.
func (i *Issuer) Hold(ctx context.Context, ask workerplacement.HoldRequest) (workerplacement.Hold, error) {
	r, err := i.reserve(ctx, ask, signed.Time{}, signed.Time{})
	return r.Hold, err
}

// Release is workerplacement.Releaser: the room of a create that never left
// and never will.
func (i *Issuer) Release(_ context.Context, ask workerplacement.HoldRequest) error {
	return i.commit(func(s *state) error {
		if r := s.Reservations[ask.CreateID]; r != nil && r.Ask.Session == ask.Session && r.Ask.Generation == ask.Generation {
			delete(s.Reservations, ask.CreateID)
		}
		return nil
	})
}

// Select is workerplacement.Selector: a Hold whose window is open already.
func (i *Issuer) Select(ctx context.Context, q workerplacement.Request) (workerplacement.Reply, error) {
	r, err := i.reserve(ctx, workerplacement.HoldRequest{
		Version: q.Version, Cell: q.Cell, Team: q.Team, Controller: q.Controller, Epoch: q.Epoch, Session: q.Session, Generation: q.Generation,
		Kind: q.Kind, Class: q.Class, Shape: q.Shape, CreateID: q.CreateID, EndBy: q.EndBy,
	}, q.IssuedAt, q.CreateBy)
	if err != nil {
		return workerplacement.Reply{}, err
	}
	return r.reply(), nil
}

// Finalize opens the window of a held create, once.
func (i *Issuer) Finalize(_ context.Context, f workerplacement.FinalizeRequest) (workerplacement.Reply, error) {
	var opened reservation
	err := i.commit(func(s *state) error {
		r := s.Reservations[f.CreateID]
		switch {
		case r == nil || !same(r.Ask, f.HoldRequest) || r.Hold != f.Hold:
			return workerplacement.ErrConflict
		case i.cfg.Now().After(f.CreateBy.Time):
			return workerplacement.ErrConflict
		case r.CreateBy.IsZero():
			r.IssuedAt, r.CreateBy = f.IssuedAt, f.CreateBy
		case !r.IssuedAt.Equal(f.IssuedAt.Time) || !r.CreateBy.Equal(f.CreateBy.Time):
			return workerplacement.ErrConflict
		}
		opened = *r
		return nil
	})
	if err != nil {
		return workerplacement.Reply{}, err
	}
	return opened.reply(), nil
}

func (r reservation) reply() workerplacement.Reply {
	q := r.Ask
	return workerplacement.Reply{OrderRef: r.Hold.OrderRef, Statement: placementv1.Statement{
		Version: q.Version, Cell: q.Cell, Worker: r.Machine, Team: q.Team, Controller: q.Controller, Epoch: q.Epoch,
		Under: r.Hold.Under, Seq: r.Hold.Seq, Session: q.Session, Kind: q.Kind, Class: q.Class,
		Generation: q.Generation, Shape: q.Shape, EndBy: q.EndBy, CreateID: q.CreateID, IssuedAt: r.IssuedAt, CreateBy: r.CreateBy,
	}}
}

// reserve holds room for one create, once however often it is asked. The
// room is what the machine reported less what other sessions hold there,
// and is not asked again for a session that was just picked for it.
// The host's mode is not asked: it says where new sessions go, and this one
// was given its machine when it was launched.
func (i *Issuer) reserve(ctx context.Context, ask workerplacement.HoldRequest, issuedAt, createBy signed.Time) (reservation, error) {
	none := reservation{}
	scope := i.Scope()
	if ask.Team != scope.Team || ask.Cell != scope.Cell || ask.Controller != scope.ControllerKey || ask.Epoch != epoch {
		return none, workerplacement.ErrDenied
	}
	id, err := i.cfg.Machines.Placed(ctx, ask.Session)
	if err != nil {
		return none, fmt.Errorf("%w: read where session %s runs: %w", workerplacement.ErrUnavailable, ask.Session, err)
	}
	if id == "" {
		return none, fmt.Errorf("%w: session %s is stored as on no joined machine", workerplacement.ErrUnavailable, ask.Session)
	}
	m, err := i.member(ctx, id)
	if err != nil {
		return none, fmt.Errorf("%w: machine %s: %w", workerplacement.ErrUnavailable, id, err)
	}
	need := Need{Session: ask.Session, CPUMillis: ask.Shape.CPUMillis, MemoryBytes: ask.Shape.MemoryBytes}
	m.SessionCap = 0
	load := i.loadOf(m, ask.Session, i.cfg.Now())
	why := load.Full
	i.mu.Lock()
	// The room of a session that was picked is counted since its pick, and
	// nobody was given it meanwhile.
	picked := i.claimed(id, need) >= 0
	i.mu.Unlock()
	if !picked {
		why = load.room(need)
	}
	hold, err := randomHex()
	if err != nil {
		return none, err
	}
	var held reservation
	fresh := false
	err = i.commit(func(s *state) error {
		if r := s.Reservations[ask.CreateID]; r != nil {
			if r.Machine != id || !same(r.Ask, ask) || !r.CreateBy.Equal(createBy.Time) && !createBy.IsZero() {
				return workerplacement.ErrConflict
			}
			held = *r
			return nil
		}
		e := s.Machines[id]
		if why != "" || !e.assigned() {
			return errors.Join(workerplacement.ErrUnavailable, pinRefused{m.Name, why})
		}
		for other, r := range s.Reservations {
			if r.Ask.Session == ask.Session && r.Ask.Generation < ask.Generation {
				delete(s.Reservations, other)
			}
		}
		held = reservation{
			Machine: id, Ask: ask, IssuedAt: issuedAt, CreateBy: createBy,
			Hold: workerplacement.Hold{Worker: id, Under: placementv1.UnderOrder, Seq: e.OrderSeq, OrderRef: e.OrderRef, ID: hold},
		}
		s.Reservations[ask.CreateID] = &held
		fresh = true
		return nil
	})
	if err != nil {
		return none, err
	}
	if fresh {
		i.mu.Lock()
		defer i.mu.Unlock()
		if at := i.claimed(id, need); at >= 0 {
			i.claims = slices.Delete(i.claims, at, at+1)
		}
	}
	return held, nil
}

// Report is what machine last said it runs and how it is, in the time a
// report holds.
func (i *Issuer) Report(id string) (fleetv1.Report, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	l := i.live[id]
	if l.at.IsZero() || i.cfg.Now().Sub(l.at) > reportLife {
		return fleetv1.Report{}, fmt.Errorf("joined machine %s has not reported in the last %s", id, reportLife)
	}
	return l.report, nil
}

// Assigned is every machine this server's sessions may be made on now.
func (i *Issuer) Assigned() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	var ids []string
	for id, m := range i.st.Machines {
		if m.assigned() {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}
