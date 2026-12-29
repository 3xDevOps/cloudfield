package contextlevel

import (
	"context"
	"fmt"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// ForgeGitHub is the one forge whose authors map to members.
const ForgeGitHub = "github"

// TreeRun is one session of a session tree and the member who owns it.
type TreeRun struct {
	ID     domain.RunID
	Member domain.MemberID
}

// Trees reads session trees.
type Trees interface {
	// TreeRuns lists every session of the tree rooted at root, the root
	// included; none when the tree is unknown.
	TreeRuns(ctx context.Context, root domain.RunID) ([]TreeRun, error)
	// TreeMarked reports whether another member ever controlled a session
	// of the tree or sent words into it.
	TreeMarked(ctx context.Context, root domain.RunID) (bool, error)
}

// ForgeLogins maps a forge's numeric user id to the members who signed in
// with it.
type ForgeLogins interface {
	ForgeMembers(ctx context.Context, forge string, userID int64) ([]domain.MemberID, error)
}

// Resolver finds the level of text a result holds.
type Resolver struct {
	Trees Trees
	// Holder returns the member holding a session's control lease now, or
	// "" for none.
	Holder func(domain.RunID) domain.MemberID
	Logins ForgeLogins
	// Reaches reports whether a member reaches a workspace.
	Reaches func(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error)
}

// Root is the root of r's session tree.
func Root(r *domain.Run) domain.RunID {
	if r.RootRunID != "" {
		return r.RootRunID
	}
	return r.ID
}

// Fixed is the level of a result whose text always comes from one source.
func Fixed(l Level) Seen { return Seen{Level: l} }

// Tree is the level of the text of the tree rooted at root, read by
// member: own only while every session in it is the member's, nobody else
// controls one now, and the tree carries no mark; otherwise team. A tree
// whose root is gone is team.
func (r *Resolver) Tree(ctx context.Context, member domain.MemberID, root domain.RunID) (Seen, error) {
	team := Seen{Level: Team, Ref: string(root)}
	runs, err := r.Trees.TreeRuns(ctx, root)
	if err != nil {
		return Seen{}, fmt.Errorf("contextlevel: read session tree %s: %w", root, err)
	}
	if !slices.ContainsFunc(runs, func(tr TreeRun) bool { return tr.ID == root }) {
		return team, nil
	}
	for _, tr := range runs {
		if tr.Member != member {
			return team, nil
		}
		if r.Holder != nil {
			if h := r.Holder(tr.ID); h != "" && h != member {
				return team, nil
			}
		}
	}
	marked, err := r.Trees.TreeMarked(ctx, root)
	if err != nil {
		return Seen{}, fmt.Errorf("contextlevel: read session tree %s: %w", root, err)
	}
	if marked {
		return team, nil
	}
	return Seen{Level: Own, Trees: []domain.RunID{root}, Ref: string(root)}, nil
}

// Runs is the lowest level over the trees of runs; a nil run is team.
func (r *Resolver) Runs(ctx context.Context, member domain.MemberID, runs []*domain.Run) (Seen, error) {
	var seen []Seen
	done := map[domain.RunID]bool{}
	for _, rn := range runs {
		if rn == nil {
			seen = append(seen, Seen{Level: Team})
			continue
		}
		root := Root(rn)
		if done[root] {
			continue
		}
		done[root] = true
		s, err := r.Tree(ctx, member, root)
		if err != nil {
			return Seen{}, err
		}
		seen = append(seen, s)
	}
	return lowest(seen), nil
}

// Author is who wrote one item of a result.
type Author struct {
	// Member wrote it in the app; "" when no member did.
	Member domain.MemberID
	// Run is the session the item sits in, or the session that wrote it
	// when Member is "".
	Run       *domain.Run
	Connector bool
	// Assistant marks the Assistant's own message, which counts at the
	// level of its session's tree, and team with no session.
	Assistant bool
}

// Authors is the lowest level over the items of a result, by who wrote each.
func (r *Resolver) Authors(ctx context.Context, member domain.MemberID, authors []Author) (Seen, error) {
	var seen []Seen
	for _, a := range authors {
		var s Seen
		switch {
		case a.Connector:
			s = Seen{Level: Outside}
		case a.Assistant && a.Run != nil:
			var err error
			if s, err = r.Tree(ctx, member, Root(a.Run)); err != nil {
				return Seen{}, err
			}
		case a.Assistant:
			s = Seen{Level: Team}
		case a.Member == member && a.Run != nil:
			s = Seen{Level: Own, Trees: []domain.RunID{Root(a.Run)}}
		case a.Member == member:
			s = Seen{Level: Own}
		case a.Member != "":
			s = Seen{Level: Team}
		case a.Run != nil:
			var err error
			if s, err = r.Tree(ctx, member, Root(a.Run)); err != nil {
				return Seen{}, err
			}
		default:
			s = Seen{Level: Outside}
		}
		seen = append(seen, s)
	}
	return lowest(seen), nil
}

// Forge is the lowest level over forge authors, by numeric user id, as
// read by member in workspace ws. An id of 0 is an author with no id.
func (r *Resolver) Forge(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID, userIDs []int64) (Seen, error) {
	var seen []Seen
	for _, id := range userIDs {
		s, err := r.forgeAuthor(ctx, member, ws, id)
		if err != nil {
			return Seen{}, err
		}
		seen = append(seen, s)
	}
	return lowest(seen), nil
}

func (r *Resolver) forgeAuthor(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID, id int64) (Seen, error) {
	if id <= 0 {
		return Seen{Level: Outside}, nil
	}
	members, err := r.Logins.ForgeMembers(ctx, ForgeGitHub, id)
	if err != nil {
		return Seen{}, fmt.Errorf("contextlevel: map forge user %d: %w", id, err)
	}
	if len(members) == 0 {
		return Seen{Level: Outside}, nil
	}
	l := Own
	for _, m := range members {
		if m == member {
			continue
		}
		reaches, err := r.Reaches(ctx, m, ws)
		if err != nil {
			return Seen{}, fmt.Errorf("contextlevel: map forge user %d: %w", id, err)
		}
		if !reaches {
			return Seen{Level: Outside}, nil
		}
		l = Team
	}
	return Seen{Level: l}, nil
}

// lowest folds what several items brought into one input; with no items
// nothing but server text was read.
func lowest(seen []Seen) Seen {
	st := State{Level: Server, ReadLevel: Server}
	for _, s := range seen {
		st = Combine(st, s)
	}
	return Seen{Level: st.Level, Trees: st.Trees, Several: st.Several}
}
