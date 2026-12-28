package tools

import (
	"context"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// reviewCards are the card's words per action: the verb before the
// session and what follows it and its owner.
var reviewCards = map[string]struct{ verb, does string }{
	protocol.RunReviewComplete: {"Mark session", " complete, which closes it"},
	protocol.RunReviewLater:    {"Put off the review of session", ""},
	protocol.RunReviewNotYet:   {"Mark session", " not finished"},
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
	card, ok := reviewCards[p.Action]
	if !ok {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: action must be %q, %q or %q, got %q", req.Method,
			protocol.RunReviewComplete, protocol.RunReviewLater, protocol.RunReviewNotYet, p.Action)}
	}
	run, rpcErr := s.ownedRun(ctx, p.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	c.OtherOwner = firstLine(secretscreen.Text(c.OtherOwner))
	owner := ownedBy(c)
	if card.does != "" {
		owner = commaAfter(owner)
	}
	c.Summary = fmt.Sprintf("%s %s (%q)%s%s", card.verb, p.RunID, firstLine(secretscreen.Text(runLabel(run))), owner, card.does)
	if run.Review == string(domain.ReviewReady) && run.ReviewChangedAt != nil {
		reported := *run.ReviewChangedAt
		if at, err := time.Parse(time.RFC3339, reported); err == nil {
			reported = at.UTC().Format("2 Jan 15:04:05 UTC")
		}
		c.Summary += "; success reported " + reported
	}
	return nil
}
