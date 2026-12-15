package carry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Confinement is what a sandbox start decided for a run.
type Confinement struct {
	Confined bool
	// Reason is set when the run is marked and Confined is false.
	Reason reason.Reason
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
	// Home returns why the run's home cannot be given the confined view, or
	// "", and the home file, relative to the home, that gave the reason; it
	// is called only for a marked run.
	Home func(context.Context) (reason.Reason, string, error)
}

// Workspaces reads sessions and workspaces.
type Workspaces interface {
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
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

// CIChecker scans a confined start's workflow files at commit and gives
// the mode the repository's GitHub Actions allow, reading GitHub's workflow
// default with member's login; repository is "" for an origin not on
// GitHub.
type CIChecker interface {
	CheckMode(ctx context.Context, repository string, ws domain.WorkspaceID, commit string, member domain.MemberID) (Mode, reason.Reason, error)
}

// Confiner decides and keeps the confinement of carried sessions'
// sandboxes, over svc's store and marks.
type Confiner struct {
	svc   *Service
	wss   Workspaces
	repos Repos
	forge Forge
	ci    CIChecker

	// marked holds every run with a marked sandbox row, and whether one of
	// its rows is confined, read from the store once and kept by Record, so
	// a run never marked costs no store read.
	mu     sync.Mutex
	marked map[domain.RunID]bool
}

func NewConfiner(svc *Service, wss Workspaces, repos Repos, forge Forge, ci CIChecker) *Confiner {
	return &Confiner{svc: svc, wss: wss, repos: repos, forge: forge, ci: ci}
}

// Confine decides, once per sandbox start of run, whose workspace is ws,
// whether the sandbox runs confined. An unmarked run gets the zero
// Confinement.
func (c *Confiner) Confine(ctx context.Context, run *domain.Run, ws *domain.Workspace, f Facts) (Confinement, error) {
	wanted, err := c.Wanted(ctx, run)
	if err != nil || !wanted {
		return Confinement{}, err
	}
	wss, err := c.workspaces(ctx, run, ws)
	if err != nil {
		return Confinement{}, err
	}
	why, file, err := c.Confinable(ctx, run, wss, f)
	if err != nil {
		return Confinement{}, err
	}
	if why == "" {
		if why, err = c.checkCI(ctx, run, wss); err != nil {
			return Confinement{}, err
		}
	}
	if why != "" {
		by, err := c.held(ctx, run)
		if err != nil {
			return Confinement{}, err
		}
		if by != notHeld {
			return Confinement{}, &HeldError{Reason: why, Parent: by == heldByParent, File: file}
		}
		return Confinement{Reason: why}, nil
	}
	return Confinement{Confined: true, Forge: ForgeHosts(wss), Branches: Branches(run)}, nil
}

// Wanted is whether run's next sandbox is to be confined: it must start
// confined, or its tree is marked.
func (c *Confiner) Wanted(ctx context.Context, run *domain.Run) (bool, error) {
	if by, err := c.held(ctx, run); err != nil || by != notHeld {
		return by != notHeld, err
	}
	marked, err := c.svc.marks.Marked(ctx, run.ID)
	if err != nil {
		return false, fmt.Errorf("read the carried mark of %s: %w", run.ID, err)
	}
	return marked, nil
}

// checkCI runs the CI check of each of a confined start's repositories and
// returns why their GitHub Actions keep the run unconfined, or "". A check
// that cannot run keeps it unconfined with reason.CIUnknown.
func (c *Confiner) checkCI(ctx context.Context, run *domain.Run, wss []*domain.Workspace) (reason.Reason, error) {
	if c.ci == nil {
		return "", errors.New("carry: no CI check is set")
	}
	owner, err := c.svc.Owner(ctx, run.ID)
	if err != nil {
		slog.Warn("carry: read the owner whose login reads GitHub Actions", "run", run.ID, "error", err)
		return reason.CIUnknown, nil
	}
	for _, repo := range repos(run, wss) {
		name, _ := GitHubRepository(repo.ws.Origin)
		name = strings.ToLower(name)
		mode, why, err := c.ci.CheckMode(ctx, name, repo.ws.ID, repo.commit, owner)
		if err != nil {
			slog.Warn("carry: check a repository's GitHub Actions", "run", run.ID, "workspace", repo.ws.ID, "error", err)
			return reason.CIUnknown, nil
		}
		if mode == ModeFallback {
			return why, nil
		}
	}
	return "", nil
}

// Confinable returns why run cannot be confined, or "", and the home file
// that gave a reason of its home.
func (c *Confiner) Confinable(ctx context.Context, run *domain.Run, wss []*domain.Workspace, f Facts) (reason.Reason, string, error) {
	if run.Machine != "" {
		return reason.Machine, "", nil
	}
	if !f.HasProxy {
		return reason.NoProxy, "", nil
	}
	for _, repo := range repos(run, wss) {
		if repo.commit == "" {
			continue
		}
		lfs, err := c.repos.UsesLFS(ctx, repo.ws.ID, repo.commit)
		if err != nil {
			return "", "", fmt.Errorf("read .gitattributes of %s: %w", repo.ws.ID, err)
		}
		if lfs {
			return reason.LFS, "", nil
		}
	}
	owner, ownerErr := c.svc.Owner(ctx, run.ID)
	for _, repo := range repos(run, wss) {
		if repo.branch == "" {
			continue
		}
		if repo.branch == repo.base {
			return reason.DefaultBranch, "", nil
		}
		// The endpoint checks the forge's default branch again at each push,
		// so an unread one does not stop the start.
		if ownerErr != nil {
			continue
		}
		if def, err := c.forge.DefaultBranch(ctx, owner, repo.ws.Origin); err == nil && def == repo.branch {
			return reason.DefaultBranch, "", nil
		}
	}
	if f.DirLogin != nil {
		dir, err := f.DirLogin(ctx)
		if err != nil {
			return "", "", err
		}
		if dir {
			return reason.AccountDirLogin, "", nil
		}
	}
	if f.Home != nil {
		return f.Home(ctx)
	}
	return "", "", nil
}

// Record keeps the decision of the sandbox d.Sandbox. An unmarked run's
// decision is kept only over a marked one: a run with no row is
// unconfined.
func (c *Confiner) Record(ctx context.Context, run domain.RunID, d Confinement) error {
	if !d.marked() {
		if ever, err := c.everMarked(ctx, run); err != nil || !ever {
			return err
		}
		row, err := c.svc.store.NewestCarrySandbox(ctx, run)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the newest sandbox of %s: %w", run, err)
		}
		if !row.Confined && row.Reason == "" {
			return nil
		}
	}
	if d.Sandbox == "" {
		return fmt.Errorf("record how %s started: no sandbox", run)
	}
	if err := c.svc.store.RecordCarrySandbox(ctx, store.CarrySandbox{
		RunID: run, Sandbox: string(d.Sandbox), Confined: d.Confined,
		Reason: string(d.Reason), StartedAt: c.svc.now(),
	}); err != nil {
		return err
	}
	if d.marked() {
		c.mu.Lock()
		if c.marked != nil {
			c.marked[run] = c.marked[run] || d.Confined
		}
		c.mu.Unlock()
	}
	return nil
}

// Load reads the runs with a marked sandbox, which EverMarked, Sandbox and
// Record otherwise read at their first call.
func (c *Confiner) Load(ctx context.Context) error {
	_, err := c.everMarked(ctx, "")
	return err
}

// EverMarked reports whether run ever had a marked sandbox: one confined,
// or in fallback for a reason. It reads no sandbox row for a run that
// never had one.
func (c *Confiner) EverMarked(ctx context.Context, run domain.RunID) (bool, error) {
	return c.everMarked(ctx, run)
}

// everMarked reports whether run has a marked sandbox row.
func (c *Confiner) everMarked(ctx context.Context, run domain.RunID) (bool, error) {
	ever, _, err := c.markedRun(ctx, run)
	return ever, err
}

// markedRun reports whether run has a marked sandbox row, and whether one
// of its rows is confined.
func (c *Confiner) markedRun(ctx context.Context, run domain.RunID) (marked, confined bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.marked == nil {
		runs, err := c.svc.store.MarkedCarryRuns(ctx)
		if err != nil {
			return false, false, fmt.Errorf("read the carried sessions: %w", err)
		}
		c.marked = runs
	}
	confined, marked = c.marked[run]
	return marked, confined, nil
}

type heldBy int

const (
	notHeld heldBy = iota
	heldBySelf
	heldByParent
)

// held reports why run must start confined, if it must: it started
// confined before, or the newest sandbox of the session that created it is
// confined.
func (c *Confiner) held(ctx context.Context, run *domain.Run) (heldBy, error) {
	if _, confined, err := c.markedRun(ctx, run.ID); err != nil || confined {
		return heldBySelf, err
	}
	if run.ParentRunID == "" {
		return notHeld, nil
	}
	if ever, err := c.everMarked(ctx, run.ParentRunID); err != nil || !ever {
		return notHeld, err
	}
	if confined, err := c.svc.Confined(ctx, run.ParentRunID); err != nil || confined {
		return heldByParent, err
	}
	return notHeld, nil
}

// HeldError is Confine's refusal of a start of a run that must start
// confined and cannot.
type HeldError struct {
	Reason reason.Reason
	// Parent is set when the run must because the session that created it
	// runs confined.
	Parent bool
	// File is the home file, relative to the home, that gave Reason.
	File string
}

func (e *HeldError) Error() string {
	var text string
	if !e.Parent {
		text = domain.CarriedOnlyReasonPrefix + " It cannot right now: " + e.Reason.Words() + ". Fix that, or start a new session."
	} else {
		fix := "Fix that, or start a new session."
		if e.Reason == reason.CIWrite {
			fix = "Fix that in the repository's settings, or start a new session."
		}
		text = domain.CarriedParentReasonPrefix + " and it cannot right now: " + e.Reason.Words() + ". " + fix
	}
	return text + e.FileLine()
}

// FileLine is the line naming the home file that gave Reason, after the
// refusal's sentence; "" when no file gave it.
func (e *HeldError) FileLine() string {
	if e.File == "" {
		return ""
	}
	return "\nFile: ~/" + e.File
}

// heldReasons are the reasons Confine holds a start for.
var heldReasons = []reason.Reason{
	reason.Machine, reason.NoProxy, reason.LFS, reason.DefaultBranch, reason.AccountDirLogin,
	reason.HomeLinks, reason.HomeToken, reason.CheckoutCredential,
	reason.CIWrite, reason.CIUnparsed, reason.CIUnknown,
}

// HeldReason is the Reason of the HeldError a run's reason holds, as its
// start error or after domain.SandboxNotStartedReasonPrefix.
func HeldReason(text string) (reason.Reason, bool) {
	text = strings.TrimPrefix(text, domain.SandboxNotStartedReasonPrefix)
	for _, why := range heldReasons {
		for _, parent := range []bool{false, true} {
			if strings.HasPrefix(text, (&HeldError{Reason: why, Parent: parent}).Error()) {
				return why, true
			}
		}
	}
	return "", false
}

// Sandbox returns the confinement of run's newest sandbox; ok is false for
// an unconfined one. The forge set is read from the workspaces as they are
// now.
func (c *Confiner) Sandbox(ctx context.Context, id domain.RunID) (Confinement, bool, error) {
	if ever, err := c.everMarked(ctx, id); err != nil || !ever {
		return Confinement{}, false, err
	}
	row, err := c.svc.store.NewestCarrySandbox(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return Confinement{}, false, nil
	}
	if err != nil {
		return Confinement{}, false, fmt.Errorf("read the newest sandbox of %s: %w", id, err)
	}
	if !row.Confined {
		return Confinement{}, false, nil
	}
	run, err := c.wss.GetRun(ctx, id)
	if err != nil {
		return Confinement{}, false, fmt.Errorf("look up session %s: %w", id, err)
	}
	wss, err := c.workspaces(ctx, run, nil)
	if err != nil {
		return Confinement{}, false, err
	}
	return Confinement{Confined: true, Sandbox: runtime.ID(row.Sandbox), Forge: ForgeHosts(wss), Branches: Branches(run)}, true, nil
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
func (c *Confiner) workspaces(ctx context.Context, run *domain.Run, ws *domain.Workspace) ([]*domain.Workspace, error) {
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
		got, err := c.wss.GetWorkspace(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("look up workspace %s: %w", id, err)
		}
		wss = append(wss, got)
	}
	return wss, nil
}

type checkout struct {
	ws                   *domain.Workspace
	branch, base, commit string
}

// repos pairs run's checkouts with wss, as workspaces returns them.
func repos(run *domain.Run, wss []*domain.Workspace) []checkout {
	out := []checkout{{ws: wss[0], branch: run.Branch, base: run.BaseBranch, commit: run.BaseCommit}}
	for i, extra := range run.Extras {
		out = append(out, checkout{ws: wss[i+1], branch: extra.Branch, base: extra.BaseBranch, commit: extra.BaseCommit})
	}
	return out
}
