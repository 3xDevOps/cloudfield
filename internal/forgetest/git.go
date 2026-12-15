package forgetest

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// RepoOptions shape a fake repository. DefaultBranch is "main" when empty.
// WorkflowDefault is the repository's default_workflow_permissions, "read"
// when empty; a non-zero WorkflowStatus makes that read answer the status
// instead. A push that updates a branch named in Protected is refused.
type RepoOptions struct {
	Private         bool
	DefaultBranch   string
	WorkflowDefault string
	WorkflowStatus  int
	Protected       []string
}

type repo struct {
	id       int
	fullName string
	dir      string
	opts     RepoOptions
	pulls    []*PullRequest
}

var (
	errMergeConflict = errors.New("merge conflict")
	errBaseMoved     = errors.New("base branch was modified")
)

const preReceive = `#!/bin/sh
status=0
while read old new ref; do
	if grep -qxF "$ref" forgetest-protected; then
		echo "forgetest: $ref is protected (authorization: $HTTP_AUTHORIZATION)" >&2
		status=1
	fi
done
exit $status
`

// CreateRepo makes fullName, an owner/name, with one commit holding
// README.md on its default branch, and returns that commit.
func (f *Forge) CreateRepo(fullName string, opts RepoOptions) string {
	f.tb.Helper()
	owner, name, ok := strings.Cut(fullName, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		f.tb.Fatalf("forgetest: repository %q is not owner/name", fullName)
	}
	if opts.DefaultBranch == "" {
		opts.DefaultBranch = "main"
	}
	if opts.WorkflowDefault == "" {
		opts.WorkflowDefault = "read"
	}
	dir := filepath.Join(f.root, owner, name+".git")
	f.mustGit(f.root, "", "init", "-q", "--bare", "-b", opts.DefaultBranch, dir)
	opts.Protected = slices.Clone(opts.Protected)
	writeProtected(f.tb, dir, opts.Protected)
	if err := os.WriteFile(filepath.Join(dir, "hooks", "pre-receive"), []byte(preReceive), 0o700); err != nil {
		f.tb.Fatalf("forgetest: %v", err)
	}
	blob := f.mustGit(dir, "# "+name+"\n", "hash-object", "-w", "--stdin")
	tree := f.mustGit(dir, "100644 blob "+blob+"\tREADME.md\n", "mktree")
	commit := f.mustGit(dir, "", "commit-tree", tree, "-m", "Initial commit")
	f.mustGit(dir, "", "update-ref", "refs/heads/"+opts.DefaultBranch, commit)

	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.repos[fullName]; exists {
		f.tb.Fatalf("forgetest: repository %s exists", fullName)
	}
	f.repos[fullName] = &repo{id: len(f.repos) + 1, fullName: fullName, dir: dir, opts: opts}
	return commit
}

// SetProtected protects branch of fullName, or lifts its protection: a
// push that updates a protected branch is refused, and the API reports it
// protected and with rules.
func (f *Forge) SetProtected(fullName, branch string, protected bool) {
	f.tb.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repos[fullName]
	if rp == nil {
		f.tb.Fatalf("forgetest: no repository %s", fullName)
		return
	}
	rp.opts.Protected = slices.DeleteFunc(rp.opts.Protected, func(b string) bool { return b == branch })
	if protected {
		rp.opts.Protected = append(rp.opts.Protected, branch)
	}
	writeProtected(f.tb, rp.dir, rp.opts.Protected)
}

func writeProtected(tb testing.TB, dir string, branches []string) {
	tb.Helper()
	var protected strings.Builder
	for _, branch := range branches {
		protected.WriteString("refs/heads/" + branch + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "forgetest-protected"), []byte(protected.String()), 0o600); err != nil {
		tb.Fatalf("forgetest: %v", err)
	}
}

// Ref is the object ref names in fullName, or "" when it does not exist.
func (f *Forge) Ref(fullName, ref string) string {
	f.mu.Lock()
	rp := f.repos[fullName]
	f.mu.Unlock()
	if rp == nil {
		return ""
	}
	return f.ref(rp, ref)
}

func (f *Forge) ref(rp *repo, ref string) string {
	out, err := f.git(rp.dir, "", "rev-parse", "--verify", "-q", ref+"^{object}")
	if err != nil {
		return ""
	}
	return out
}

func (f *Forge) serveGit(w http.ResponseWriter, r *http.Request, fullName string) {
	f.mu.Lock()
	rp := f.repos[fullName]
	f.mu.Unlock()
	if rp == nil {
		http.Error(w, "Repository not found.", http.StatusNotFound)
		return
	}
	push := r.URL.Query().Get("service") == "git-receive-pack" || strings.HasSuffix(r.URL.Path, "/git-receive-pack")
	env := []string{"GIT_PROJECT_ROOT=" + f.root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "HOME=" + f.root}
	switch {
	case authorized(r.Header.Get("Authorization")):
		// git http-backend serves receive-pack only to an authenticated user.
		env = append(env, "REMOTE_USER="+Login)
	case push || rp.opts.Private || r.Header.Get("Authorization") != "":
		w.Header().Set("WWW-Authenticate", `Basic realm="GitHub"`)
		http.Error(w, "Invalid username or token.", http.StatusUnauthorized)
		return
	}
	// net/http/cgi refuses a chunked body, which git sends for a request
	// larger than http.postBuffer.
	if r.ContentLength < 0 {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.Body, r.ContentLength, r.TransferEncoding = io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
	}
	(&cgi.Handler{Path: f.gitPath, Args: []string{"http-backend"}, Dir: f.root, Env: env}).ServeHTTP(w, r)
}

// authorized accepts Token as Basic (any user name), Bearer or token.
func authorized(header string) bool {
	scheme, value, _ := strings.Cut(header, " ")
	switch strings.ToLower(scheme) {
	case "bearer", "token":
		return value == Token
	case "basic":
		decoded, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return false
		}
		_, password, _ := strings.Cut(string(decoded), ":")
		return password == Token
	}
	return false
}

// merge writes the merge of head into base as GitHub's merge method does:
// "merge" with both parents, "squash" and "rebase" as one commit on base.
func (f *Forge) merge(rp *repo, base, head, method, title string) (string, error) {
	baseSHA := f.ref(rp, "refs/heads/"+base)
	if baseSHA == "" {
		return "", fmt.Errorf("base branch %s does not exist", base)
	}
	tree, err := f.git(rp.dir, "", "merge-tree", "--write-tree", baseSHA, head)
	if err != nil {
		return "", errMergeConflict
	}
	tree, _, _ = strings.Cut(tree, "\n")
	args := []string{"commit-tree", tree, "-p", baseSHA, "-m", title}
	if method == "merge" {
		args = append(args, "-p", head)
	}
	commit, err := f.git(rp.dir, "", args...)
	if err != nil {
		return "", err
	}
	if _, err := f.git(rp.dir, "", "update-ref", "refs/heads/"+base, commit, baseSHA); err != nil {
		return "", errBaseMoved
	}
	return commit, nil
}

func (f *Forge) mustGit(dir, stdin string, args ...string) string {
	f.tb.Helper()
	out, err := f.git(dir, stdin, args...)
	if err != nil {
		f.tb.Fatalf("forgetest: %v", err)
	}
	return out
}

func (f *Forge) git(dir, stdin string, args ...string) (string, error) {
	cmd := exec.Command(f.gitPath, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + f.root, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=" + Login, "GIT_AUTHOR_EMAIL=" + Login + "@users.noreply.github.com",
		"GIT_COMMITTER_NAME=GitHub", "GIT_COMMITTER_EMAIL=noreply@github.com",
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}
