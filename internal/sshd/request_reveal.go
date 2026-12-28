package sshd

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
)

// revealRequest closes the pick of run's permission request as member's
// answer option. Only the session owner's own answer from their own
// client is the person's; one through the Assistant or a connector is
// theirs. An answer that also turned on Always allow is vouched for by
// it. The answer has already reached the agent, so a failure here is
// logged, not returned.
func (s *Server) revealRequest(ctx context.Context, member domain.MemberID, run domain.RunID, request, option string, always bool) {
	ctx = context.WithoutCancel(ctx)
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		slog.Warn("sshd: the answer stands; its pick was not revealed", "run", run, "request", request, "error", err)
		return
	}
	c := shadow.Close{As: "answered", Answer: option, At: time.Now().UTC()}
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	switch {
	case fromAssistant(ctx):
		c.Actor = shadow.ActorAssistant
	case id.connector != "":
		c.Actor = shadow.ActorConnector
	case member == r.MemberID:
		c.Actor = shadow.ActorPerson
	}
	if always {
		c.Voucher = "always:" + string(member)
	}
	if err := s.cfg.Store.RevealPick(ctx, r.MemberID, shadow.PermissionItem(run, request), c); err != nil {
		slog.Warn("sshd: the answer stands; its pick was not revealed", "run", run, "request", request, "error", err)
	}
}

// answeredLookback is how many of run's newest items revealAnswered reads
// for the answer of a request.
const answeredLookback = 256

// revealAnswered closes the pick of run's request, already answered, as
// the answer its item records. Who gave that answer is not recorded, so it
// is not the person's. A pick revealed before stays as it is.
func (s *Server) revealAnswered(ctx context.Context, run domain.RunID, request string) {
	ctx = context.WithoutCancel(ctx)
	page, err := s.cfg.Runs.ACPHistory(run, 0, answeredLookback)
	if err != nil {
		slog.Warn("sshd: the answered request's pick was not revealed", "run", run, "request", request, "error", err)
		return
	}
	for _, it := range slices.Backward(page.Items) {
		if it.Kind != acphost.KindRequest || it.Request == nil || it.Request.ID != request || it.Request.Status != acphost.RequestAnswered {
			continue
		}
		r, err := s.cfg.Store.GetRun(ctx, run)
		if err == nil {
			err = s.cfg.Store.RevealPick(ctx, r.MemberID, shadow.PermissionItem(run, request),
				shadow.Close{As: "answered", Answer: it.Request.Answer, At: time.Now().UTC()})
		}
		if err != nil {
			slog.Warn("sshd: the answered request's pick was not revealed", "run", run, "request", request, "error", err)
		}
		return
	}
}
