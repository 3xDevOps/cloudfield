package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// The bounds on the pack one member push, or one session commit or branch
// publish, adds to a workspace repository. The repository's own boundKey
// replaces both for that workspace, and 0 there lifts the bound, as it does
// for git. It is read from the workspace repository alone, which no session
// can write.
const (
	defaultPushBound    int64 = 2 << 30
	defaultPublishBound int64 = 512 << 20
	boundKey                  = "receive.maxInputSize"
)

// packTooLargeMarker is how git's index-pack and unpack-objects refuse a pack
// over --max-input-size or receive.maxInputSize.
const packTooLargeMarker = "pack exceeds maximum allowed size"

// errPackTooLarge marks a receive refused at the workspace's bound.
var errPackTooLarge = errors.New("gitengine: pack exceeds the workspace's bound")

// workspaceBound is repo's boundKey, def when the repository sets none.
func (e *Engine) workspaceBound(ctx context.Context, repo string, def int64) (int64, error) {
	out, err := e.git(ctx, repo, "config", "--local", "--type=int", "--get", boundKey)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return def, nil
	}
	if err != nil {
		return 0, fmt.Errorf("gitengine: read %s of %s: %w", boundKey, repo, err)
	}
	n, err := strconv.ParseInt(out, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("gitengine: %s of %s is %q, not a byte count", boundKey, repo, out)
	}
	if n == 0 {
		return math.MaxInt64, nil
	}
	return n, nil
}

func describeBound(n int64) string {
	switch {
	case n%(1<<30) == 0:
		return fmt.Sprintf("%d bytes (%d GiB)", n, n>>30)
	case n%(1<<20) == 0:
		return fmt.Sprintf("%d bytes (%d MiB)", n, n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}

func raiseBoundCommand(repo string) string {
	return "git -C " + repo + " config " + boundKey + " <bytes>"
}

// pushRefusal is what a member whose push git refused at bound reads after
// git's own "pack exceeds maximum allowed size".
func pushRefusal(repo string, bound int64) string {
	return fmt.Sprintf("cloudfield: this push is over %s, the bound on what one push adds to this workspace. To raise it, an operator runs on the server:\n  %s\n",
		describeBound(bound), raiseBoundCommand(repo))
}

// refusalWatch passes git's output on and records whether git refused a pack
// at the bound. Each stream has its own watch, sharing seen.
type refusalWatch struct {
	w    io.Writer
	tail []byte
	seen *atomic.Bool
}

func (r *refusalWatch) Write(p []byte) (int, error) {
	if !r.seen.Load() {
		joined := append(r.tail, p...)
		if bytes.Contains(joined, []byte(packTooLargeMarker)) {
			r.seen.Store(true)
		}
		r.tail = append([]byte(nil), joined[max(0, len(joined)-len(packTooLargeMarker)+1):]...)
	}
	return r.w.Write(p)
}

// publishTooLarge is a session commit or branch publish refused for adding
// more than its workspace's bound. The session keeps what it refused.
type publishTooLarge struct {
	branch string
	repo   string
	bound  int64
	commit bool
}

func (p *publishTooLarge) Error() string {
	return "gitengine: " + strings.ReplaceAll(p.notice(), "\n", " ")
}

func (p *publishTooLarge) Unwrap() error { return errPackTooLarge }

// notice is the refusal as the session's page and its agent read it.
func (p *publishTooLarge) notice() string {
	what := fmt.Sprintf("publish branch %s: its new commits are", p.branch)
	kept := "The commits stay in the session; the next publish after the bound is raised carries them."
	if p.commit {
		what = fmt.Sprintf("commit this session's changes to branch %s: they are", p.branch)
		kept = "The changes stay in the session's checkout."
	}
	return fmt.Sprintf("Cloudfield did not %s over %s, this workspace's bound. %s To raise it, an operator runs on the server:\n%s",
		what, describeBound(p.bound), kept, raiseBoundCommand(p.repo))
}

// packRefusal is the head a publish was refused for, at bound.
type packRefusal struct {
	head  string
	bound int64
	err   error
}

// publishBound is the bound a publish of head into repo runs under. A head
// already refused at that bound fails again at once: the diff watch retries a
// failed publish on every check, and each retry would copy up to the bound
// again only to be refused.
func (e *Engine) publishBound(ctx context.Context, key domain.RunID, repo, head string) (int64, error) {
	bound, err := e.workspaceBound(ctx, repo, defaultPublishBound)
	if err != nil {
		return 0, err
	}
	e.mu.Lock()
	r, ok := e.refused[key]
	e.mu.Unlock()
	if ok && r.head == head && r.bound == bound {
		return 0, r.err
	}
	return bound, nil
}

// refusePublish turns a publish of head refused at bound into the refusal a
// person and the agent read, and tells the session once for the tip the
// branch is at (before) and the bound. Any other error passes through.
func (e *Engine) refusePublish(ctx context.Context, key domain.RunID, meta runMeta, repo, head, before string, bound int64, err error) error {
	if !errors.Is(err, errPackTooLarge) {
		return err
	}
	refusal := e.tellRefusal(ctx, key, &publishTooLarge{branch: meta.Branch, repo: repo, bound: bound}, "publish:"+before)
	e.mu.Lock()
	e.refused[key] = packRefusal{head: head, bound: bound, err: refusal}
	e.mu.Unlock()
	return refusal
}

// refuseCommit is refusePublish for the server's commit of a session's
// changes staged on head.
func (e *Engine) refuseCommit(ctx context.Context, key domain.RunID, meta runMeta, repo, head string, bound int64, err error) error {
	if !errors.Is(err, errPackTooLarge) {
		return err
	}
	return e.tellRefusal(ctx, key, &publishTooLarge{branch: meta.Branch, repo: repo, bound: bound, commit: true}, "commit:"+head)
}

func (e *Engine) tellRefusal(ctx context.Context, key domain.RunID, refusal *publishTooLarge, episode string) error {
	if e.cfg.TellRun == nil {
		return refusal
	}
	run, _ := domain.ParentRun(key)
	idempotency := "pack-refused:" + string(key) + ":" + episode + ":" + strconv.FormatInt(refusal.bound, 10)
	if err := e.cfg.TellRun(ctx, run, refusal.notice(), idempotency); err != nil {
		return errors.Join(refusal, fmt.Errorf("gitengine: tell session %s: %w", run, err))
	}
	return refusal
}

// receiveSessionPack copies into repo, from source, the objects of head that
// repo lacks, as one pack of at most bound bytes. git fetch honours no
// max-input-size, so index-pack --max-input-size writes the pack and stops
// at the bound, into a quarantine that is dropped on refusal; the fetch that
// follows then finds every object present and only moves the ref.
func (e *Engine) receiveSessionPack(ctx context.Context, run domain.RunID, repo, source, head string, bound int64) error {
	if e.hasObject(ctx, repo, head) {
		return nil
	}
	tips, err := e.git(ctx, repo, "for-each-ref", "--format=%(objectname)")
	if err != nil {
		return err
	}
	// The pack leaves out what the repository holds, as far as the source
	// can read it; a missing tip prints "<id> missing".
	held, err := e.gitInput(ctx, source, e.gitEnv(), []byte(tips+"\n"), "cat-file", "--batch-check=%(objectname)")
	if err != nil {
		return err
	}
	var haves []string
	for _, id := range strings.Split(held, "\n") {
		if validObjectID(id) {
			haves = append(haves, id)
		}
	}
	objects := filepath.Join(repo, "objects")
	quarantine, err := os.MkdirTemp(objects, "tmp_objdir-incoming-")
	if err != nil {
		return fmt.Errorf("gitengine: quarantine objects of session %s: %w", run, err)
	}
	defer func() { _ = os.RemoveAll(quarantine) }()
	if _, err = borrowObjects(quarantine, objects, run); err != nil {
		return err
	}
	incoming := filepath.Join(quarantine, "objects")

	pack, writer := io.Pipe()
	packed := make(chan error, 1)
	go func() {
		packErr := e.packObjects(ctx, source, []string{head}, haves, writer)
		_ = writer.CloseWithError(packErr)
		packed <- packErr
	}()
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, "-C", repo, "-c", "safe.directory=*",
		"index-pack", "--stdin", "--max-input-size="+strconv.FormatInt(bound, 10))
	cmd.Env = append(e.gitEnv(), "GIT_OBJECT_DIRECTORY="+incoming)
	cmd.Stdin = pack
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	indexErr := cmd.Run()
	_ = pack.CloseWithError(io.ErrClosedPipe)
	packErr := <-packed
	switch {
	case indexErr != nil && strings.Contains(stderr.String(), packTooLargeMarker):
		return fmt.Errorf("%w: %s", errPackTooLarge, strings.TrimSpace(stderr.String()))
	case packErr != nil:
		return fmt.Errorf("gitengine: receive objects of session %s: %w", run, packErr)
	case indexErr != nil:
		return fmt.Errorf("gitengine: receive objects of session %s: %w: %s", run, indexErr, strings.TrimSpace(stderr.String()))
	}
	files, err := os.ReadDir(filepath.Join(incoming, "pack"))
	if err != nil {
		return fmt.Errorf("gitengine: receive objects of session %s: %w", run, err)
	}
	// git reads a pack through its index, so the index moves last.
	for _, index := range []bool{false, true} {
		for _, f := range files {
			if strings.HasSuffix(f.Name(), ".idx") != index {
				continue
			}
			if err = os.Rename(filepath.Join(incoming, "pack", f.Name()), filepath.Join(objects, "pack", f.Name())); err != nil {
				return fmt.Errorf("gitengine: receive objects of session %s: %w", run, err)
			}
		}
	}
	return nil
}
