package sshd

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodRunCleanupList, (*Server).runCleanupList)
	registerMethod(protocol.MethodRunCleanupEstimate, (*Server).runCleanupEstimate)
}

// The controller must establish that a recovery copy survives removal.
// A worker release receipt only proves the copy on this controller.
type cleanupController interface {
	CleanupObjects() *artifact.Folder
	CleanupEvidence(context.Context, domain.MemberID, domain.RunID) store.CleanupEvidence
}

type cleanupPreviews map[domain.MemberID]cleanupSnapshot

type cleanupSnapshot struct {
	revision string
	expires  time.Time
	preview  store.CleanupPreview
}

func (s *Server) offersCleanup(ctx context.Context) bool {
	_, _, ok := s.cleanupSource(ctx)
	return ok
}

func (s *Server) cleanupSource(ctx context.Context) (*store.DB, cleanupController, bool) {
	db, _ := s.cfg.Store.(*store.DB)
	controller, _ := s.cfg.Runs.(cleanupController)
	return db, controller, signInsInPerson(ctx) && db != nil && controller != nil && controller.CleanupObjects() != nil
}

func (s *Server) cleanupCheck(ctx context.Context, controller cleanupController, member domain.MemberID) func(domain.RunID) store.CleanupEvidence {
	return func(id domain.RunID) store.CleanupEvidence {
		_, actor, perr := s.ownFinished(ctx, member, id)
		if perr != nil {
			return store.CleanupEvidence{}
		}
		target, err := resolveRunTarget(ctx, s.cfg.Store, id)
		if err != nil || permissions.Check(permissions.Kill, actor, target) != nil {
			return store.CleanupEvidence{}
		}
		return controller.CleanupEvidence(ctx, member, id)
	}
}

func (s *Server) runCleanupList(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	db, controller, ok := s.cleanupSource(ctx)
	if !ok {
		return nil, rpcError(store.ErrCleanupUnavailable)
	}
	runs, err := db.ListRunsByMember(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	preview, err := db.PreviewCleanup(ctx, member, int64(len(runs))+1, 0, s.cleanupCheck(ctx, controller, member), controller.CleanupObjects())
	if err != nil {
		return nil, rpcError(err)
	}
	actor, err := resolveActor(ctx, db, member)
	if err != nil {
		return nil, rpcError(err)
	}
	out := protocol.RunCleanupList{Revision: rand.Text(), Sessions: []protocol.RunCleanupSession{}}
	eligible := make(map[domain.RunID]bool, len(preview.Runs))
	for _, id := range preview.Runs {
		eligible[id] = true
	}
	for _, run := range runs {
		if run.MemberID != member || !reachesRun(actor, run) {
			continue
		}
		row := protocol.RunCleanupSession{ID: string(run.ID), Title: cmp.Or(strings.TrimSpace(run.ChildPurpose), push.RunTitle(run)), LastUsed: run.CreatedAt}
		if run.LastUsedAt != nil {
			row.LastUsed = *run.LastUsedAt
		}
		switch {
		case !run.Status.Terminal():
			row.HeldReason = "Still running"
		case run.Protected:
			row.HeldReason = "Protected"
		case !eligible[run.ID]:
			row.HeldReason = "Held"
		}
		out.Sessions = append(out.Sessions, row)
	}
	slices.SortFunc(out.Sessions, func(a, b protocol.RunCleanupSession) int {
		return cmp.Or(a.LastUsed.Compare(b.LastUsed), cmp.Compare(a.ID, b.ID))
	})
	var shown []domain.RunID
	for _, row := range out.Sessions {
		if row.HeldReason == "" {
			shown = append(shown, domain.RunID(row.ID))
		}
	}
	if !slices.Equal(shown, preview.Runs) {
		return nil, rpcError(store.ErrCleanupUnavailable)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cleanupPreviews == nil {
		s.cleanupPreviews = make(cleanupPreviews)
	}
	s.cleanupPreviews[member] = cleanupSnapshot{out.Revision, time.Now().Add(10 * time.Minute), preview}
	return out, nil
}

func (s *Server) runCleanupEstimate(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	db, controller, ok := s.cleanupSource(ctx)
	if !ok {
		return nil, rpcError(store.ErrCleanupUnavailable)
	}
	p, perr := decodeParams[protocol.RunCleanupEstimateParams](raw)
	if perr != nil {
		return nil, perr
	}
	s.mu.Lock()
	snap := s.cleanupPreviews[member]
	s.mu.Unlock()
	if p.Revision != snap.revision || !time.Now().Before(snap.expires) ||
		p.TargetBytes < 0 || (p.TargetBytes > 0) == (p.IDs != nil) {
		return nil, rpcError(store.ErrCleanupUnavailable)
	}
	var ids []domain.RunID
	if p.TargetBytes > 0 {
		ids = snap.preview.OldestForBytes(p.TargetBytes)
	} else {
		for _, id := range p.IDs {
			ids = append(ids, domain.RunID(id))
		}
	}
	selection, err := db.ReviewCleanup(ctx, member, snap.preview, ids, s.cleanupCheck(ctx, controller, member), controller.CleanupObjects())
	if err != nil {
		return nil, rpcError(err)
	}
	if !slices.Equal(selection.Runs, ids) {
		return nil, rpcError(store.ErrCleanupUnavailable)
	}
	out := protocol.RunCleanupEstimate{ReclaimableBytes: *selection.EstimatedBytesAfterGC}
	for _, id := range ids {
		out.IDs = append(out.IDs, string(id))
	}
	return out, nil
}
