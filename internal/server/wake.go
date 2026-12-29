package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// wakeReach is what a member's Assistant may record a pick about.
type wakeReach struct {
	db      *store.DB
	control *control.Service
}

// ItemIsMembers: a question the member owns, a request on a session the
// member owns and no other member controls, or a card of the member's.
func (r wakeReach) ItemIsMembers(ctx context.Context, item shadow.Item) (bool, error) {
	kind, id, _ := strings.Cut(item.Key, ":")
	switch kind {
	case "question":
		q, err := r.db.QuestionByID(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return err == nil && q.OwnerMemberID == item.Member, err
	case "permission":
		run, _, _ := strings.Cut(id, ":")
		got, err := r.db.GetRun(ctx, domain.RunID(run))
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		if err != nil || got.MemberID != item.Member {
			return false, err
		}
		if snap, held := r.control.Status(run); held && snap.MemberID != item.Member {
			return false, nil
		}
		return true, nil
	case "call":
		_, err := r.db.AssistantCard(ctx, item.Member, id)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return err == nil, err
	}
	return false, nil
}

// Reaches: a session or question the member reaches through its
// workspace. Any other kind is not kept.
func (r wakeReach) Reaches(ctx context.Context, member domain.MemberID, ref shadow.Ref) (bool, error) {
	var ws domain.WorkspaceID
	switch ref.Kind {
	case "run":
		got, err := r.db.GetRun(ctx, domain.RunID(ref.ID))
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		ws = got.WorkspaceID
	case "question":
		q, err := r.db.QuestionByID(ctx, ref.ID)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		ws = q.WorkspaceID
	default:
		return false, nil
	}
	return r.ReachesWorkspace(ctx, member, ws)
}

// Cites: one of the member's approval rules. Any other kind is not kept.
func (r wakeReach) Cites(ctx context.Context, member domain.MemberID, c shadow.Cite) (bool, error) {
	if c.Kind != "rule" {
		return false, nil
	}
	rules, err := r.db.AssistantRules(ctx, member)
	if err != nil {
		return false, err
	}
	for _, rule := range rules {
		if rule.ID == c.ID {
			return true, nil
		}
	}
	return false, nil
}

// ReachesWorkspace: one the member owns or was granted.
func (r wakeReach) ReachesWorkspace(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	a, err := r.db.MemberWorkspaces(ctx, member)
	return a.Owned[ws] || a.Granted[ws], err
}

// wakeContexts opens the context a wake turn reads at.
type wakeContexts struct{ db *store.DB }

func (c wakeContexts) OpenWake(ctx context.Context, member domain.MemberID, batch, level string, tree domain.RunID) error {
	l, err := contextlevel.ParseLevel(level)
	if err != nil {
		return fmt.Errorf("open the context of wake %s: %w", batch, err)
	}
	seen := contextlevel.Seen{Level: l, Method: "start"}
	if tree != "" {
		seen.Trees = []domain.RunID{tree}
	}
	return c.db.Open(ctx, contextlevel.Ref{Member: member, Kind: contextlevel.KindWake, Wake: batch}, seen)
}

// heldSince is when the member's Assistant was held after Off, nil for
// not held.
func heldSince(db *store.DB) func(context.Context, domain.MemberID) (*time.Time, error) {
	return func(ctx context.Context, member domain.MemberID) (*time.Time, error) {
		st, err := db.AssistantSettings(ctx, member)
		return st.HeldSince, err
	}
}

// eventLevel is the context level a member event of kind on run brings.
func eventLevel(r *contextlevel.Resolver) func(context.Context, domain.MemberID, string, *domain.Run) (string, error) {
	return func(ctx context.Context, member domain.MemberID, kind string, run *domain.Run) (string, error) {
		seen, err := r.EventLevel(ctx, member, kind, run)
		return seen.Level.String(), err
	}
}

// errWakeOff refuses to count a call of a turn the Assistant started on
// its own on a server that starts none.
var errWakeOff = errors.New("this server starts no turns of the Assistant on its own")
