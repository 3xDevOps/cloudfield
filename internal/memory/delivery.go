package memory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// KnowledgeDelivery is the newest context pack session p.RunID was given,
// as reader may see it: nothing but the switch while its workspace's
// knowledge switch is off, only the lines reader may read, and, when asked
// for, the pack's text only for the workspace's admins and for the member
// it was resolved for, each when they may read every line
// (docs/privacy.md). For a reader the pack was not made for, a
// member-scope item, or one no longer stored, leaves no line and no
// count, and a member-scope item keeps the text from them, admins too. A
// pack recorded before deliveries named their member goes to the
// session's owner only while it was never handed off.
func (s *Service) KnowledgeDelivery(ctx context.Context, reader domain.MemberID, p protocol.KnowledgeDeliveryParams) (protocol.KnowledgeDeliveryResult, error) {
	const method = protocol.MethodKnowledgeDelivery
	if p.RunID == "" {
		return protocol.KnowledgeDeliveryResult{}, invalid(method, "run_id is required")
	}
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
	if err != nil {
		return protocol.KnowledgeDeliveryResult{}, fail(method, err)
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, run.WorkspaceID)
	if err != nil {
		return protocol.KnowledgeDeliveryResult{}, fail(method, err)
	}
	if !ws.Knowledge {
		return protocol.KnowledgeDeliveryResult{}, nil
	}
	out := protocol.KnowledgeDeliveryResult{SwitchedOn: true}
	latest, err := s.cfg.Store.LatestKnowledgeDelivery(ctx, run.ID)
	if err != nil {
		return protocol.KnowledgeDeliveryResult{}, fail(method, err)
	}
	if latest == nil {
		return out, nil
	}
	d, err := s.cfg.Store.GetKnowledgeDelivery(ctx, latest.ID)
	if err != nil {
		return protocol.KnowledgeDeliveryResult{}, fail(method, err)
	}
	handedOff, err := s.cfg.Store.RunHandedOff(ctx, run.ID)
	if err != nil {
		return protocol.KnowledgeDeliveryResult{}, fail(method, err)
	}
	member, err := s.cfg.Store.GetMember(ctx, reader)
	if err != nil {
		return protocol.KnowledgeDeliveryResult{}, fail(method, err)
	}
	reach, err := s.reach(ctx, reader)
	if err != nil {
		return protocol.KnowledgeDeliveryResult{}, fail(method, err)
	}
	view := &protocol.KnowledgeDelivery{Seq: d.Seq, Event: string(d.Event), Channel: d.Channel, CreatedAt: d.CreatedAt.UTC().Format(time.RFC3339),
		FileState: string(d.File), FileError: d.FileError, Purged: d.Purged, Lines: []protocol.KnowledgeDeliveryLine{}}
	view.State, view.StateReason = deliveryState(d)
	// The section shows what the route gave the agent or, for an open
	// that reached none, the whole pack it recorded.
	form, text := store.KnowledgeFormInline, d.InlineBody
	if d.Unreached {
		form, text = store.KnowledgeFormFile, d.Body
	}
	given := d.Member != "" && reader == d.Member || d.Member == "" && !handedOff && reader == run.MemberID
	var named []domain.MemberID
	var versions []*store.KnowledgeVersion
	anothers := false
	for _, l := range d.Lines {
		if l.Form != form {
			continue
		}
		line := protocol.KnowledgeDeliveryLine{ID: l.ItemID, Version: l.Version, Block: l.Block, Shown: l.Shown, Why: l.Why, HeldBack: heldBack(l)}
		var v *store.KnowledgeVersion
		if l.RunID != "" {
			line.ID, line.Session = string(l.RunID), true
			line.Title, err = s.sessionTitle(ctx, l.RunID, reach)
		} else {
			v, line.Kind, line.Removed, err = s.deliveredVersion(ctx, run.WorkspaceID, l, given, reach)
		}
		switch {
		case errors.Is(err, errAnothersOwn):
			anothers = true
			continue
		case errors.Is(err, errGone):
			continue
		case errors.Is(err, store.ErrNotFound):
			view.Unreadable++
			continue
		case err != nil:
			return protocol.KnowledgeDeliveryResult{}, fail(method, err)
		}
		if v != nil {
			line.Title, line.AuthorSession, line.Harness, line.Model = v.Title, string(v.RunID), v.Harness, v.Model
			named = append(named, v.ApprovedBy, v.AuthorID)
		}
		if line.HeldBack != "" && l.Block == "authority" && !badGlob(l.Why) {
			view.Overflow++
			if l.Shown == "omitted" {
				view.CountedOnly++
			}
		}
		versions = append(versions, v)
		view.Lines = append(view.Lines, line)
	}
	names, err := s.cfg.Store.MemberNames(ctx, named)
	if err != nil {
		return protocol.KnowledgeDeliveryResult{}, fail(method, err)
	}
	for i, v := range versions {
		if v == nil {
			continue
		}
		if v.ApprovedBy != "" {
			view.Lines[i].ApprovedBy = name(names[v.ApprovedBy], string(v.ApprovedBy))
		}
		if v.AuthorID != "" {
			view.Lines[i].Author = name(names[v.AuthorID], string(v.AuthorID))
		}
	}
	admin := adminIn(member, run.WorkspaceID)
	withheld := !given && (!admin || anothers)
	switch {
	case d.Purged:
	case withheld && handedOff && d.Member != "":
		view.TextWithheld = protocol.KnowledgeTextMadeForAnother
	case withheld && handedOff:
		view.TextWithheld = protocol.KnowledgeTextHandedOff
	case withheld:
		view.TextWithheld = protocol.KnowledgeTextNotOwner
	case view.Unreadable > 0:
		view.TextWithheld = protocol.KnowledgeTextUnreadable
	case p.Text:
		view.Text = text
	}
	out.Delivery = view
	return out, nil
}

// A member-scope item in a pack belongs to the member the pack was made
// for, whatever its scope names now: the resolver puts in no other.
// errAnothersOwn is such an item read by someone else, and errGone an item
// no longer stored, which may have been one.
var (
	errAnothersOwn = errors.New("another member's own item")
	errGone        = errors.New("an item no longer stored")
)

// deliveredVersion is the version line names, as reader reaches it, and
// its item's kind; given is whether the pack was made for reader. Its
// scope is read before reader's reach, so another member's own item is
// errAnothersOwn and a missing item errGone wherever it lay. For the
// pack's member a missing item, and for anyone an item they cannot read,
// is store.ErrNotFound; a version no longer stored of an item reader
// reads is removed.
func (s *Service) deliveredVersion(ctx context.Context, ws domain.WorkspaceID, l store.KnowledgePackLine, given bool, reach []domain.WorkspaceID) (*store.KnowledgeVersion, string, bool, error) {
	item, _, err := s.cfg.Store.GetKnowledge(ctx, ws, l.ItemID, nil)
	switch {
	case errors.Is(err, store.ErrNotFound) && !given:
		return nil, "", false, errGone
	case err != nil:
		return nil, "", false, err
	case item.ScopeKind == store.KnowledgeScopeMember && !given:
		return nil, "", false, errAnothersOwn
	}
	item, versions, err := s.cfg.Store.GetKnowledge(ctx, ws, l.ItemID, reach)
	if err != nil {
		return nil, "", false, err
	}
	i := slices.IndexFunc(versions, func(v *store.KnowledgeVersion) bool { return v.Version == l.Version })
	if i < 0 {
		return nil, kindOf(item), true, nil
	}
	return versions[i], kindOf(item), false, nil
}

// sessionTitle is the first line of session id's task, store.ErrNotFound
// when reader does not reach every workspace it mounts.
func (s *Service) sessionTitle(ctx context.Context, id domain.RunID, reach []domain.WorkspaceID) (string, error) {
	r, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return "", err
	}
	if reach != nil && slices.ContainsFunc(append([]domain.WorkspaceID{r.WorkspaceID}, r.ExtraWorkspaces()...),
		func(ws domain.WorkspaceID) bool { return !slices.Contains(reach, ws) }) {
		return "", store.ErrNotFound
	}
	title, _, _ := strings.Cut(strings.TrimSpace(r.Task), "\n")
	return title, nil
}

// deliveryState is whether d reached its session's agent, and why not
// when the first message it waited for never carried it.
func deliveryState(d *store.KnowledgeDelivery) (string, string) {
	switch {
	case d.File == store.KnowledgeFileFailed || d.FileError != "":
		return protocol.KnowledgeWriteFailed, ""
	case d.File != store.KnowledgeFileWritten:
		return protocol.KnowledgeNotWritten, ""
	case d.FirstMessage == store.KnowledgeFirstMessageWaiting:
		return protocol.KnowledgeFirstMessage, ""
	case d.FirstMessage == store.KnowledgeFirstMessageNotGiven:
		return protocol.KnowledgeNotGiven, d.FirstMessageReason
	case d.Unreached:
		return protocol.KnowledgeNotReached, ""
	}
	return protocol.KnowledgeGiven, ""
}

// heldBack is why line was not given in full, "" when it was: over the
// authority budget (named by id, or only counted), a path glob the
// resolver refused, or past the reference block's budget.
func heldBack(l store.KnowledgePackLine) string {
	switch {
	case l.Shown == "indexed":
		return "id only"
	case l.Shown != "omitted":
		return ""
	case l.Block != "authority":
		return "did not fit the reference block"
	case badGlob(l.Why):
		return l.Why
	}
	return "counted only: the pack did not name its id"
}

// badGlob is the why the resolver gives a path rule whose glob it refused
// (checkGlob).
func badGlob(why string) bool {
	return strings.HasSuffix(why, doublestar.ErrBadPattern.Error())
}
