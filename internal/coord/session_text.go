package coord

import (
	"cmp"
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// sessionText is how text a carried session wrote reaches the calling
// session in one socket method's result: project reads it there for the
// caller (handleParsed), reads names the handler that reads it so itself,
// and none says why the result holds none. Exactly one is set.
type sessionText struct {
	project func(*Service, context.Context, *carry.Reads, any) (any, error)
	reads   string
	none    string
}

// socketMethods is every method the run socket serves; handleParsed
// serves no other.
var socketMethods = map[string]sessionText{
	protocol.MethodCoordStatus:     {reads: "Status: each peer's task, reason and files (peers.go)"},
	protocol.MethodCoordHookStatus: {reads: "Status: each peer's task, reason and files (peers.go)"},
	protocol.MethodCoordInbox:      {reads: "Inbox: each message by its sending session (mailbox.go)"},
	protocol.MethodCoordQuestion:   {reads: "QuestionRecord: the question and its options by the session that asked it"},
	protocol.MethodMemoryBrief:     {reads: "memory.Service Brief: each session's task and branch (memory/brief.go)"},
	protocol.MethodCoordReport:     {project: (*Service).readResolved},
	protocol.MethodChildStart:      {project: (*Service).readChildren},
	protocol.MethodChildList:       {project: (*Service).readChildren},
	protocol.MethodChildCancel:     {project: (*Service).readChildren},

	protocol.MethodCoordSend:        {none: "names the message the caller sent"},
	protocol.MethodCoordAsk:         {none: "names the question the caller asked"},
	protocol.MethodCoordReply:       {none: "names the reply the caller sent"},
	protocol.MethodCoordWithdraw:    {none: "names the caller's own question"},
	protocol.MethodRunReport:        {none: "answers whether the caller's own turn continues"},
	protocol.MethodRunTerminal:      {none: "returns nothing"},
	protocol.MethodRunBranchName:    {none: "names the caller's own branch"},
	protocol.MethodRunSize:          {none: "the caller's own size, available sizes and limit episodes"},
	protocol.MethodRunSizeSet:       {none: "the session's own request and what would stop in its sandbox"},
	protocol.MethodRunCopyAdd:       {none: "the caller's own working copy"},
	protocol.MethodRunCopyList:      {none: "the caller's own working copies"},
	protocol.MethodRunCopyRemove:    {none: "the branches the caller's own checkout kept"},
	protocol.MethodRunSudo:          {none: "a person's answer to the caller's own request"},
	protocol.MethodMemoryAdd:        {none: "the note the caller wrote, and notes like it, which a carried session cannot write (CarryMail RefuseMemory); what it wrote before its tree was carried stays as written"},
	protocol.MethodMemorySearch:     {none: "team memory, which a carried session cannot write (CarryMail RefuseMemory); what it wrote before its tree was carried stays as written"},
	protocol.MethodMemoryShow:       {none: "team memory, which a carried session cannot write (CarryMail RefuseMemory); what it wrote before its tree was carried stays as written"},
	protocol.MethodKnowledgeList:    {none: "team knowledge, which a carried session cannot write (CarryMail RefuseMemory); what it wrote before its tree was carried stays as written"},
	protocol.MethodKnowledgeSearch:  {none: "team knowledge, which a carried session cannot write (CarryMail RefuseMemory); what it wrote before its tree was carried stays as written"},
	protocol.MethodKnowledgeShow:    {none: "team knowledge, which a carried session cannot write (CarryMail RefuseMemory); what it wrote before its tree was carried stays as written"},
	protocol.MethodKnowledgeWrite:   {none: "the knowledge the caller wrote"},
	protocol.MethodKnowledgePropose: {none: "the proposal the caller made"},
	protocol.MethodChildOptions:     {none: "the limits, accounts and agents the caller may start a subsession on"},
	protocol.MethodChildFetch:       {none: "the ref and commit of the caller's own subsession"},
	protocol.MethodChildDiscard:     {none: "what the kept checkout of the caller's own attached subsession held, of the caller's tree"},
}

func init() {
	for _, m := range developmentMethods {
		socketMethods[m] = sessionText{none: "the caller's own sandbox: its terminals, browser and artifacts"}
	}
	for _, m := range protocol.CarryPRMethods {
		socketMethods[m] = sessionText{none: "the caller's own pull request"}
	}
}

// readResult is result, of method, as the calling session run reads it
// (text.project).
func (s *Service) readResult(ctx context.Context, run domain.RunID, method string, text sessionText, result any) (any, *protocol.Error) {
	if s.cfg.CarriedReads == nil {
		return result, nil
	}
	self, err := s.cfg.Self(ctx, run)
	if err != nil {
		return nil, internalError(method, err)
	}
	out, err := text.project(s, ctx, s.cfg.CarriedReads.Reads(carry.Viewer{Member: self.MemberID, Run: run}), result)
	if err != nil {
		return nil, internalError(method, err)
	}
	return out, nil
}

// readChildren reads in result, child.start's, child.list's or
// child.cancel's, each subsession as the caller reads it (carry.Reads
// WireChild): a detached one is a tree of its own.
func (s *Service) readChildren(ctx context.Context, reads *carry.Reads, result any) (any, error) {
	switch r := result.(type) {
	case protocol.ChildReceipt:
		err := s.readChild(ctx, reads, &r.Child)
		return r, err
	case protocol.Child:
		err := s.readChild(ctx, reads, &r)
		return r, err
	case protocol.ChildListResult:
		for i := range r.Children {
			if err := s.readChild(ctx, reads, &r.Children[i]); err != nil {
				return nil, err
			}
		}
		return r, nil
	}
	return result, nil
}

func (s *Service) readChild(ctx context.Context, reads *carry.Reads, c *protocol.Child) error {
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(c.RunID))
	if errors.Is(err, store.ErrNotFound) {
		run, err = nil, nil
	}
	if err != nil {
		return err
	}
	reads.WireChild(ctx, c, run)
	return nil
}

// readResolved reads in coord.report's result each resolved condition's
// detail, another session's reason or check names a session can write, as
// the caller reads that session.
func (s *Service) readResolved(ctx context.Context, reads *carry.Reads, result any) (any, error) {
	r, ok := result.(protocol.CoordReportResult)
	if !ok {
		return result, nil
	}
	for i, c := range r.Resolved {
		r.Resolved[i].Detail, _ = reads.Text(ctx, domain.RunID(cmp.Or(c.SourceRunID, c.RunID)), c.Detail)
	}
	return r, nil
}
