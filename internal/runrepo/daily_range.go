package runrepo

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// PushBase reads the default branch at the checked push destination and
// the name and tip to count from for a push (the default for a new branch).
func (s *Service) PushBase(ctx context.Context, run Execution, target PushTarget, head string) (string, string, string, error) {
	if !cleanText(target.Remote, 256) || strings.HasPrefix(target.Remote, "-") || strings.ContainsAny(target.Remote, "/\\:") || !validPushRepository(target.Repository) {
		return "", "", "", errors.New("runrepo: explicit remote and push repository are required")
	}
	if !validOID(head) {
		return "", "", "", errors.New("runrepo: head must be a full object ID")
	}
	if err := s.branch(ctx, run, target.HeadBranch); err != nil {
		return "", "", "", err
	}
	out, err := s.git(ctx, run, false, "remote", "get-url", "--push", "--all", target.Remote)
	urls, err := complete(out, err)
	if err != nil {
		return "", "", "", err
	}
	if strings.TrimSuffix(urls, "\n") != target.Repository {
		return "", "", "", fmt.Errorf("runrepo: remote %q push destination is not %s: %s", target.Remote, target.Repository, strings.TrimSpace(urls))
	}
	out, err = s.gitAtPushURL(ctx, run, false, target.Repository, []string{"ls-remote", "--symref"}, "HEAD", "refs/heads/"+target.HeadBranch)
	listed, err := complete(out, err)
	if err != nil {
		return "", "", "", err
	}
	var defaultBranch, defaultTip, branchTip string
	for _, line := range strings.Split(listed, "\n") {
		value, ref, _ := strings.Cut(line, "\t")
		switch {
		case ref != "HEAD" && ref != "refs/heads/"+target.HeadBranch:
		case strings.HasPrefix(value, "ref: refs/heads/"):
			defaultBranch = strings.TrimPrefix(value, "ref: refs/heads/")
		case ref == "HEAD":
			defaultTip = value
		default:
			branchTip = value
		}
	}
	if defaultBranch == "" || !validOID(defaultTip) {
		return "", "", "", fmt.Errorf("runrepo: %s names no default branch", target.Repository)
	}
	from, name := branchTip, target.HeadBranch
	if from == "" {
		from, name = defaultTip, defaultBranch
	}
	if !validOID(from) {
		return "", "", "", fmt.Errorf("runrepo: invalid object ID for %s at %s", name, target.Repository)
	}
	return defaultBranch, name, from, nil
}

// PushRange is what a push of head to target adds at the destination, read
// from the destination itself: its default branch and, newest first, at
// most limit+1 commits of head it does not hold yet, counted from
// target's branch there or, for a new branch, from its default branch.
func (s *Service) PushRange(ctx context.Context, run Execution, target PushTarget, head string, limit int) (string, []protocol.RunGitCommit, error) {
	defaultBranch, name, from, err := s.PushBase(ctx, run, target, head)
	if err != nil {
		return "", nil, err
	}
	_, err = s.git(ctx, run, false, "cat-file", "-e", from+"^{commit}")
	if commandErr := (*CommandError)(nil); errors.As(err, &commandErr) && commandErr.Cause == nil {
		return "", nil, fmt.Errorf("runrepo: %s at %s has commits this checkout does not have; fetch it first", name, target.Repository)
	}
	if err != nil {
		return "", nil, err
	}
	commits, err := s.commits(ctx, run, limit+1, from+".."+head)
	return defaultBranch, commits, err
}
