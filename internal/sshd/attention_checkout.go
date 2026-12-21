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

// keptRun is an ended session with a checkout-kept row a person settles,
// and the ended session its row stands under (store.KeptUnder).
type keptRun struct{ run, under *domain.Run }

// keptRuns are the keptRuns, the oldest session first.
func (s *Server) keptRuns(ctx context.Context) ([]keptRun, error) {
	rows, err := s.cfg.Store.ListPublishRefusals(ctx, "")
	if err != nil {
		return nil, err
	}
	var runs []keptRun
	for _, row := range rows {
		if row.Outcome != domain.PublishCheckoutKept || slices.ContainsFunc(runs, func(k keptRun) bool { return k.run.ID == row.Run }) {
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
			runs = append(runs, keptRun{run, under})
		}
	}
	slices.SortStableFunc(runs, func(a, b keptRun) int { return a.run.CreatedAt.Compare(b.run.CreatedAt) })
	return runs, nil
}

// keptItems adds to items the rows of those of kept in ws that member owns
// and reaches, unarchived, while the server keeps their checkouts: one for
// a session and its subsessions, in place of the ended or ready rows of
// each. A deleted parent's is the oldest subsession's. attentionReads
// leaves Kept as it is: a handoff detaches a subsession, so member is
// whom an attached one wrote for.
func (s *Server) keptItems(ctx context.Context, ws domain.WorkspaceID, actor permissions.Actor, member domain.MemberID, kept []keptRun, items []protocol.AttentionItem) []protocol.AttentionItem {
	type group struct {
		under *domain.Run
		own   string
		below []protocol.AttentionKept
	}
	groups := map[domain.RunID]*group{}
	var order []*group
	for _, k := range kept {
		run := k.run
		if run.WorkspaceID != ws || run.MemberID != member || run.ArchivedAt != nil || !reachesRun(actor, run) {
			continue
		}
		refusals := slices.DeleteFunc(s.cfg.Runs.PublishRefusals(ctx, run), func(p protocol.PublishRefusal) bool {
			return p.Outcome != string(domain.PublishCheckoutKept) || !p.Kept
		})
		if len(refusals) == 0 {
			continue
		}
		id := run.ID
		if run.OutcomeHeld() {
			id = run.ParentRunID
		}
		g := groups[id]
		if g == nil {
			g = &group{under: k.under}
			groups[id], order = g, append(order, g)
		}
		if !run.OutcomeHeld() {
			g.own = "Checkout kept for branch " + refusals[0].Branch
			if refusals[0].Error != "" {
				g.own += ": " + refusals[0].Error
			}
			continue
		}
		for _, r := range refusals {
			g.below = append(g.below, protocol.AttentionKept{RunID: string(run.ID), Title: push.RunTitle(run), Branch: r.Branch, Reason: r.Error})
		}
	}
	for _, g := range order {
		listed := map[string]bool{string(g.under.ID): true}
		subsessions := map[string]bool{}
		for _, k := range g.below {
			listed[k.RunID], subsessions[k.RunID] = true, true
		}
		reason := g.own
		switch n := push.Subsessions(len(subsessions)); {
		case len(g.below) == 0:
		case g.own != "":
			reason += ", and for " + n
		case len(g.below) == 1:
			reason = "Checkout kept for " + n
		default:
			reason = "Checkouts kept for " + n
		}
		items = slices.DeleteFunc(items, func(it protocol.AttentionItem) bool {
			return listed[it.RunID] && (it.Kind == protocol.AttentionKindEnded || it.Kind == protocol.AttentionKindReady)
		})
		items = append(items, protocol.AttentionItem{
			Kind: protocol.AttentionKindCheckoutKept, RunID: string(g.under.ID), WorkspaceID: string(g.under.WorkspaceID),
			Title: push.RunTitle(g.under), Harness: g.under.Harness, Since: since(g.under.StatusSince()), Reason: reason, Kept: g.below,
		})
	}
	return items
}
