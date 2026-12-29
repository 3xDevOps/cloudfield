package gitengine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// BranchNames reads only heads, including session backups. A nil request
// reads the workspace itself rather than the configured source.
func (e *Engine) BranchNames(ctx context.Context, ws domain.WorkspaceID, req *MirrorRequest, query, exclude string, page int) ([]string, bool, error) {
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return nil, false, err
	}
	var refs string
	if req == nil {
		refs, err = e.git(ctx, repo, "for-each-ref", "--format=%(objectname)%09%(refname)", "refs/heads/")
		if err != nil {
			return nil, false, err
		}
	} else {
		if err := e.checkSource(ctx, ws, repo, *req); err != nil {
			return nil, false, err
		}
		var out strings.Builder
		if err := e.mirrorRemote(ctx, repo, *req, "", "", &out); err != nil {
			return nil, false, mirrorErr(classifyFetchError(err), ws, *req, "", "", err)
		}
		refs = out.String()
	}
	const perPage = 50
	var names []string
	query = strings.ToLower(query)
	matched := 0
	for line := range strings.Lines(refs) {
		sha, ref, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		name, ok := strings.CutPrefix(ref, "refs/heads/")
		if !ok || name == exclude || !validObjectID(sha) || !validStartBranch(name) || query != "" && !strings.Contains(strings.ToLower(name), query) {
			continue
		}
		matched++
		if (matched-1)/perPage+1 < page {
			continue
		}
		if len(names) == perPage {
			return names, true, nil
		}
		names = append(names, name)
	}
	return names, false, nil
}

func validStartBranch(name string) bool {
	return name != "HEAD" && utf8.ValidString(name) && validateBranchName(name) == nil && !strings.ContainsAny(name, "\x7f") && !strings.HasSuffix(name, ".lock") && !strings.Contains(name, ".lock/")
}

func (e *Engine) checkSource(ctx context.Context, ws domain.WorkspaceID, repo string, req MirrorRequest) error {
	if err := validateMirrorRequest(req, e.cfg.MirrorFetch != nil); err != nil {
		return mirrorErr(MirrorErrorInvalidRequest, ws, req, "", "", err)
	}
	base, generation, err := e.configuredMirror(ctx, repo)
	if err != nil || generation != req.Generation || base != mirrorBaseRef(req.Branch) {
		return mirrorErr(MirrorErrorInvalidRequest, ws, req, "", "", errors.New("mirror policy changed"))
	}
	return nil
}

// SourceTip fetches a single head into a private, short-lived ref. Even
// fork PRs come from the configured repository, never a contributor URL.
func (e *Engine) SourceTip(ctx context.Context, ws domain.WorkspaceID, req MirrorRequest, branch string, pull int) (string, error) {
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return "", err
	}
	if err = e.checkSource(ctx, ws, repo, req); err != nil {
		return "", err
	}
	if !validStartBranch(branch) || e.checkBranchName(ctx, branch) != nil {
		return "", fmt.Errorf("invalid source branch %q", branch)
	}
	req.Branch = branch
	ref := mirrorBaseRef(branch)
	if pull > 0 {
		ref = fmt.Sprintf("refs/pull/%d/head", pull)
	} else if e.cfg.MirrorFetch == nil {
		// A fetch refspec can DWIM a missing ref to a similarly named
		// tag. Only accept the exact advertised head, never a revision.
		var out strings.Builder
		if err = e.mirrorRemote(ctx, repo, req, ref, "", &out); err != nil {
			return "", mirrorErr(classifyFetchError(err), ws, req, "", "", err)
		}
		var tip string
		for line := range strings.Lines(out.String()) {
			sha, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
			if name == ref && validObjectID(sha) {
				tip = sha
				break
			}
		}
		if tip == "" {
			return "", fmt.Errorf("gitengine: source branch %q has no commit", branch)
		}
		ref = tip
	}
	// Exclude the workspace prune while fetch writes objects not yet
	// reachable from its ref. Fetch straight into the lease so a crash
	// cannot strand an incoming ref outside the retention sweep.
	lock := e.repoLock(ws)
	lock.RLock()
	defer lock.RUnlock()
	now := time.Now().UTC()
	if err = markSourcePins(repo); err != nil {
		return "", err
	}
	incoming := sourcePinRoot + now.Format(time.DateOnly) + "/" + rand.Text()
	if err = e.mirrorRemote(ctx, repo, req, ref, incoming, nil); err != nil {
		return "", mirrorErr(classifyFetchError(err), ws, req, "", "", err)
	}
	commit, err := e.git(ctx, repo, "show-ref", "--verify", "--hash", incoming)
	if err != nil || !validObjectID(commit) {
		return "", fmt.Errorf("gitengine: source ref %q has no commit", ref)
	}
	return commit, nil
}
