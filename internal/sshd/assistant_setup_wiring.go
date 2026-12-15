package sshd

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/assistant/setup"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// StoreSetup is the setup methods' wiring over the server's store. Carry
// answers CarryReason; nil reports every agent as carried, so the form
// lists no ordinary sessions. RulesGate is whether the Assistant checks the
// member's rules.
type StoreSetup struct {
	DB        *store.DB
	Carry     func(ctx context.Context, m domain.MemberID, agent string) (reason.Reason, string, error)
	RulesGate bool
	// MemoryOn is whether the Assistant's memory is on, so the server
	// accepts new rules.
	MemoryOn bool
}

func (w StoreSetup) RulesLive() bool { return w.RulesGate }

func (w StoreSetup) RulesWritable() bool { return w.MemoryOn }

var _ SetupWiring = StoreSetup{}

func (w StoreSetup) ApplyLevel(ctx context.Context, tx *sql.Tx, m domain.MemberID, l store.SetupLevel, gw store.GrantWriter) (int, error) {
	return w.DB.ApplySetupLevel(ctx, tx, m, l, gw)
}

func (w StoreSetup) AddRule(ctx context.Context, tx *sql.Tx, m domain.MemberID, r store.SetupRule, gw store.GrantWriter) (string, error) {
	return w.DB.AddSetupRule(ctx, tx, m, r, gw)
}

func (w StoreSetup) RuleOff(ctx context.Context, tx *sql.Tx, m domain.MemberID, id string, gw store.GrantWriter) error {
	return w.DB.SetupRuleOff(ctx, tx, m, id, gw)
}

func (w StoreSetup) RuleState(ctx context.Context, m domain.MemberID, ruleID string) (store.RuleSeen, error) {
	r, err := w.DB.GetMemberRule(ctx, m, ruleID)
	if err != nil {
		return store.RuleSeen{}, err
	}
	return store.RuleSeen{Words: r.Words, State: r.State, Held: r.Held}, nil
}

func (w StoreSetup) RuleSeen(ctx context.Context, tx *sql.Tx, m domain.MemberID, ruleID string) (store.RuleSeen, error) {
	return w.DB.SetupRuleSeen(ctx, tx, m, ruleID)
}

func (w StoreSetup) MemberLevel(ctx context.Context, m domain.MemberID) (string, int, error) {
	l, err := w.DB.MemberLevel(ctx, m)
	if err != nil || l == nil {
		return "", 0, err
	}
	return string(l.Level), l.Version, nil
}

// SetupCaps lists each workspace the member's level applies in whose
// ceiling allows less than the top level, with who set it and the members
// who may change it.
func (w StoreSetup) SetupCaps(ctx context.Context, m domain.MemberID) (int, []setup.WorkspaceCap, error) {
	caps, err := w.DB.LevelCaps(ctx, m)
	if err != nil {
		return 0, nil, err
	}
	var out []setup.WorkspaceCap
	var members, admins []*domain.Member
	for _, c := range caps {
		if c.Max == store.LevelCarry {
			continue
		}
		if members == nil {
			if members, admins, err = w.admins(ctx); err != nil {
				return 0, nil, err
			}
		}
		wc := setup.WorkspaceCap{Workspace: c.Name, Level: string(c.Max), By: memberName(members, c.Ceiling.WrittenBy), At: c.Ceiling.UpdatedAt}
		for _, a := range admins {
			if permissions.Check(permissions.WorkspaceAdmin, permissions.ActorOf(a), permissions.Target{Workspace: c.Workspace}) == nil {
				wc.Admins = append(wc.Admins, a.DisplayName)
			}
		}
		out = append(out, wc)
	}
	return len(caps), out, nil
}

// admins lists every member, and each admitted admin with the workspaces
// they reach.
func (w StoreSetup) admins(ctx context.Context) ([]*domain.Member, []*domain.Member, error) {
	members, err := w.DB.ListMembers(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list members: %w", err)
	}
	var admins []*domain.Member
	for _, m := range members {
		if m.Pending || (m.Role != domain.RoleAdmin && m.Role != domain.RoleSuperAdmin) {
			continue
		}
		full, gerr := w.DB.GetMember(ctx, m.ID)
		if gerr != nil {
			return nil, nil, fmt.Errorf("read member %s: %w", m.ID, gerr)
		}
		admins = append(admins, full)
	}
	return members, admins, nil
}

// memberName is id's display name, or id itself for a member since
// removed.
func memberName(members []*domain.Member, id domain.MemberID) string {
	for _, m := range members {
		if m.ID == id {
			return m.DisplayName
		}
	}
	return string(id)
}

func (w StoreSetup) AnswersPerDay(context.Context, domain.MemberID) (int, error) {
	return 0, nil
}

func (w StoreSetup) CarryReason(ctx context.Context, m domain.MemberID, agent string) (reason.Reason, string, error) {
	if w.Carry == nil {
		return "", "", nil
	}
	return w.Carry(ctx, m, agent)
}
