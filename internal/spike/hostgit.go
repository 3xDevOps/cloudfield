package spike

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const (
	gitWorkspace = "spike-ws"
	gitImage     = "docker.io/library/buildpack-deps:bookworm-scm"
)

func hostGitCmd(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Spike", "-c", "user.email=spike@localhost"}, args...)...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w: %s", args, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// gitSpec makes the workspace repository once (200 small files), a session
// checkout of it for c's VM, and the spec of a VM whose checkout is on its
// own disk, as kvm_checkout_test.go does. It returns the base commit.
func (h *host) gitSpec(c Call) (*runtime.Spec, string, error) {
	repos := filepath.Join(h.dir, "repos")
	repo := filepath.Join(repos, gitWorkspace+".git")
	if _, err := os.Stat(repo); err != nil {
		seed := filepath.Join(h.dir, "seed")
		_ = os.RemoveAll(seed)
		for i := range 200 {
			sub := filepath.Join(seed, "src", strconv.Itoa(i%20))
			if err := os.MkdirAll(sub, 0o755); err != nil {
				return nil, "", err
			}
			if err := os.WriteFile(filepath.Join(sub, fmt.Sprintf("f%d.txt", i)), []byte(fmt.Sprintf("file %d\n", i)), 0o644); err != nil {
				return nil, "", err
			}
		}
		for _, args := range [][]string{{"init", "--quiet", "--initial-branch=main"}, {"add", "."}, {"commit", "--quiet", "-m", "seed"}} {
			if _, err := hostGitCmd(seed, args...); err != nil {
				return nil, "", err
			}
		}
		if err := os.MkdirAll(repos, 0o755); err != nil {
			return nil, "", err
		}
		if _, err := hostGitCmd(repos, "clone", "--quiet", "--bare", seed, repo); err != nil {
			return nil, "", err
		}
	}
	base, err := hostGitCmd(repo, "rev-parse", "main")
	if err != nil {
		return nil, "", err
	}
	checkout, _, err := h.git.CreateRunCheckoutAt(context.Background(), gitWorkspace, domain.RunID(c.VM), base, "main", "spike", "")
	if err != nil {
		return nil, "", err
	}
	if c.Spec == nil {
		return nil, "", fmt.Errorf("create-git needs a spec")
	}
	spec := *c.Spec
	spec.Image, spec.User = gitImage, "1000:1000"
	spec.WorktreeHostPath, spec.WorktreeMountPath, spec.WorkingDir = checkout, "/workspace", "/workspace"
	spec.Env = map[string]string{"AETHER_RUN_ID": c.VM, "HOME": "/tmp"}
	return &spec, base, nil
}
