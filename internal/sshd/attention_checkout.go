package sshd

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// checkoutRefused is the refusal of run's checkout that stops its diff, as
// its record carries it, since the time the store keeps; nil while none
// does.
func (s *Server) checkoutRefused(ctx context.Context, run domain.RunID) *protocol.RunCheckoutRefused {
	refused, ok, err := s.cfg.Store.CheckoutRefusal(ctx, run)
	if err != nil {
		slog.Warn("sshd: read a session's checkout refusal", "run", run, "error", err)
	}
	if !ok {
		return nil
	}
	return &protocol.RunCheckoutRefused{Since: since(&refused.Since), Error: refused.Error, Reported: refused.Reported}
}

// keptRuns are the ended sessions with a checkout-kept row a person
// settles.
func (s *Server) keptRuns(ctx context.Context) ([]*domain.Run, error) {
	rows, err := s.cfg.Store.ListPublishRefusals(ctx, "")
	if err != nil {
		return nil, err
	}
	var runs []*domain.Run
	for _, row := range rows {
		if row.Outcome != domain.PublishCheckoutKept || slices.ContainsFunc(runs, func(r *domain.Run) bool { return r.ID == row.Run }) {
			continue
		}
		run, getErr := s.cfg.Store.GetRun(ctx, row.Run)
		if errors.Is(getErr, store.ErrNotFound) {
			continue
		}
		if getErr != nil {
			return nil, getErr
		}
		if !run.Status.Terminal() {
			continue
		}
		under, underErr := store.KeptUnder(ctx, s.cfg.Store, run)
		if underErr != nil {
			return nil, underErr
		}
		if under.Status.Terminal() {
			runs = append(runs, run)
		}
	}
	return runs, nil
}

// keptItems adds to items the row of each of kept in ws that member owns
// and reaches, unarchived, while the server keeps its checkout: in place of
// its ended or ready row.
func (s *Server) keptItems(ctx context.Context, ws domain.WorkspaceID, actor permissions.Actor, member domain.MemberID, kept []*domain.Run, items []protocol.AttentionItem) []protocol.AttentionItem {
	for _, run := range kept {
		if run.WorkspaceID != ws || run.MemberID != member || run.ArchivedAt != nil || !reachesRun(actor, run) {
			continue
		}
		refusals := s.cfg.Runs.PublishRefusals(ctx, run)
		i := slices.IndexFunc(refusals, func(p protocol.PublishRefusal) bool { return p.Outcome == string(domain.PublishCheckoutKept) && p.Kept })
		if i < 0 {
			continue
		}
		reason := "Checkout kept for branch " + refusals[i].Branch
		if refusals[i].Error != "" {
			reason += ": " + refusals[i].Error
		}
		items = slices.DeleteFunc(items, func(it protocol.AttentionItem) bool {
			return it.RunID == string(run.ID) && (it.Kind == protocol.AttentionKindEnded || it.Kind == protocol.AttentionKindReady)
		})
		items = append(items, protocol.AttentionItem{
			Kind: protocol.AttentionKindCheckoutKept, RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID),
			Title: push.RunTitle(run), Harness: run.Harness, Since: since(run.StatusSince()), Reason: reason,
		})
	}
	return items
}
