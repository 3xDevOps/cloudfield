package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// packWaitDelay bounds how long a pack process's exec.Cmd.Wait may block on
// its stdout/stderr copy goroutines after the git process is gone (killed by
// ctx cancellation or exited on its own).
const packWaitDelay = 3 * time.Second

// UploadPack serves a client fetch/clone: it execs git upload-pack on the
// workspace bare repo with stdio streamed to the arguments. Returns the git
// process exit code; err is non-nil only when the process could not be
// resolved or started.
func (e *Engine) UploadPack(ctx context.Context, ws domain.WorkspaceID, stdin io.Reader, stdout, stderr io.Writer) (exitCode int, err error) {
	return e.servePack(ctx, ws, "upload-pack", stdin, stdout, stderr)
}

// ReceivePack serves a client push: it execs git receive-pack on the
// workspace bare repo with stdio streamed to the arguments. Pushes to any
// branch are allowed, except that the repo's update hook (see engine.go)
// refuses non-fast-forward updates to server-owned aether/run-* and
// cloudfield/run-* branches.
// After a successful push it publishes git.branch for any watched run
// branch whose tip changed.
func (e *Engine) ReceivePack(ctx context.Context, ws domain.WorkspaceID, stdin io.Reader, stdout, stderr io.Writer) (exitCode int, err error) {
	before := e.watchedBranchTips(ctx, ws)
	finish, err := e.startPush(ctx, ws)
	if err != nil {
		return -1, err
	}
	code, err := e.servePack(ctx, ws, "receive-pack", stdin, stdout, stderr)
	finish()
	if err == nil && code == 0 {
		if repo, rerr := e.existingRepoPath(ws); rerr == nil {
			e.adoptDefaultBranch(ctx, repo)
		}
		after := e.watchedBranchTips(ctx, ws)
		for run, tip := range after {
			if tip != "" && tip != before[run] {
				e.publishBranch(ctx, run, before[run], tip)
			}
		}
	}
	return code, err
}

// pushGate is, under e.mu, a workspace's member pushes in flight and its
// running evidence gc: both at once only when the gc stopped waiting for
// the pushes (startGC).
type pushGate struct {
	pushes int
	// idle closes when pushes drops to zero.
	idle chan struct{}
	// gc is non-nil while the gc runs and closes when it ends.
	gc chan struct{}
}

// startPush counts a push into ws as in flight until the returned func
// runs. It first waits for an evidence gc running in ws, whose prune
// deletes a push's quarantine and every object no ref reaches yet; a gc
// waiting for the workspace's locks does not hold it back (startGC).
func (e *Engine) startPush(ctx context.Context, ws domain.WorkspaceID) (func(), error) {
	for {
		e.mu.Lock()
		g := e.pushGates[ws]
		if g == nil {
			g = &pushGate{}
			e.pushGates[ws] = g
		}
		if g.gc == nil {
			if g.pushes == 0 {
				g.idle = make(chan struct{})
			}
			g.pushes++
			e.mu.Unlock()
			return func() {
				e.mu.Lock()
				defer e.mu.Unlock()
				if g.pushes--; g.pushes == 0 {
					close(g.idle)
					if g.gc == nil {
						delete(e.pushGates, ws)
					}
				}
			}, nil
		}
		gc := g.gc
		e.mu.Unlock()
		select {
		case <-gc:
		case <-ctx.Done():
			return nil, fmt.Errorf("gitengine: wait for the evidence gc in %s: %w", ws, ctx.Err())
		}
	}
}

// startGC marks the evidence gc in ws running, holding back the pushes that
// start until end runs, when no push is in flight or overdue is set; a push
// still in flight then may fail, as it would without the wait. Otherwise
// it marks nothing and returns a channel that closes once none is.
func (e *Engine) startGC(ws domain.WorkspaceID, overdue bool) (pushed <-chan struct{}, end func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	g := e.pushGates[ws]
	if g != nil && g.pushes > 0 && !overdue {
		return g.idle, nil
	}
	if g == nil {
		g = &pushGate{}
		e.pushGates[ws] = g
	}
	g.gc = make(chan struct{})
	return nil, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		close(g.gc)
		g.gc = nil
		if g.pushes == 0 {
			delete(e.pushGates, ws)
		}
	}
}

func (e *Engine) servePack(ctx context.Context, ws domain.WorkspaceID, service string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return -1, err
	}
	// Transport touches are also convergence points for repository policy.
	// This keeps repos created before a policy change safe without requiring
	// a separate maintenance pass.
	if configureErr := e.configureWorkspaceRepo(ctx, repo); configureErr != nil {
		return -1, configureErr
	}
	args := []string{"-c", "safe.directory=*"}
	var bound int64
	refused := new(atomic.Bool)
	gitOut, gitErr := stdout, stderr
	if service == "receive-pack" {
		// The branch is the artifact: no push may delete one. Forced ref
		// updates stay allowed everywhere except aether/run-* and
		// cloudfield/run-*, where the repo's update hook refuses
		// non-fast-forwards.
		args = append(args, "-c", "receive.denyDeletes=true")
		// The bound is the repository's own setting when it has one, so
		// passing it with -c, which outranks that setting, changes nothing.
		if bound, err = e.workspaceBound(ctx, repo, defaultPushBound); err != nil {
			return -1, err
		}
		args = append(args, "-c", boundKey+"="+strconv.FormatInt(bound, 10))
		gitOut, gitErr = &refusalWatch{w: stdout, seen: refused}, &refusalWatch{w: stderr, seen: refused}
	}
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, append(args, service, repo)...)
	cmd.Env = e.gitEnv()
	cmd.Stdout = gitOut
	cmd.Stderr = gitErr
	cmd.WaitDelay = packWaitDelay
	// os/exec cannot interrupt a caller-supplied Writer that blocks in
	// Write, even when WaitDelay expires. The real SSH channel supports a
	// half-close, so preserve its read side while signaling that no more
	// pack output will be written. Generic closers are used only as a
	// fallback for test pipes and other non-file writers; closing a caller's
	// *os.File (for example os.Stderr) would be an unsafe side effect.

	// Feed stdin through our own *os.File pipe instead of handing the
	// reader to exec: exec's managed stdin copy blocks Wait until the
	// reader returns, and not even WaitDelay can abandon it (it closes the
	// pipe, then still waits for the copy goroutine - which is stuck in
	// Read on the SSH channel, not in Write). A client that holds the
	// channel open, or ctx cancellation during a stalled exchange, would
	// pin the handler forever. With an *os.File the child reads the fd
	// directly and Wait never waits on stdin; our copy goroutine unwinds
	// when the channel closes, without blocking servePack's return.
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return -1, fmt.Errorf("gitengine: stdin pipe: %w", err)
	}
	cmd.Stdin = stdinR
	pushed := &pushPackCounter{}
	copied := make(chan bool, 1)
	go func() {
		if service != "receive-pack" {
			_, _ = io.Copy(stdinW, stdin)
			_ = stdinW.Close()
			return
		}
		// Once git stops reading, the rest of the push is still read, and
		// counted, so a refusal can name the pack's size.
		_, copyErr := io.Copy(&discardOnError{w: stdinW}, io.TeeReader(stdin, pushed))
		_ = stdinW.Close()
		copied <- copyErr == nil
	}()
	defer func() {
		_ = stdinR.Close()
		_ = stdinW.Close() // unblocks a copy stuck writing to a full pipe
	}()

	if err = cmd.Start(); err != nil {
		return -1, fmt.Errorf("gitengine: git %s: %w", service, err)
	}
	// CommandContext stops watching ctx as soon as Process.Wait returns, but
	// Wait still waits for stdout/stderr copies. Keep this independent hook
	// alive until servePack itself returns so a blocked caller writer can be
	// released after the child has already exited.
	cancelDone := make(chan struct{})
	stopCancel := context.AfterFunc(ctx, func() {
		unblockPackWriter(stdout)
		unblockPackWriter(stderr)
		close(cancelDone)
	})
	defer func() {
		if !stopCancel() {
			<-cancelDone
		}
	}()

	err = cmd.Wait()
	if refused.Load() {
		_ = stdinR.Close()
		whole := false
		timer := time.NewTimer(snapshotTimeout)
		select {
		case whole = <-copied:
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
		// A client that grants the channel no window blocks the write; the
		// transfer, and the workspace its caller holds, must not wait on it.
		told := make(chan struct{})
		go func() {
			defer close(told)
			_, _ = io.WriteString(stderr, pushRefusal(repo, bound, pushed.size.Load(), whole))
		}()
		select {
		case <-told:
		case <-time.After(packWaitDelay):
		case <-ctx.Done():
		}
	}
	if err != nil {
		if errors.Is(err, exec.ErrWaitDelay) {
			// git exited cleanly; only the stdio copies were abandoned
			// because the client kept the channel open.
			return 0, nil
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return -1, fmt.Errorf("gitengine: git %s: %w", service, err)
	}
	return 0, nil
}

// unblockPackWriter releases an os/exec output-copy goroutine without
// needlessly tearing down the caller's input side. SSH channels and TCP
// connections expose CloseWrite, while small in-process writers generally
// only provide Close.
func unblockPackWriter(w io.Writer) {
	if c, ok := w.(interface{ CloseWrite() error }); ok {
		_ = c.CloseWrite()
		return
	}
	if _, ok := w.(*os.File); ok {
		return
	}
	if c, ok := w.(io.Closer); ok {
		_ = c.Close()
	}
}

// discardOnError writes to w until a write fails, then discards the rest.
type discardOnError struct {
	w      io.Writer
	failed bool
}

func (d *discardOnError) Write(p []byte) (int, error) {
	if !d.failed {
		if _, err := d.w.Write(p); err != nil {
			d.failed = true
		}
	}
	return len(p), nil
}

// pushPackCounter counts the pack of a push: what follows the pkt-lines of
// its commands and push options, from the pack's "PACK" signature on.
type pushPackCounter struct {
	header  []byte
	skip    int
	flushed bool
	inPack  bool
	broken  bool
	size    atomic.Int64
}

func (c *pushPackCounter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 && !c.broken {
		switch {
		case c.inPack:
			c.size.Add(int64(len(p)))
			return n, nil
		case c.skip > 0:
			k := min(c.skip, len(p))
			c.skip -= k
			p = p[k:]
			continue
		}
		k := min(4-len(c.header), len(p))
		c.header = append(c.header, p[:k]...)
		p = p[k:]
		if len(c.header) < 4 {
			continue
		}
		header := string(c.header)
		c.header = c.header[:0]
		if c.flushed && header == "PACK" {
			c.inPack = true
			c.size.Add(4)
			continue
		}
		length, err := strconv.ParseUint(header, 16, 16)
		c.broken = err != nil
		c.flushed = length == 0
		if length > 4 {
			c.skip = int(length) - 4
		}
	}
	return n, nil
}

// watchedBranchTips resolves the current bare-repo tip of every
// registry-known run branch in ws. Unborn branches map to "".
func (e *Engine) watchedBranchTips(ctx context.Context, ws domain.WorkspaceID) map[domain.RunID]string {
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		return nil
	}
	e.mu.Lock()
	branches := make(map[domain.RunID]string)
	for run, info := range e.registry {
		if info.workspace == ws {
			branches[run] = info.branch
		}
	}
	e.mu.Unlock()

	tips := make(map[domain.RunID]string, len(branches))
	for run, branch := range branches {
		tip, err := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
		if err != nil || !isSHA(tip) {
			tip = ""
		}
		tips[run] = tip
	}
	return tips
}

func isSHA(s string) bool {
	if len(s) < 40 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}
