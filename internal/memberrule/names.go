package memberrule

import (
	"context"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
)

// NameReader reads what a rule sentence names.
type NameReader interface {
	GetMember(ctx context.Context, id domain.MemberID) (*domain.Member, error)
	ListWorkspaces(ctx context.Context) ([]*domain.Workspace, error)
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
}

// NamesFor are the names member's rule sentences show for scopes: each
// workspace member reaches by its name, and each session of a scope that
// member owns by its title. A name that cannot be read is left empty, so
// the sentence shows the id.
func NamesFor(ctx context.Context, r NameReader, member domain.MemberID, scopes ...Scope) (Names, error) {
	n := Names{Workspaces: map[string]string{}, Sessions: map[string]string{}}
	m, err := r.GetMember(ctx, member)
	if err != nil {
		return Names{}, err
	}
	actor := permissions.ActorOf(m)
	if ws, werr := r.ListWorkspaces(ctx); werr == nil {
		for _, w := range ws {
			if actor.Reaches(w.ID) {
				n.Workspaces[string(w.ID)] = w.Name
			}
		}
	}
	for _, s := range scopes {
		sessions := []string{s.WorkID}
		if _, id, ok := strings.Cut(s.UntilEvent, ":"); ok {
			sessions = append(sessions, id)
		}
		for _, id := range sessions {
			if _, seen := n.Sessions[id]; id == "" || seen {
				continue
			}
			n.Sessions[id] = ""
			if run, rerr := r.GetRun(ctx, domain.RunID(id)); rerr == nil && run.MemberID == member {
				n.Sessions[id] = run.Title
			}
		}
	}
	return n, nil
}
