package endpoint

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/forgetest"
	"github.com/cloudfield-ai/cloudfield/internal/github"
)

// children records every git child the endpoint runs against the forge and
// then runs it.
type children struct {
	mu   sync.Mutex
	cmds []*exec.Cmd
}

func (c *children) run(cmd *exec.Cmd) error {
	c.mu.Lock()
	c.cmds = append(c.cmds, cmd)
	c.mu.Unlock()
	return cmd.Run()
}

func (c *children) all() []*exec.Cmd {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.cmds)
}

func holdsToken(s string) bool {
	return slices.ContainsFunc(github.TokenForms(forgetest.Token), func(form string) bool { return strings.Contains(s, form) })
}

// TestForwardOutputRedactsTokenAcrossChunks holds that the forward's error
// carries no form of the login, though the forge's answer splits it across
// writes.
func TestForwardOutputRedactsTokenAcrossChunks(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	header := forgetest.BasicAuth(forgetest.Token)
	e.h.exec = func(cmd *exec.Cmd) error {
		for _, chunk := range []string{
			"remote: forgetest: refs/heads/" + testBranch + " is protected (authorization: " + header[:12],
			header[12:20],
			header[20:] + ")\n",
			"remote: token " + forgetest.Token[:7], forgetest.Token[7:] + "\n",
			"!\trefs/heads/" + testBranch + ":refs/heads/" + testBranch + "\t[remote rejected] (pre-receive hook declined)\n",
		} {
			if _, err := io.WriteString(cmd.Stdout, chunk); err != nil {
				return err
			}
		}
		return errors.New("exit status 1")
	}
	err := e.h.forward(t.Context(), e.h.repoPath(testRun, testWS), e.fullName, forgetest.Token, testBranch, e.base, "", nil)
	var forge *errForge
	if !errors.As(err, &forge) {
		t.Fatalf("forward = %v, want the forge's refusal", err)
	}
	if holdsToken(forge.msg) || !strings.Contains(forge.msg, "[remote rejected]") {
		t.Fatalf("forward's refusal = %q, want it redacted with git's reason", forge.msg)
	}
}

// TestForwardTokenOnlyInChildEnv holds that the login reaches only the
// environment of the git child that talks to the forge, never its argv, the
// server's files or the session's repository.
func TestForwardTokenOnlyInChildEnv(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	rec := &children{}
	e.h.exec = rec.run
	e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("push: %v\n%s", err, out)
	}
	cmds := rec.all()
	if len(cmds) == 0 {
		t.Fatal("no git child talked to the forge")
	}
	key := "http." + e.f.URL + "/.extraHeader"
	for _, cmd := range cmds {
		if slices.ContainsFunc(cmd.Args, holdsToken) {
			t.Fatalf("a forge child's argv holds the login: %q", cmd.Args)
		}
		carried := false
		for i, kv := range cmd.Env {
			if !holdsToken(kv) {
				continue
			}
			name, _, _ := strings.Cut(kv, "=")
			value, ok := strings.CutPrefix(name, "GIT_CONFIG_VALUE_")
			if !ok || !slices.Contains(cmd.Env, "GIT_CONFIG_KEY_"+value+"="+key) {
				t.Fatalf("env entry %d of a forge child holds the login outside %s: %q", i, key, name)
			}
			carried = true
		}
		if !carried {
			t.Fatalf("forge child %q went without the login", cmd.Args)
		}
	}
	err := filepath.WalkDir(filepath.Dir(e.h.home), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if holdsToken(string(b)) {
			t.Errorf("%s holds the login", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if out := e.git(t, e.work, "ls-remote", "origin"); holdsToken(out) {
		t.Fatalf("the session sees the login: %s", out)
	}
}

// TestProofUsesOnlyFakeForge holds that the endpoint reaches the forge only
// at the address its Forge options name.
func TestProofUsesOnlyFakeForge(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	rec := &children{}
	e.h.exec = rec.run
	e.commit(t, "a.txt", "a")
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		t.Fatalf("push: %v\n%s", err, out)
	}
	for _, cmd := range rec.all() {
		for _, arg := range cmd.Args {
			if strings.Contains(arg, "://") && !strings.Contains(arg, e.f.URL) {
				t.Fatalf("a forge child named %q, not the fake forge %s", arg, e.f.URL)
			}
		}
	}
	reqs := e.f.Requests()
	if !slices.ContainsFunc(reqs, func(r forgetest.Request) bool { return strings.HasSuffix(r.Path, "/git-receive-pack") }) {
		t.Fatalf("the fake forge received no push: %+v", reqs)
	}
	if !slices.ContainsFunc(reqs, func(r forgetest.Request) bool { return strings.HasPrefix(r.Path, "/repos/"+e.fullName+"/") }) {
		t.Fatalf("the fake forge received no rules read: %+v", reqs)
	}
}

// TestBranchAPIPathKeepsSlashes holds that a branch is sent to the API with
// its slashes as path separators and every segment escaped.
func TestBranchAPIPathKeepsSlashes(t *testing.T) {
	for branch, want := range map[string]string{
		"fix":               "fix",
		"cloudfield/fix":    "cloudfield/fix",
		"cloudfield/a b#c":  "cloudfield/a%20b%23c",
		"cloudfield/50%/x?": "cloudfield/50%25/x%3F",
	} {
		if got := branchPath(branch); got != want {
			t.Errorf("branchPath(%q) = %q, want %q", branch, got, want)
		}
	}
}
