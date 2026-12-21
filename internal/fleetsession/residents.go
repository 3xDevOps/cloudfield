package fleetsession

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// Residents answers a controller's Host calls on a machine of a fleet, for
// the VMs the worker's checks record as that controller's: those of its
// link's team that its link's controller made. It reads nothing of who
// calls from the request.
//
// An egress list is set for the generation the checks record and no
// other, and a list gives the controller's VMs of the recorded generation
// and reads nothing else of the machine. A session of another team, of the team's
// other controller and one nobody has are refused alike. The machine's
// group is not one controller's to freeze, thaw or read, and no call that
// makes, starts or changes a VM is taken yet.
type Residents struct {
	hostpb.UnimplementedHostServer
	sessions *Sessions
	teams    *hostvm.Teams
}

// Residents is the Host service over teams, which is hostvm.NewTeams with
// s.Team as its identity.
func (s *Sessions) Residents(teams *hostvm.Teams) *Residents {
	return &Residents{sessions: s, teams: teams}
}

var errNoSession = status.Error(codes.NotFound, "no such session")

// errUnread stands for the machine's own reason, which names its paths:
// they are no controller's to read.
var errUnread = status.Error(codes.Unavailable, "this machine cannot read one of the controller's VMs")

// refused is the answer to a call the session path does not take from
// ctx's link.
func refused(err error) error {
	return status.Errorf(codes.PermissionDenied, "this link speaks for no team: %v", err)
}

func (r *Residents) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if _, err := r.sessions.Team(ctx); err != nil {
		return nil, refused(err)
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused, Error: "this machine takes no call on a VM from a team's controller yet"}, nil
}

func (r *Residents) Egress(ctx context.Context, req *hostpb.EgressRequest) (*hostpb.EgressReply, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return nil, refused(err)
	}
	record, err := r.sessions.worker.VM(l, req.GetRunId())
	switch {
	case errors.Is(err, workercheck.ErrNoSuchSession):
		return nil, errNoSession
	case err != nil:
		return nil, refused(err)
	case req.GetGeneration() != record.Generation:
		return nil, status.Errorf(codes.FailedPrecondition, "the session is at generation %d here, not %d", record.Generation, req.GetGeneration())
	}
	reply, err := r.teams.Egress(ctx, req)
	if status.Code(err) == codes.Unavailable {
		return nil, errUnread
	}
	return reply, err
}

func (r *Residents) List(ctx context.Context, _ *hostpb.ListRequest) (*hostpb.ListReply, error) {
	l, err := r.sessions.link(ctx)
	if err != nil {
		return nil, refused(err)
	}
	records, err := r.sessions.worker.List(l)
	if err != nil {
		return nil, refused(err)
	}
	generations := map[string]int64{}
	for _, record := range records {
		generations[record.Session] = record.Generation
	}
	vms, err := r.teams.Sessions(ctx, generations)
	if err != nil {
		return nil, errUnread
	}
	return &hostpb.ListReply{Vms: vms}, nil
}

func (r *Residents) Group(ctx context.Context, _ *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	if _, err := r.sessions.Team(ctx); err != nil {
		return nil, refused(err)
	}
	return nil, status.Error(codes.Unimplemented, "this machine's VMs are no one controller's to freeze, thaw or read as a group")
}
