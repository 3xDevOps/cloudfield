package push

import (
	"context"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ownerReads reads everything for owner and the line for anyone else.
type ownerReads struct{ owner domain.MemberID }

func (r ownerReads) ReadRun(_ context.Context, member domain.MemberID, run *domain.Run) domain.Run {
	read := *run
	if member != r.owner {
		read.Title, read.Reason = "Ada's carried session", "the line"
	}
	return read
}

func (r ownerReads) LineFor(_ context.Context, member domain.MemberID, _ domain.RunID) string {
	if member == r.owner {
		return ""
	}
	return "the line"
}

func TestPushReadsAsItsMemberReads(t *testing.T) {
	t.Parallel()
	run := &domain.Run{ID: "run-1", Title: "okapi title", Status: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou,
		Reason: "needs input: okapi question"}
	for _, c := range []struct {
		name        string
		reader      Reader
		member      domain.MemberID
		key         string
		question    string
		title, body string
	}{
		{"no reader", nil, "mem-cy", "status:x", "", "okapi title", "okapi question"},
		{"the owner", ownerReads{"mem-ada"}, "mem-ada", "status:x", "", "okapi title", "okapi question"},
		{"a controller's status", ownerReads{"mem-ada"}, "mem-cy", "status:x", "", "Ada's carried session", "the line"},
		{"a controller's question", ownerReads{"mem-ada"}, "mem-cy", "question:q1", "q1", "Ada's carried session", "the line"},
		{"a server's words", ownerReads{"mem-ada"}, "mem-cy", "input:sudo", "", "Ada's carried session", "Permission requested"},
	} {
		body := "okapi question"
		if c.key == "input:sudo" {
			body = "Permission requested"
		}
		n := &need{key: string(c.member) + "|" + c.key, body: body, member: c.member, question: c.question}
		s := &Service{reader: c.reader}
		s.shown(t.Context(), run, n)
		if n.title != c.title || n.body != c.body || n.read.Title != c.title {
			t.Errorf("%s: title %q body %q run title %q, want %q %q", c.name, n.title, n.body, n.read.Title, c.title, c.body)
		}
	}
}
