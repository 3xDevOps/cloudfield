package push

import (
	"context"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Reader is what a member reads of what a session wrote (carry.Service).
type Reader interface {
	// ReadRun is run as member reads it.
	ReadRun(ctx context.Context, member domain.MemberID, run *domain.Run) domain.Run
	// LineFor is what member reads in place of text run wrote, "" when
	// they read the text.
	LineFor(ctx context.Context, member domain.MemberID, run domain.RunID) string
}

// shown sets n's run, title and body as n's member reads them: a status
// whose reason the session wrote, and a question it asked, read as the
// line in its place.
func (s *Service) shown(ctx context.Context, run *domain.Run, n *need) {
	n.read, n.title = run, RunTitle(run)
	if s.reader == nil {
		return
	}
	read := s.reader.ReadRun(ctx, n.member, run)
	n.read, n.title = &read, RunTitle(&read)
	status := strings.HasPrefix(n.key, string(n.member)+"|status:")
	if line := s.reader.LineFor(ctx, n.member, run.ID); line != "" && (n.question != "" || status && carry.SessionReason(run.Reason, run.Activity)) {
		n.body = line
	}
}

// titleFor is run's title as member reads it.
func (s *Service) titleFor(ctx context.Context, member domain.MemberID, run *domain.Run) string {
	if s.reader == nil {
		return RunTitle(run)
	}
	read := s.reader.ReadRun(ctx, member, run)
	return RunTitle(&read)
}
