package gitengine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// BasePack writes a pack of every object base reaches in ws's repository
// and nothing else, so a host fills a checkout disk from it without the
// repository's other branches.
func (e *Engine) BasePack(ctx context.Context, ws domain.WorkspaceID, base string, w io.Writer) error {
	if !validObjectID(base) {
		return fmt.Errorf("%w: %q", ErrInvalidObjectID, base)
	}
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return err
	}
	return e.packObjects(ctx, repo, []string{base}, nil, w)
}

// FillCheckoutFromPack is fillPreparedCheckout on a host, which has no
// workspace repository: it makes a repository at dir from a pack BasePack
// wrote, checks base out on PreparedBranch and gives it to uid:gid. As in
// a clone, origin is a repository the VM cannot reach until the VM sets the
// workspace's upstream, so a push fails rather than going nowhere, and
// origin/<baseBranch> is the base.
func FillCheckoutFromPack(ctx context.Context, gitPath string, pack io.Reader, base, baseBranch, dir string, uid, gid int) error {
	if !validObjectID(base) {
		return fmt.Errorf("%w: %q", ErrInvalidObjectID, base)
	}
	home, err := os.MkdirTemp("", "cloudfield-git-home-")
	if err != nil {
		return fmt.Errorf("gitengine: create an empty git home: %w", err)
	}
	defer func() { _ = os.Remove(home) }()
	e := &Engine{cfg: Config{GitPath: gitPath}, noExecDir: home}
	format := "sha1"
	if len(base) == 64 {
		format = "sha256"
	}
	if _, err = e.git(ctx, "", "init", "--quiet", "--object-format="+format, dir); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, gitPath, "-C", dir, "-c", "safe.directory=*", "index-pack", "--stdin")
	cmd.Env = e.gitEnv()
	cmd.Stdin = pack
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("gitengine: index the checkout's pack: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	for _, args := range [][]string{
		{"remote", "add", "origin", "/dev/null"},
		{"checkout", "--quiet", "-b", PreparedBranch, base},
	} {
		if _, err = e.git(ctx, dir, args...); err != nil {
			return err
		}
	}
	if baseBranch != "" {
		if _, err = e.git(ctx, dir, "update-ref", "refs/remotes/origin/"+baseBranch, base); err != nil {
			return err
		}
	}
	return ChownCheckout(dir, uid, gid)
}
