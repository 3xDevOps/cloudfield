package endpoint

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	zeroID = "0000000000000000000000000000000000000000"
	// forgeBaseRef holds the forge's base branch tip a push is compared to;
	// the session never sees it.
	forgeBaseRef   = "refs/cloudfield/forge-base"
	forgeBranchRef = "refs/cloudfield/forge-branch"
	// lockWait is how long a push waits for the session's push before it.
	lockWait = 2 * time.Minute
)

// repoPath is the session's repository of ws.
func (h *Handler) repoPath(run domain.RunID, ws domain.WorkspaceID) string {
	return filepath.Join(h.repos, string(run), string(ws)+".git")
}

// Sweep removes the session repositories of sessions that ended or are gone.
// A repository is made again from the last forward on the next push.
func (h *Handler) Sweep(ctx context.Context) error {
	entries, err := os.ReadDir(h.repos)
	if err != nil {
		return fmt.Errorf("endpoint: list session repositories: %w", err)
	}
	var errs []error
	for _, e := range entries {
		run, err := h.cfg.Store.GetRun(ctx, domain.RunID(e.Name()))
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			errs = append(errs, err)
			continue
		case !run.Status.Terminal():
			continue
		}
		if err = os.RemoveAll(filepath.Join(h.repos, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ensureRepo creates the session's repository of ws on first use, borrowing
// the workspace repository's objects, with its branch at the last head the
// server forwarded.
func (h *Handler) ensureRepo(ctx context.Context, run *domain.Run, ws *domain.Workspace, branch string) (string, error) {
	path := h.repoPath(run.ID, ws.ID)
	stripe := fnv.New32a()
	_, _ = stripe.Write([]byte(path))
	mu := &h.openMu[stripe.Sum32()%uint32(len(h.openMu))]
	mu.Lock()
	defer mu.Unlock()
	ws0, err := h.cfg.Repos.CarryRepo(ctx, ws.ID)
	if err != nil {
		return "", fmt.Errorf("read the workspace repository of %s: %w", ws.ID, err)
	}
	if _, err = os.Stat(filepath.Join(path, "HEAD")); err != nil {
		if !os.IsNotExist(err) {
			return "", err
		}
		if err = h.initRepo(ctx, path, ws0.Objects); err != nil {
			return "", err
		}
		if branch != "" {
			fullName, _ := carry.GitHubRepository(ws.Origin)
			fwd, ok, ferr := h.lastForward(ctx, run.ID, ws.ID, branch, fullName)
			if ferr != nil {
				return "", ferr
			}
			if ok {
				if err = h.restoreBranch(ctx, run, ws, path, branch, fwd); err != nil {
					return "", err
				}
			}
		}
	}
	// The bound follows the workspace repository's, which can change.
	if _, err = h.git(ctx, path, nil, "config", "receive.maxInputSize", strconv.FormatInt(ws0.Bound, 10)); err != nil {
		return "", err
	}
	return path, nil
}

// restoreBranch puts branch back at its last forward's head in a rebuilt
// session repository, fetching the head from the forge with the tree
// owner's login when no repository the session repository reads holds it.
// A head neither holds, or a forge that cannot be read, leaves the branch
// absent, so the session's next push of it is its first.
func (h *Handler) restoreBranch(ctx context.Context, run *domain.Run, ws *domain.Workspace, repo, branch string, fwd store.CarryForward) error {
	have, err := h.refTip(ctx, repo, fwd.Head)
	if err != nil {
		return err
	}
	if have == "" && fwd.Repository != "" {
		h.fetchForward(ctx, run, ws, repo, branch, fwd.Repository)
		if have, err = h.refTip(ctx, repo, fwd.Head); err != nil {
			return err
		}
	}
	if have == "" {
		return nil
	}
	_, err = h.git(ctx, repo, nil, "update-ref", "refs/heads/"+branch, fwd.Head)
	return err
}

// fetchForward fetches the forge's tips of branch and its base into repo,
// best effort: restoreBranch reads what arrived.
func (h *Handler) fetchForward(ctx context.Context, run *domain.Run, ws *domain.Workspace, repo, branch, fullName string) {
	owner, err := h.cfg.Carry.Owner(ctx, run.ID)
	if err != nil {
		return
	}
	token, _, err := h.cfg.Credentials.Credentials(ctx, owner)
	if err != nil {
		return
	}
	_, base, _ := branchOf(run, ws.ID)
	refs, err := h.lsRemote(ctx, fullName, token, branch, base)
	if err != nil {
		return
	}
	_ = h.fetchForge(ctx, repo, fullName, token, branch, base, refs)
}

// lastForward is the last forward of run's branch in ws; ok is false when
// there is none or it went to a repository other than repository ("" for
// a kept branch).
func (h *Handler) lastForward(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, branch, repository string) (store.CarryForward, bool, error) {
	fwd, err := h.cfg.Store.GetCarryForward(ctx, run, ws, branch)
	if errors.Is(err, store.ErrNotFound) {
		return store.CarryForward{}, false, nil
	}
	if err != nil {
		return store.CarryForward{}, false, fmt.Errorf("read the last forward of %s: %w", branch, err)
	}
	return fwd, strings.EqualFold(fwd.Repository, repository), nil
}

// seedLaunchBranch puts the forge's tip of a branch named at launch in the
// session repository before the session's first push of it, so the
// session sees it and its push is checked against it. The ref is only
// created, never moved.
func (h *Handler) seedLaunchBranch(ctx context.Context, run *domain.Run, ws *domain.Workspace, repo string) error {
	branch, base, _ := branchOf(run, ws.ID)
	fullName, onForge := carry.GitHubRepository(ws.Origin)
	if branch == "" || !onForge || ws.ID != run.WorkspaceID || run.BranchSource != domain.BranchLaunch {
		return nil
	}
	ref := "refs/heads/" + branch
	if tip, err := h.refTip(ctx, repo, ref); err != nil || tip != "" {
		return err
	}
	if _, ok, err := h.lastForward(ctx, run.ID, ws.ID, branch, fullName); err != nil || ok {
		return err
	}
	owner, err := h.cfg.Carry.Owner(ctx, run.ID)
	if err != nil {
		return err
	}
	token, _, err := h.cfg.Credentials.Credentials(ctx, owner)
	if err != nil {
		return nil
	}
	refs, err := h.lsRemote(ctx, fullName, token, branch, base)
	if err != nil || refs.branch == "" {
		return err
	}
	if err = h.fetchForge(ctx, repo, fullName, token, branch, base, refs); err != nil {
		return err
	}
	_, err = h.git(ctx, repo, nil, "update-ref", ref, refs.branch, zeroID)
	return err
}

// refTip is ref's commit in repo; "" when repo has no such ref.
func (h *Handler) refTip(ctx context.Context, repo, ref string) (string, error) {
	tip, err := h.git(ctx, repo, nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	return tip, err
}

func (h *Handler) initRepo(ctx context.Context, path, objects string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create the session repository: %w", err)
	}
	tmp, err := os.MkdirTemp(filepath.Dir(path), ".new-")
	if err != nil {
		return fmt.Errorf("create the session repository: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if _, err = h.git(ctx, "", nil, "init", "--bare", "--quiet", tmp); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(tmp, "objects", "info", "alternates"), []byte(objects+"\n"), 0o600); err != nil {
		return fmt.Errorf("create the session repository: %w", err)
	}
	hooks := filepath.Join(tmp, "cloudfield-hooks")
	if err = os.Mkdir(hooks, 0o700); err != nil {
		return fmt.Errorf("create the session repository: %w", err)
	}
	script := "#!/bin/sh\nexec " + shellquote.QuoteAlways(h.cfg.HookCommand) + " carry-hook\n"
	if err = os.WriteFile(filepath.Join(hooks, "pre-receive"), []byte(script), 0o700); err != nil {
		return fmt.Errorf("create the session repository: %w", err)
	}
	for _, kv := range [][2]string{
		{"core.hooksPath", filepath.Join(path, "cloudfield-hooks")},
		{"receive.denyDeletes", "true"},
		{"receive.denyNonFastForwards", "false"},
		{"receive.advertisePushOptions", "true"},
		{"receive.fsckObjects", "true"},
		{"transfer.hideRefs", "refs/cloudfield"},
		{"gc.auto", "0"},
	} {
		if _, err = h.git(ctx, tmp, nil, "config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	if err = os.Rename(tmp, path); err != nil {
		// Another request of the session created it first.
		if _, statErr := os.Stat(filepath.Join(path, "HEAD")); statErr == nil {
			return nil
		}
		return fmt.Errorf("create the session repository: %w", err)
	}
	return nil
}

// git runs git in dir with the server's neutral environment plus env.
func (h *Handler) git(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	argv := args
	if dir != "" {
		argv = append([]string{"-C", dir}, args...)
	}
	cmd := exec.CommandContext(ctx, h.cfg.GitPath, argv...)
	cmd.Env = append(h.baseEnv(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// baseEnv is built from nothing, so no trace or credential setting of the
// server's own environment reaches a git child.
func (h *Handler) baseEnv() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + h.home,
		"XDG_CONFIG_HOME=" + h.home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	}
}

// lock takes the one push slot of a session repository, waiting up to
// lockWait; it returns false when the wait ran out.
func (h *Handler) lock(ctx context.Context, path string) (func(), bool) {
	h.mu.Lock()
	slot, ok := h.slots[path]
	if !ok {
		slot = make(chan struct{}, 1)
		h.slots[path] = slot
	}
	h.mu.Unlock()
	timer := time.NewTimer(h.lockWait)
	defer timer.Stop()
	select {
	case slot <- struct{}{}:
		return func() { <-slot }, true
	case <-timer.C:
		return nil, false
	case <-ctx.Done():
		return nil, false
	}
}
