package sshd

import (
	"cmp"
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerMethod(protocol.MethodPRCheckLog, (*Server).prCheckLog)
	registerMethod(protocol.MethodPRQueue, (*Server).prQueue)
}

func (s *Server) prCheckLog(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.PRCheckLogParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.CheckRunID <= 0 {
		return nil, invalidParams("check_run_id is a check run id from pr.details checks")
	}
	if p.TailBytes < 0 || p.TailBytes > protocol.MaxCheckLogTail {
		return nil, invalidParams("tail_bytes is at most 65536")
	}
	tail := p.TailBytes
	if tail == 0 {
		tail = protocol.DefaultCheckLogTail
	}
	target, perr := s.prTarget(ctx, member, p.PRTarget)
	if perr != nil {
		return nil, perr
	}
	account, l, err := s.cfg.Services.GitHub.MemberCheckLog(ctx, member, target.repository, target.number, p.CheckRunID, tail, target.check)
	if err != nil {
		return nil, prReadError(protocol.MethodPRCheckLog, err)
	}
	out := protocol.PRCheckLogResult{Repository: target.repository, Number: target.number, CheckRunID: l.ID, Name: l.Name, Status: l.Status,
		Conclusion: l.Conclusion, App: l.App, DetailsURL: l.DetailsURL, Title: l.Title, Summary: l.Summary,
		Annotations: make([]protocol.PRAnnotation, 0, len(l.Annotations)), LogTail: l.Log, LogCut: l.LogCut, ReadAs: account.Login, Account: target.account}
	for _, a := range l.Annotations {
		out.Annotations = append(out.Annotations, protocol.PRAnnotation{Path: a.Path, StartLine: a.StartLine, Message: a.Message})
	}
	switch {
	case !l.OnActions:
		out.NoLog = "log not on GitHub Actions"
	case l.LogError != "":
		out.NoLog = "log not read: " + l.LogError
	}
	line, perr := s.prLine(ctx, member, target.repository, target.number)
	if perr != nil {
		return nil, perr
	}
	if line != "" {
		for _, text := range []*string{&out.Title, &out.Summary, &out.LogTail} {
			if *text != "" {
				*text = line
			}
		}
		for i := range out.Annotations {
			out.Annotations[i].Path, out.Annotations[i].Message = "", line
		}
	}
	return out, nil
}

func (s *Server) prQueue(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.PRTarget](raw)
	if perr != nil {
		return nil, perr
	}
	target, perr := s.prTarget(ctx, member, p)
	if perr != nil {
		return nil, perr
	}
	account, q, err := s.cfg.Services.GitHub.MemberMergeQueue(ctx, member, target.repository, target.number, target.check)
	if err != nil {
		return nil, prReadError(protocol.MethodPRQueue, err)
	}
	out := protocol.PRQueueResult{Repository: target.repository, Number: target.number, Head: q.Head, Queued: q.Queued, CanMerge: q.CanMerge,
		Computing: q.Computing, Entries: make([]protocol.PRQueueEntry, 0, len(q.Entries)), EntriesTotal: q.EntriesTotal, ReadAs: account.Login, Account: target.account}
	if q.Removal != nil {
		out.Removal = &protocol.PRQueueRemoval{At: q.Removal.At, Reason: q.Removal.Reason}
	}
	for _, e := range q.Entries {
		title := e.Title
		if title != "" {
			line, perr := s.prLine(ctx, member, target.repository, e.Number)
			if perr != nil {
				return nil, perr
			}
			title = cmp.Or(line, title)
		}
		out.Entries = append(out.Entries, protocol.PRQueueEntry{Position: e.Position, Number: e.Number, State: e.State, EnqueuedAt: e.EnqueuedAt, Title: title})
	}
	return out, nil
}
