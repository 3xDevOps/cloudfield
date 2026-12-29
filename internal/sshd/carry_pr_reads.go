package sshd

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// prReads is h, a run.pr.* method on the session its run_id names, with
// its result read as the caller reads that session (readPR).
func prReads(h methodHandler) methodHandler {
	return func(s *Server, ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
		result, perr := h(s, ctx, member, raw)
		reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
		if perr != nil || reads == nil {
			return result, perr
		}
		p, perr := decodeParams[protocol.RunIDParams](raw)
		if perr != nil {
			return nil, perr
		}
		run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
		if err != nil {
			return nil, rpcError(err)
		}
		line := reads.Line(ctx, run.ID)
		switch r := result.(type) {
		case protocol.RunPRStatusResult:
			readPR(ctx, reads, run, line, r.PullRequest)
		case protocol.RunPRCreateResult:
			readPR(ctx, reads, run, line, r.PullRequest)
		case protocol.RunPRMergeResult:
			readPR(ctx, reads, run, line, r.PullRequest)
		case protocol.RunPRFeedbackResult:
			readPR(ctx, reads, run, line, r.PullRequest)
			if line != "" {
				for i := range r.Comments {
					r.Comments[i].Body = line
				}
				for i := range r.Reviews {
					r.Reviews[i].Body = line
				}
				for i := range r.ReviewComments {
					r.ReviewComments[i].Body, r.ReviewComments[i].DiffHunk = line, ""
				}
			}
		}
		return result, nil
	}
}

// readPR puts in pr, a pull request run opened, the line in place of its
// title when the reader does not read run's text (line), and its head and
// base branches as the reader reads them (carry.Reads Head and PRBase).
func readPR(ctx context.Context, reads *carry.Reads, run *domain.Run, line string, pr *protocol.RunPullRequest) {
	if pr == nil {
		return
	}
	if line != "" && pr.Title != "" {
		pr.Title = line
	}
	pr.HeadBranch = reads.Head(ctx, run, pr.HeadBranch)
	pr.BaseBranch = reads.PRBase(ctx, run, pr.BaseBranch)
}

// prLine is the line the caller of a pr.* read reads in place of what
// pull request number of repository holds, its title, files and CI
// output, when a session whose text it does not read recorded it; ""
// when it reads them.
func (s *Server) prLine(ctx context.Context, member domain.MemberID, repository string, number int) (string, *protocol.Error) {
	reads := s.cfg.Carry.Reads(carryViewer(ctx, member))
	if reads == nil {
		return "", nil
	}
	runs, err := s.cfg.Store.PullRequestRuns(ctx, repository, number)
	if err != nil {
		return "", rpcError(err)
	}
	for _, run := range runs {
		if line := reads.Line(ctx, run); line != "" {
			return line, nil
		}
	}
	return "", nil
}
