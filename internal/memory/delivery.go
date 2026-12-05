package memory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// KnowledgeDelivery is the newest context pack session p.RunID was given,
// as reader may see it: nothing but the switch while its workspace's
// knowledge switch is off, only the lines reader may read, and the pack's
// text only for the member it was resolved for and the workspace's admins
// when they may read every line, as the brief of another member is an
// admin's to read (docs/privacy.md).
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
	givenTo, err := s.cfg.Store.HandedOffFrom(ctx, run.ID, d.CreatedAt)
	if err != nil {
		return protocol.KnowledgeDeliveryResult{}, fail(method, err)
	}
	if givenTo == "" {
		givenTo = run.MemberID
	}
	member, err := s.cfg.Store.GetMember(ctx, reader)
	if err != nil {
		return protocol.KnowledgeDeliveryResult{}, fail(method, err)
	}
	reach, err := s.reach(ctx, reader)
	if err != nil {
		return protocol.KnowledgeDeliveryResult{}, fail(method, err)
	}
	view := &protocol.KnowledgeDelivery{Seq: d.Seq, Event: string(d.Event), Channel: d.Channel, GivenTo: string(givenTo),
		CreatedAt: d.CreatedAt.UTC().Format(time.RFC3339), Purged: d.Purged, Lines: []protocol.KnowledgeDeliveryLine{}}
	var named []domain.MemberID
	var versions []*store.KnowledgeVersion
	for _, l := range d.Lines {
		line := protocol.KnowledgeDeliveryLine{ID: l.ItemID, Version: l.Version, Block: l.Block, Shown: l.Shown, Why: l.Why, HeldBack: heldBack(l)}
		if line.HeldBack != "" && l.Block == "authority" && !badGlob(l.Why) {
			view.Overflow++
		}
		var v *store.KnowledgeVersion
		if l.RunID != "" {
			line.ID, line.Session = string(l.RunID), true
			line.Title, err = s.sessionTitle(ctx, l.RunID, reach)
		} else {
			v, line.Kind, line.Removed, err = s.deliveredVersion(ctx, run.WorkspaceID, l, reach)
		}
		switch {
		case errors.Is(err, store.ErrNotFound):
			view.Unreadable++
			continue
		case err != nil:
			return protocol.KnowledgeDeliveryResult{}, fail(method, err)
		}
		if v != nil {
			line.Title, line.AuthorSession, line.Harness = v.Title, string(v.RunID), v.Harness
			named = append(named, v.ApprovedBy, v.AuthorID)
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
	if !d.Purged {
		if (reader == givenTo || adminIn(member, run.WorkspaceID)) && view.Unreadable == 0 {
			view.Text = d.Body
		} else {
			view.TextWithheld = true
		}
	}
	out.Delivery = view
	return out, nil
}

// deliveredVersion is the version line names, as reader reaches it, and
// its item's kind. An item reader cannot read is store.ErrNotFound; a
// version no longer stored of an item reader reads is removed.
func (s *Service) deliveredVersion(ctx context.Context, ws domain.WorkspaceID, l store.KnowledgePackLine, reach []domain.WorkspaceID) (*store.KnowledgeVersion, string, bool, error) {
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

// heldBack is why line was not given in full, "" when it was: over the
// authority budget (named by id, or only counted), a path glob the
// resolver refused, or past the reference block's budget.
func heldBack(l store.KnowledgePackLine) string {
	switch {
	case l.Shown == "indexed":
		return "over budget: named by id"
	case l.Shown != "omitted":
		return ""
	case l.Block != "authority":
		return "over budget: did not fit"
	case badGlob(l.Why):
		return l.Why
	}
	return "over budget: counted only"
}

// badGlob is the why the resolver gives a path rule whose glob it refused
// (checkGlob).
func badGlob(why string) bool {
	return strings.HasSuffix(why, doublestar.ErrBadPattern.Error())
}
