// Package carry holds what the server knows and decides about a carried
// session: whether its sandbox is confined, its mode, and the requests it
// raises to its person.
package carry

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Confinement is what a sandbox start decided for a run.
type Confinement struct {
	Confined bool
	// Reason is set when the run is marked and Confined is false.
	Reason Reason
	// Sandbox is filled once the runtime created the sandbox.
	Sandbox runtime.ID
	// Forge is the forge set the proxy refuses.
	Forge []string
	// Branches is the one ref a push may update, per repository.
	Branches map[domain.WorkspaceID]string
}

// marked is a run Record keeps a row for.
func (c Confinement) marked() bool { return c.Confined || c.Reason != "" }

// Facts are what the scheduler knows of a start that carry cannot read.
type Facts struct {
	HasProxy bool
	// DirLogin reports whether Isolated's mount rules would refuse the
	// run's login; it is called only for a marked run.
	DirLogin func(context.Context) (bool, error)
}

type Store interface {
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
	PutCarrySandbox(ctx context.Context, row store.CarrySandbox) error
	NewestCarrySandbox(ctx context.Context, run domain.RunID) (store.CarrySandbox, error)
}

// Repos reads a workspace repository on the server.
type Repos interface {
	UsesLFS(ctx context.Context, ws domain.WorkspaceID, commit string) (bool, error)
}

// Forge reads the forge's default branch of origin with member's login;
// "" for an origin that is not on the forge.
type Forge interface {
	DefaultBranch(ctx context.Context, member domain.MemberID, origin string) (string, error)
}

type Service struct {
	marks Marks
	store Store
	repos Repos
	forge Forge
	now   func() time.Time
}

func New(marks Marks, st Store, repos Repos, forge Forge) *Service {
	return &Service{marks: marks, store: st, repos: repos, forge: forge, now: time.Now}
}

// Decide runs once per sandbox start of run, whose workspace is ws. An
// unmarked run gets the zero Confinement.
func (s *Service) Decide(ctx context.Context, run *domain.Run, ws *domain.Workspace, f Facts) (Confinement, error) {
	wanted, err := s.Wanted(ctx, run)
	if err != nil || !wanted {
		return Confinement{}, err
	}
	wss, err := s.workspaces(ctx, run, ws)
	if err != nil {
		return Confinement{}, err
	}
	reason, err := s.Confinable(ctx, run, wss, f)
	if err != nil {
		return Confinement{}, err
	}
	if reason != "" {
		return Confinement{Reason: reason}, nil
	}
	return Confinement{Confined: true, Forge: ForgeHosts(wss), Branches: Branches(run)}, nil
}

// Wanted is whether run's next sandbox is to be confined: its tree is
// marked, or the session that created it runs confined.
func (s *Service) Wanted(ctx context.Context, run *domain.Run) (bool, error) {
	marked, err := s.marks.Marked(ctx, run.ID)
	if err != nil {
		return false, fmt.Errorf("read the carried mark of %s: %w", run.ID, err)
	}
	if marked || run.ParentRunID == "" {
		return marked, nil
	}
	return s.confined(ctx, run.ParentRunID)
}

// Confinable returns why run cannot be confined, or "".
func (s *Service) Confinable(ctx context.Context, run *domain.Run, wss []*domain.Workspace, f Facts) (Reason, error) {
	if run.Machine != "" {
		return ReasonMachine, nil
	}
	if !f.HasProxy {
		return ReasonNoProxy, nil
	}
	for _, repo := range repos(run, wss) {
		if repo.commit == "" {
			continue
		}
		lfs, err := s.repos.UsesLFS(ctx, repo.ws.ID, repo.commit)
		if err != nil {
			return "", fmt.Errorf("read .gitattributes of %s: %w", repo.ws.ID, err)
		}
		if lfs {
			return ReasonLFS, nil
		}
	}
	for _, repo := range repos(run, wss) {
		if repo.branch == "" {
			continue
		}
		if repo.branch == repo.base {
			return ReasonDefaultBranch, nil
		}
		// The endpoint checks the forge's default branch again at each push,
		// so an unread one does not stop the start.
		if def, err := s.forge.DefaultBranch(ctx, run.HomeMember(), repo.ws.Origin); err == nil && def == repo.branch {
			return ReasonDefaultBranch, nil
		}
	}
	if f.DirLogin != nil {
		dir, err := f.DirLogin(ctx)
		if err != nil {
			return "", err
		}
		if dir {
			return ReasonAccountDirLogin, nil
		}
	}
	return "", nil
}

// Record keeps the decision of the sandbox c.Sandbox. An unmarked run's
// decision is not kept: a run with no row is unconfined.
func (s *Service) Record(ctx context.Context, run domain.RunID, c Confinement) error {
	if !c.marked() {
		return nil
	}
	if c.Sandbox == "" {
		return fmt.Errorf("record the confinement of %s: no sandbox", run)
	}
	return s.store.PutCarrySandbox(ctx, store.CarrySandbox{
		RunID: string(run), Sandbox: string(c.Sandbox), Confined: c.Confined,
		Reason: string(c.Reason), StartedAt: s.now(),
	})
}

// Sandbox returns the confinement of run's newest sandbox; ok is false for
// an unconfined one. The forge set is read from the workspaces as they are
// now.
func (s *Service) Sandbox(ctx context.Context, id domain.RunID) (Confinement, bool, error) {
	confined, err := s.confined(ctx, id)
	if err != nil || !confined {
		return Confinement{}, false, err
	}
	run, err := s.store.GetRun(ctx, id)
	if err != nil {
		return Confinement{}, false, fmt.Errorf("look up session %s: %w", id, err)
	}
	wss, err := s.workspaces(ctx, run, nil)
	if err != nil {
		return Confinement{}, false, err
	}
	return Confinement{Confined: true, Forge: ForgeHosts(wss), Branches: Branches(run)}, true, nil
}

func (s *Service) confined(ctx context.Context, id domain.RunID) (bool, error) {
	row, err := s.store.NewestCarrySandbox(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the newest sandbox of %s: %w", id, err)
	}
	return row.Confined, nil
}

// Branches is the ref each of run's repositories may push.
func Branches(run *domain.Run) map[domain.WorkspaceID]string {
	branches := map[domain.WorkspaceID]string{run.WorkspaceID: run.Branch}
	for _, extra := range run.Extras {
		branches[extra.WorkspaceID] = extra.Branch
	}
	return branches
}

// workspaces are run's primary workspace, ws when given, then its extras'.
func (s *Service) workspaces(ctx context.Context, run *domain.Run, ws *domain.Workspace) ([]*domain.Workspace, error) {
	ids := []domain.WorkspaceID{run.WorkspaceID}
	for _, extra := range run.Extras {
		ids = append(ids, extra.WorkspaceID)
	}
	wss := make([]*domain.Workspace, 0, len(ids))
	for i, id := range ids {
		if i == 0 && ws != nil && ws.ID == id {
			wss = append(wss, ws)
			continue
		}
		got, err := s.store.GetWorkspace(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("look up workspace %s: %w", id, err)
		}
		wss = append(wss, got)
	}
	return wss, nil
}

type repo struct {
	ws                   *domain.Workspace
	branch, base, commit string
}

// repos pairs run's checkouts with wss, as workspaces returns them.
func repos(run *domain.Run, wss []*domain.Workspace) []repo {
	out := []repo{{ws: wss[0], branch: run.Branch, base: run.BaseBranch, commit: run.BaseCommit}}
	for i, extra := range run.Extras {
		out = append(out, repo{ws: wss[i+1], branch: extra.Branch, base: extra.BaseBranch, commit: extra.BaseCommit})
	}
	return out
}
