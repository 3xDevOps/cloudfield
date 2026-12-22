package linkwire

import (
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A worker answers a call for a team whose VMs it holds frozen with
// FAILED_PRECONDITION and one ErrorInfo detail of HeldDomain and
// ReasonTeamHeld. It is no refusal of the call: the controller thaws the
// team on that link and sends the same call again.
const (
	HeldDomain     = "cloudfield.host"
	ReasonTeamHeld = "TEAM_HELD"
)

// TeamHeld is the answer to a call for a team that is held, with message
// as its text.
func TeamHeld(message string) error {
	st := status.New(codes.FailedPrecondition, message)
	marked, err := st.WithDetails(&errdetails.ErrorInfo{Domain: HeldDomain, Reason: ReasonTeamHeld})
	if err != nil {
		return st.Err()
	}
	return marked.Err()
}

// IsTeamHeld reports whether err is a worker's answer that the team is
// held, whatever its text.
func IsTeamHeld(err error) bool {
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.FailedPrecondition {
		return false
	}
	for _, detail := range st.Details() {
		if info, isInfo := detail.(*errdetails.ErrorInfo); isInfo && info.GetDomain() == HeldDomain && info.GetReason() == ReasonTeamHeld {
			return true
		}
	}
	return false
}
