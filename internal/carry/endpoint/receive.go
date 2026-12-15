package endpoint

import (
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func (h *Handler) serveReceive(w http.ResponseWriter, r *http.Request, run *domain.Run, ws *domain.Workspace, rest string) {
	ctx := r.Context()
	branch, _, _ := branchOf(run, ws.ID)
	repo, err := h.ensureRepo(ctx, run, ws, branch)
	if err != nil {
		http.Error(w, "cloudfield: open the session repository: "+err.Error(), http.StatusBadGateway)
		return
	}
	if rest == "info/refs" {
		if err = h.seedLaunchBranch(ctx, run, ws, repo); err != nil {
			slog.Warn("endpoint: show the forge's branch named at launch", "run", run.ID, "error", err)
		}
		h.advertise(w, r, repo, "git-receive-pack", nil)
		return
	}
	unlock, ok := h.lock(ctx, repo)
	if !ok {
		http.Error(w, msgPushBusy, http.StatusServiceUnavailable)
		return
	}
	defer unlock()
	nonce, err := newNonce()
	if err != nil {
		http.Error(w, "cloudfield: "+err.Error(), http.StatusInternalServerError)
		return
	}
	h.addPush(nonce, &push{run: string(run.ID), ws: string(ws.ID), repo: repo})
	defer h.dropPush(nonce)
	socket, err := h.ready()
	if err != nil {
		http.Error(w, "cloudfield: "+err.Error(), http.StatusBadGateway)
		return
	}
	h.rpc(w, r, repo, "receive-pack", []string{envSocket + "=" + socket, envNonce + "=" + nonce})
}

func newNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make a push nonce: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// advertise answers info/refs for service from repo.
func (h *Handler) advertise(w http.ResponseWriter, r *http.Request, repo, service string, config []string) {
	args := append(slices.Clone(config), strings.TrimPrefix(service, "git-"), "--stateless-rpc", "--advertise-refs", repo)
	cmd := exec.CommandContext(r.Context(), h.cfg.GitPath, args...)
	cmd.Env = append(h.baseEnv(), gitProtocol(r)...)
	out, err := cmd.Output()
	if err != nil {
		http.Error(w, fmt.Sprintf("cloudfield: list the refs: %v", err), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
	w.Header().Set("Cache-Control", "no-cache")
	if r.Header.Get("Git-Protocol") == "" {
		line := "# service=" + service + "\n"
		_, _ = fmt.Fprintf(w, "%04x%s0000", len(line)+4, line)
	}
	_, _ = w.Write(out)
}

// rpc runs service for a POST in repo, its body as input.
func (h *Handler) rpc(w http.ResponseWriter, r *http.Request, repo, service string, env []string, config ...string) {
	body := io.Reader(r.Body)
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, "cloudfield: read the request: "+err.Error(), http.StatusBadRequest)
			return
		}
		defer func() { _ = gz.Close() }()
		body = gz
	}
	args := append(slices.Clone(config), service, "--stateless-rpc", repo)
	cmd := exec.CommandContext(r.Context(), h.cfg.GitPath, args...)
	cmd.Env = append(append(h.baseEnv(), gitProtocol(r)...), env...)
	cmd.Stdin = body
	w.Header().Set("Content-Type", "application/x-git-"+service+"-result")
	w.Header().Set("Cache-Control", "no-cache")
	cmd.Stdout = w
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// The answer has begun; git's own report reaches the client in it.
		slog.Warn("endpoint: git "+service, "repo", repo, "error", err, "stderr", strings.TrimSpace(stderr.String()))
	}
}

func gitProtocol(r *http.Request) []string {
	if v := r.Header.Get("Git-Protocol"); v != "" && !strings.ContainsAny(v, "\x00\n") {
		return []string{"GIT_PROTOCOL=" + v}
	}
	return nil
}

// verdict is the end of a push's checks.
type verdict struct {
	kind  carry.RefusalKind
	lines []string
}

// check runs the receive rules over a push and, when they pass, forwards
// its one ref. The first rule that fails refuses the whole push.
func (h *Handler) check(ctx context.Context, p *push, req hookRequest) hookResult {
	run, err := h.cfg.Store.GetRun(ctx, domain.RunID(p.run))
	if err != nil {
		return hookResult{Lines: []string{"cloudfield: look up the session: " + err.Error()}}
	}
	ws, err := h.cfg.Store.GetWorkspace(ctx, domain.WorkspaceID(p.ws))
	if err != nil {
		return hookResult{Lines: []string{"cloudfield: look up the workspace: " + err.Error()}}
	}
	owner, err := h.cfg.Carry.Owner(ctx, run.ID)
	if err != nil {
		return hookResult{Lines: []string{"cloudfield: look up the owner of the session: " + err.Error()}}
	}
	c := push1{h: h, run: run, ws: ws, owner: owner, repo: p.repo, req: req}
	c.branch, c.base, c.baseCommit = branchOf(run, ws.ID)
	lines, v, err := c.decide(ctx)
	if err != nil {
		return hookResult{Lines: []string{"cloudfield: " + err.Error()}}
	}
	if v == nil {
		return hookResult{Lines: lines, OK: true}
	}
	cmdOf := command{}
	if len(req.Commands) > 0 {
		cmdOf = req.Commands[0]
	}
	if _, err = h.cfg.Carry.Refuse(ctx, carry.Refusal{
		RunID: run.ID, WorkspaceID: ws.ID, Kind: v.kind, Ref: cmdOf.Ref, Old: cmdOf.Old, New: cmdOf.New,
		Message: strings.Join(v.lines, "\n"),
	}); err != nil {
		v.lines = append(v.lines, "cloudfield: record the refusal: "+err.Error())
	}
	return hookResult{Lines: v.lines}
}

// push1 is one push being checked.
type push1 struct {
	h                        *Handler
	run                      *domain.Run
	ws                       *domain.Workspace
	owner                    domain.MemberID
	repo                     string
	req                      hookRequest
	branch, base, baseCommit string
	env                      []string
	// forced holds the old commits of the allowed force pushes this push uses.
	forced []string
}

func refuse(kind carry.RefusalKind, lines ...string) *verdict {
	return &verdict{kind: kind, lines: lines}
}

func (c *push1) decide(ctx context.Context) ([]string, *verdict, error) {
	req := c.req
	env, err := quarantineEnv(c.repo, req)
	if err != nil {
		return nil, nil, err
	}
	c.env = env
	if req.PushOptions > 0 {
		return nil, refuse(carry.RefusePushOption, msgPushOption), nil
	}
	ref := "refs/heads/" + c.branch
	for _, cmd := range req.Commands {
		if c.branch != "" && cmd.Ref == ref {
			continue
		}
		if strings.HasPrefix(cmd.Ref, "refs/tags/") {
			return nil, refuse(carry.RefuseTag, msgTagRefused), nil
		}
		return nil, refuse(carry.RefuseRef, msgRefOnly(c.branch, cmd.Ref), msgHowToPush(c.branch)), nil
	}
	if len(req.Commands) != 1 {
		return nil, nil, errors.New("the push updates no ref")
	}
	cmd := req.Commands[0]
	if cmd.New == zeroID {
		return nil, refuse(carry.RefuseDelete, msgDelete(c.branch)), nil
	}
	tip, err := c.sessionTip(ctx)
	if err != nil {
		return nil, nil, err
	}
	if nonZero(cmd.Old) != tip {
		return nil, refuse(carry.RefuseStale, msgStale(c.branch)), nil
	}
	if c.branch == c.base {
		return nil, refuse(carry.RefuseDefaultBranch, msgDefaultBranch(c.branch, c.repoName())), nil
	}
	fullName, onForge := carry.GitHubRepository(c.ws.Origin)
	if !onForge {
		return c.keep(ctx, cmd)
	}
	return c.toForge(ctx, fullName, cmd)
}

// descends refuses cmd, with a force-push request, when its new commit
// does not descend from from and no force push of from..new is allowed.
// An allowed one is used once the push is accepted.
func (c *push1) descends(ctx context.Context, from string, cmd command) (*verdict, error) {
	if from == "" || from == zeroID || slices.Contains(c.forced, from) {
		return nil, nil
	}
	ff, err := c.ancestor(ctx, from, cmd.New)
	if err != nil || ff {
		return nil, err
	}
	ref := "refs/heads/" + c.branch
	allowed, err := c.h.cfg.Carry.ForcePushAllowed(ctx, c.run.ID, c.ws.ID, c.repoName(), ref, from, cmd.New)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return c.askRewrite(ctx, ref, command{Old: from, New: cmd.New, Ref: cmd.Ref}), nil
	}
	c.forced = append(c.forced, from)
	return nil, nil
}

func (c *push1) repoName() string {
	if name, ok := carry.GitHubRepository(c.ws.Origin); ok {
		return name
	}
	return c.ws.Name
}

// sessionTip is the branch's tip in the session repository; "" when it has
// none. Pushes are checked one at a time, so it is the tip a push moves.
func (c *push1) sessionTip(ctx context.Context) (string, error) {
	return c.h.refTip(ctx, c.repo, "refs/heads/"+c.branch)
}

// toForge applies the rules that read the forge, then forwards. The tip
// the forge's branch is expected at decides ancestry, the force-push
// allowance, the workflow diff and the lease.
func (c *push1) toForge(ctx context.Context, fullName string, cmd command) ([]string, *verdict, error) {
	h := c.h
	token, _, err := h.cfg.Credentials.Credentials(ctx, c.owner)
	if err != nil {
		return nil, c.askLogin(ctx, err), nil
	}
	refs, err := h.lsRemote(ctx, fullName, token, c.branch, c.base)
	if err != nil {
		return nil, refuse(carry.RefuseForgeUnreachable, msgUnreachable(err)), nil
	}
	if c.branch == refs.head {
		return nil, refuse(carry.RefuseDefaultBranch, msgDefaultBranch(c.branch, fullName)), nil
	}
	fwd, forwarded, err := h.lastForward(ctx, c.run.ID, c.ws.ID, c.branch, fullName)
	if err != nil {
		return nil, nil, err
	}
	if !forwarded && refs.branch != "" {
		if !c.namedAtLaunch() {
			return nil, refuse(carry.RefuseForeignBranch, msgForeign(c.branch, fullName)), nil
		}
		if cmd.Old == zeroID {
			return nil, refuse(carry.RefuseStale, msgExistsUnfetched(c.branch, fullName)), nil
		}
	}
	if err = h.fetchForge(ctx, c.repo, fullName, token, c.branch, c.base, refs); err != nil {
		return nil, refuse(carry.RefuseForgeUnreachable, msgUnreachable(err)), nil
	}
	// The forge's tip the forward is leased on: the server's own last
	// forward while the session repository holds it, or else what the forge
	// has now, as for a branch named at launch or one whose last forward
	// no repository held when the session repository was rebuilt.
	expected := refs.branch
	if forwarded {
		held, herr := h.refTip(ctx, c.repo, fwd.Head)
		if herr != nil {
			return nil, nil, herr
		}
		if held != "" {
			expected = fwd.Head
		}
	}
	if v, derr := c.descends(ctx, expected, cmd); v != nil || derr != nil {
		return nil, v, derr
	}
	from := cmp.Or(expected, c.baseCommit)
	baseTip := ""
	if refs.base != "" {
		baseTip = forgeBaseRef
	}
	changed, err := c.workflowChanges(ctx, from, cmd.New, baseTip)
	if err != nil {
		return nil, nil, err
	}
	if len(changed) > 0 {
		return nil, refuse(carry.RefuseWorkflow, msgWorkflow(changed, c.base)), nil
	}
	protected, err := h.protected(ctx, fullName, token, c.branch)
	if err != nil {
		return nil, refuse(carry.RefuseForgeUnreachable, fmt.Sprintf(msgRulesUnread, c.branch, err)), nil
	}
	if protected {
		return nil, c.askProtected(ctx, cmd, fullName), nil
	}
	if err = h.forward(ctx, c.repo, fullName, token, c.branch, cmd.New, expected, c.env); err != nil {
		var forge *errForge
		if errors.As(err, &forge) {
			return nil, refuse(carry.RefuseForgeRefused, msgForgeRefused(forge.msg)), nil
		}
		return nil, refuse(carry.RefuseForgeUnreachable, msgUnreachable(err)), nil
	}
	return c.accepted(ctx, fullName, cmd, msgForwarded(c.branch, fullName, expected, cmd.New))
}

// keep accepts a push for a workspace whose origin takes no pushes from
// Cloudfield, and asks a person to publish the branch.
func (c *push1) keep(ctx context.Context, cmd command) ([]string, *verdict, error) {
	if v, err := c.descends(ctx, cmd.Old, cmd); v != nil || err != nil {
		return nil, v, err
	}
	baseTip, err := c.workspaceTip(ctx)
	if err != nil {
		return nil, nil, err
	}
	changed, err := c.workflowChanges(ctx, cmp.Or(nonZero(cmd.Old), c.baseCommit), cmd.New, baseTip)
	if err != nil {
		return nil, nil, err
	}
	if len(changed) > 0 {
		return nil, refuse(carry.RefuseWorkflow, msgWorkflow(changed, c.base)), nil
	}
	if _, err = c.publish(ctx, cmd); err != nil {
		return nil, nil, err
	}
	return c.accepted(ctx, "", cmd, msgKept(carryHost(c.ws.Origin)), fmt.Sprintf(msgKeptAsked, c.memberName(ctx)))
}

// accepted records the push's head as the branch's last forward;
// repository is "" for a kept branch.
func (c *push1) accepted(ctx context.Context, repository string, cmd command, lines ...string) ([]string, *verdict, error) {
	h := c.h
	if err := h.cfg.Store.PutCarryForward(ctx, store.CarryForward{
		RunID: c.run.ID, WorkspaceID: c.ws.ID, Branch: c.branch, Repository: repository, Head: cmd.New, ForwardedAt: time.Now(),
	}); err != nil {
		return nil, nil, fmt.Errorf("record the forward: %w", err)
	}
	for _, old := range c.forced {
		if err := h.cfg.Carry.ForcePushed(ctx, c.run.ID, c.ws.ID, c.repoName(), "refs/heads/"+c.branch, old, cmd.New); err != nil {
			lines = append(lines, "cloudfield: "+err.Error())
		}
	}
	if err := h.cfg.Carry.Accepted(ctx, c.run.ID, c.ws.ID, "refs/heads/"+c.branch); err != nil {
		lines = append(lines, "cloudfield: "+err.Error())
	}
	if repository != "" {
		if err := h.cfg.Carry.LoginWorked(ctx, c.owner); err != nil {
			lines = append(lines, "cloudfield: "+err.Error())
		}
	}
	h.note(ctx, c.run, "push", fmt.Sprintf(msgEndpointNote, c.run.ID, c.branch))
	return lines, nil, nil
}

// workspaceTip is the base branch's tip in the workspace repository, whose
// objects the session repository borrows; "" when it has none.
func (c *push1) workspaceTip(ctx context.Context) (string, error) {
	if c.base == "" {
		return "", nil
	}
	repo, err := c.h.cfg.Repos.CarryRepo(ctx, c.ws.ID)
	if err != nil {
		return "", err
	}
	return c.h.refTip(ctx, repo.Path, "refs/heads/"+c.base)
}

func (c *push1) namedAtLaunch() bool {
	return c.ws.ID == c.run.WorkspaceID && c.run.BranchSource == domain.BranchLaunch
}

func (c *push1) askRewrite(ctx context.Context, ref string, cmd command) *verdict {
	line := msgRewrite(c.branch, c.memberName(ctx), cmd.Old, cmd.New)
	n, _ := c.rewritten(ctx, cmd.Old, cmd.New)
	r := carry.Request{RunID: c.run.ID, WorkspaceID: c.ws.ID, Kind: carry.RequestForcePush, Repository: c.repoName(), Ref: ref, Old: cmd.Old, New: cmd.New, Base: c.base, Rewritten: n}
	if _, err := c.h.cfg.Carry.Raise(ctx, r); err != nil {
		return refuse(carry.RefuseRewrite, line, "cloudfield: raise the request: "+err.Error())
	}
	return refuse(carry.RefuseRewrite, line)
}

func (c *push1) askLogin(ctx context.Context, cause error) *verdict {
	line := msgNoLogin(c.memberName(ctx), cause)
	run := *c.run
	run.WorkspaceID, run.Branch = c.ws.ID, c.branch
	if _, err := c.h.cfg.Carry.RequestLogin(ctx, run, cause); err != nil {
		return refuse(carry.RefuseNoLogin, line, "cloudfield: raise the request: "+err.Error())
	}
	return refuse(carry.RefuseNoLogin, line)
}

// askProtected refuses a push to a branch the forge protects and asks the
// tree's owner to publish it.
func (c *push1) askProtected(ctx context.Context, cmd command, fullName string) *verdict {
	name := c.memberName(ctx)
	id, err := c.raise(ctx, carry.RequestProtected, cmd)
	if err != nil {
		return refuse(carry.RefuseForgeRefused, msgProtected(c.branch, fullName, name, "not asked"), "cloudfield: raise the request: "+err.Error())
	}
	return refuse(carry.RefuseForgeRefused, msgProtected(c.branch, fullName, name, id))
}

func (c *push1) publish(ctx context.Context, cmd command) (string, error) {
	return c.raise(ctx, carry.RequestPublish, cmd)
}

func (c *push1) raise(ctx context.Context, kind carry.RequestKind, cmd command) (string, error) {
	return c.h.cfg.Carry.Raise(ctx, carry.Request{
		RunID: c.run.ID, WorkspaceID: c.ws.ID, Kind: kind, Ref: "refs/heads/" + c.branch,
		Old: cmd.Old, New: cmd.New, Repository: c.repoName(), Base: c.base,
	})
}

func (c *push1) memberName(ctx context.Context) string {
	if m, err := c.h.cfg.Store.GetMember(ctx, c.owner); err == nil && m.DisplayName != "" {
		return m.DisplayName
	}
	return string(c.owner)
}

// ancestor reports whether old is an ancestor of new, with the push's
// objects visible.
func (c *push1) ancestor(ctx context.Context, old, new string) (bool, error) {
	_, err := c.h.git(ctx, c.repo, c.env, "merge-base", "--is-ancestor", old, new)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("compare %s with %s: %w", short(old), short(new), err)
	}
	return true, nil
}

func (c *push1) rewritten(ctx context.Context, old, new string) (int, error) {
	out, err := c.h.git(ctx, c.repo, c.env, "rev-list", "--count", old, "^"+new)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// workflowChanges lists the paths under .github/workflows whose blob in new
// differs from both from's and baseTip's; an added or deleted file counts.
func (c *push1) workflowChanges(ctx context.Context, from, new, baseTip string) ([]string, error) {
	var out string
	var err error
	if from == "" {
		out, err = c.h.git(ctx, c.repo, c.env, "ls-tree", "-r", "--name-only", "-z", new, "--", ".github/workflows/")
	} else {
		out, err = c.h.git(ctx, c.repo, c.env, "diff", "--no-renames", "--name-only", "-z", from, new, "--", ".github/workflows/")
	}
	if err != nil {
		return nil, fmt.Errorf("list the workflow changes: %w", err)
	}
	var changed []string
	for path := range strings.SplitSeq(out, "\x00") {
		if path == "" {
			continue
		}
		if baseTip != "" {
			mine, err := c.blob(ctx, new, path)
			if err != nil {
				return nil, err
			}
			theirs, err := c.blob(ctx, baseTip, path)
			if err != nil {
				return nil, err
			}
			if mine == theirs {
				continue
			}
		}
		changed = append(changed, path)
	}
	return changed, nil
}

// blob is the object id of path in rev, "" when rev has no such path.
func (c *push1) blob(ctx context.Context, rev, path string) (string, error) {
	out, err := c.h.git(ctx, c.repo, c.env, "ls-tree", "-z", rev, "--", path)
	if err != nil {
		return "", fmt.Errorf("read %s at %s: %w", path, short(rev), err)
	}
	fields := strings.Fields(strings.TrimSuffix(out, "\x00"))
	if len(fields) < 3 {
		return "", nil
	}
	return fields[2], nil
}

func nonZero(id string) string {
	if id == zeroID {
		return ""
	}
	return id
}

func carryHost(origin string) string {
	return cmp.Or(carry.OriginHost(origin), "its origin")
}
