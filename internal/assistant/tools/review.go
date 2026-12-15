package tools

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

var reviewDoes = map[string]string{
	protocol.RunReviewComplete: "complete, which closes it",
	protocol.RunReviewLater:    "later, which puts its review off",
	protocol.RunReviewNotYet:   "not yet, which says its work is not finished",
}

// summarizeReview is the card of run.review: the session and what the
// review does to it. The card is stored and pushed as it reads, so the
// session's text and its owner's name pass the text rule first. It names
// when the success it reviews was reported, so an approved card runs on
// that report alone.
func (s *Server) summarizeReview(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunReviewParams](req.Params)
	if err != nil || p.RunID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id is required"}
	}
	does, ok := reviewDoes[p.Action]
	if !ok {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: action must be %q, %q or %q, got %q", req.Method,
			protocol.RunReviewComplete, protocol.RunReviewLater, protocol.RunReviewNotYet, p.Action)}
	}
	run, rpcErr := s.ownedRun(ctx, p.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	c.OtherOwner = firstLine(secretscreen.Text(c.OtherOwner))
	c.Summary = fmt.Sprintf("Mark session %s (%q)%s reviewed: %s", p.RunID, firstLine(secretscreen.Text(runLabel(run))), commaAfter(ownedBy(c)), does)
	if run.Review == string(domain.ReviewReady) && run.ReviewChangedAt != nil {
		c.Summary += "; success reported " + *run.ReviewChangedAt
	}
	return nil
}
