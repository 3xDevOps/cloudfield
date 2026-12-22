package fleetsession

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// BindFence has the session path keep f, which freezes one team's VMs
// when this machine loses that team's controller. It is called before a
// link opens. Each team is watched from when its controller's first link
// opens, a link's Guard tells f of the heartbeats its controller answered,
// and a controller's thaw lifts its own team's fence and no other. An
// operation on a VM is refused while its team is held. Without a fence no
// link has a Guard and no controller thaws anything.
func (s *Sessions) BindFence(f *workercheck.Fence) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fence = f
}

func (s *Sessions) fenced() *workercheck.Fence {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fence
}

// Recover holds and freezes every team with a VM here, at the start of a
// machine whose VMs may have outlived its service: each stays held until
// its own controller thaws it on a link. The caller lets no VM run before
// it returned nil.
func (s *Sessions) Recover(ctx context.Context) error {
	f := s.fenced()
	if f == nil {
		return errors.New("fleet sessions: this machine has no fence to hold its teams' VMs with")
	}
	var teams []teamkey.Key
	for _, team := range s.worker.Teams() {
		teams = append(teams, teamkey.Key(team))
	}
	return f.Recover(ctx, teams, time.Now())
}

// fenceEvery is how often the fence is moved to where the time puts it.
const fenceEvery = time.Second

// KeepFence moves the fence every fenceEvery until ctx ends: a team whose
// controller answered nothing for long enough opens no new connection,
// and then is frozen. It calls moved after each move that left no team's
// fence failing, so what stops every VM of the machine when the fence no
// longer works can tell that it does. It returns at once on a machine
// with no fence.
func (s *Sessions) KeepFence(ctx context.Context, moved func()) {
	f := s.fenced()
	if f == nil {
		return
	}
	tick := time.NewTicker(fenceEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if err := f.Tick(ctx, now); err != nil {
				if ctx.Err() == nil {
					slog.Warn("fleet sessions: a team's fence did not move", "error", err)
				}
				continue
			}
			moved()
		}
	}
}

// LinkGuard tells the machine's fence what the controller of one link
// answers. It has the methods of a hostlink.Guard, for the connection the
// link came on, and acts on the link's team alone.
type LinkGuard struct {
	sessions *Sessions
	fence    *workercheck.Fence
	link     *workercheck.Link
	number   uint64
}

// Guard is the LinkGuard of l, a link Dialed.Open returned. A machine with
// no fence has none: its caller serves nothing on the link's connection.
func (s *Sessions) Guard(l *workercheck.Link) (*LinkGuard, error) {
	f := s.fenced()
	switch {
	case f == nil:
		return nil, errors.New("fleet sessions: this machine has no fence, and serves no link without one")
	case l == nil || !s.worker.Current(l):
		return nil, workercheck.ErrLinkClosed
	}
	return &LinkGuard{sessions: s, fence: f, link: l, number: s.guards.Add(1)}, nil
}

// Up is nil while the link is open. The team is watched since the link
// opened, so its timer does not start again here.
func (g *LinkGuard) Up() error {
	if !g.sessions.worker.Current(g.link) {
		return workercheck.ErrLinkClosed
	}
	return nil
}

// Answered records a heartbeat the link's controller answered. One from a
// link that ended is not counted, and ends the connection. A team that is
// held stays held: only its controller's thaw lifts that.
func (g *LinkGuard) Answered() error {
	if !g.sessions.worker.Current(g.link) {
		return workercheck.ErrLinkClosed
	}
	return g.fence.Heartbeat(g.link.Team, time.Now(), false)
}

// Down changes nothing: the fence counts the silence itself, so a team
// with another link, or one that links again in time, is not frozen.
func (*LinkGuard) Down() {}

// Unconfirmed is empty: the fence keeps a freeze it could not confirm
// owed, and cuts the team's taps meanwhile.
func (*LinkGuard) Unconfirmed() string { return "" }

// Link numbers this guard among those of the machine since its start.
func (g *LinkGuard) Link() uint64 { return g.number }

// during marks an operation on one of team's VMs as in flight at the
// fence, and returns what ends it. A machine with no fence marks nothing.
// A team that is held is refused: its controller thaws it first.
func (r *Residents) during(team teamkey.Key) (done func(), err error) {
	f := r.sessions.fenced()
	if f == nil {
		return func() {}, nil
	}
	if done, err = f.Begin(team); err != nil {
		return nil, ErrTeamHeld
	}
	return done, nil
}

// ErrTeamHeld answers an operation on a VM of a team that is held at the
// machine's fence. It is no refusal of the call: the team's controller
// thaws the team and sends the same call again.
var ErrTeamHeld = status.Error(codes.FailedPrecondition, "the team's VMs are held on this machine until its controller thaws them")

// TeamHeld reports whether err is ErrTeamHeld, as this machine returned it
// or as it reads once a call carried it back to the team's controller.
func TeamHeld(err error) bool {
	held, answered := status.FromError(err)
	want, _ := status.FromError(ErrTeamHeld)
	return err != nil && answered && held.Code() == want.Code() && held.Message() == want.Message()
}

// Group thaws, or reads the state of, the VMs of the team of ctx's link,
// at the machine's fence: a thaw lifts that team's fence, on a link the
// checks hold open at the team's epoch, and no other team's. No
// controller freezes anything: the fence does, when the team's controller
// falls silent. A machine with no fence answers every action as not
// implemented.
func (r *Residents) Group(ctx context.Context, req *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	if _, err := r.sessions.Team(ctx); err != nil {
		return nil, refused(err)
	}
	l, _ := ctx.Value(linkKey{}).(*workercheck.Link)
	f := r.sessions.fenced()
	action := req.GetAction()
	if f == nil || action != "thaw" && action != "state" {
		return nil, status.Error(codes.Unimplemented, "this machine's VMs are no one controller's to freeze, thaw or read as a group")
	}
	if action == "thaw" {
		if err := f.Thaw(r.sessions.worker, l, r.now()); err != nil {
			slog.Warn("fleet sessions: a team's VMs are not thawed", "team", l.Team, "error", err)
			return nil, status.Error(codes.Unavailable, "this machine could not thaw the team's VMs")
		}
	}
	state := f.State(l.Team)
	return &hostpb.GroupReply{Frozen: state == workercheck.FenceHeld, Fenced: state != workercheck.FenceOpen}, nil
}
