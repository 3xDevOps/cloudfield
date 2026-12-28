package contextlevel

import (
	"context"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// eventFromSession are the member event kinds whose text is a session's.
var eventFromSession = map[string]bool{"input": true, "question": true, "report": true, "stall": true}

// EventLevel is the level of what a member event of kind on run brings to
// a wake turn. A kind not known here counts as outside.
func (r *Resolver) EventLevel(ctx context.Context, member domain.MemberID, kind string, run *domain.Run) (Seen, error) {
	if run == nil || !eventFromSession[kind] {
		return Seen{Level: Outside, Method: "event:" + kind}, nil
	}
	s, err := r.Tree(ctx, member, Root(run))
	if err != nil {
		return Seen{}, err
	}
	s.Method, s.Ref = "event:"+kind, string(run.ID)
	return s, nil
}
