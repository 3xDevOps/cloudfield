package gitengine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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

// packOverBound is a pack refused at the workspace's bound: size bytes, or
// at least size when counting it was cut short. refs digests the
// repository's ref tips the pack left out: the same HEAD costs less once
// another ref holds its objects.
type packOverBound struct {
	size   int64
	whole  bool
	detail string
	refs   [sha256.Size]byte
}

func (p *packOverBound) Error() string {
	return fmt.Sprintf("%v: %s: %s", errPackTooLarge, describeSize(p.size, p.whole), p.detail)
}

func (p *packOverBound) Unwrap() error { return errPackTooLarge }

func describeSize(n int64, whole bool) string {
	if whole {
		return fmt.Sprintf("%d bytes", n)
	}
	return fmt.Sprintf("at least %d bytes", n)
}

// countingReader counts what is read through it, for a reader on another
// goroutine.
type countingReader struct {
	r io.Reader
	n atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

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

// pushRefusal is what a member whose push of a size-byte pack git refused at
// bound reads after git's own "pack exceeds maximum allowed size".
func pushRefusal(repo string, bound, size int64, whole bool) string {
	return fmt.Sprintf("cloudfield: this push's pack is %s, over %s, the bound on what one push adds to this workspace. To raise it, an operator runs on the server:\n  %s\n",
		describeSize(size, whole), describeBound(bound), raiseBoundCommand(repo))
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
	pack   *packOverBound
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
	return fmt.Sprintf("Cloudfield did not %s %s, over %s, this workspace's bound. %s To raise it, an operator runs on the server:\n%s",
		what, describeSize(p.pack.size, p.pack.whole), describeBound(p.bound), kept, raiseBoundCommand(p.repo))
}

// PublishRefusedNotePrefix starts every PublishRefusedNote.
const PublishRefusedNotePrefix = "Cloudfield did not publish branch "

// PublishRefusedNote is what an ended session's page says about err, a
// publish refused at its workspace's bound, and whether err is one. The
// session's checkout is kept until its commits are published.
func PublishRefusedNote(err error) (string, bool) {
	var p *publishTooLarge
	if !errors.As(err, &p) || p.commit {
		return "", false
	}
	return fmt.Sprintf("%s%s: its new commits are %s, over %s, this workspace's bound. The commits are kept with the session's checkout and are published at the next cleanup retry after the bound is raised. To raise it, an operator runs on the server: %s",
		PublishRefusedNotePrefix, p.branch, describeSize(p.pack.size, p.pack.whole), describeBound(p.bound), raiseBoundCommand(p.repo)), true
}

// publishRefusedNoteWords matches PublishRefusedNote's words exactly, with
// the branch and repository path free of spaces and semicolons.
var publishRefusedNoteWords = regexp.MustCompile(`^` + regexp.QuoteMeta(PublishRefusedNotePrefix) +
	`[^\s;]{1,255}: its new commits are (at least )?[0-9]{1,19} bytes, over [0-9]{1,19} bytes( \([0-9]{1,10} [GM]iB\))?, this workspace's bound\. ` +
	regexp.QuoteMeta("The commits are kept with the session's checkout and are published at the next cleanup retry after the bound is raised. To raise it, an operator runs on the server: git -C ") +
	`/[^\s;]{1,1000} config ` + regexp.QuoteMeta(boundKey+" <bytes>") + `$`)

// IsPublishRefusedNote reports whether note is in PublishRefusedNote's words,
// so a reason that only ends like one is not taken for it.
func IsPublishRefusedNote(note string) bool {
	return publishRefusedNoteWords.MatchString(note)
}

// packRefusal is the head a publish was refused for, at bound, and whether
// the session has been told.
type packRefusal struct {
	head    string
	bound   int64
	refusal *publishTooLarge
	episode string
	told    bool
}

// publishBound is the bound a publish of head into repo runs under. A head
// already refused at that bound, or whose counted pack is still over it,
// fails again at once while the repository's refs stay as they were: the
// diff watch and checkout cleanup retry a failed publish on every check, and
// each retry would copy up to the bound again only to be refused. Such a
// retry tells the session if it could not be told before, or if the bound
// changed.
func (e *Engine) publishBound(ctx context.Context, key domain.RunID, repo, head string) (int64, error) {
	bound, err := e.workspaceBound(ctx, repo, defaultPublishBound)
	if err != nil {
		return 0, err
	}
	e.mu.Lock()
	r, ok := e.refused[key]
	e.mu.Unlock()
	if !ok || r.head != head {
		return bound, nil
	}
	if tips, tipsErr := e.git(ctx, repo, "for-each-ref", "--format=%(objectname)"); tipsErr != nil || sha256.Sum256([]byte(tips)) != r.refusal.pack.refs {
		return bound, nil
	}
	if r.bound != bound {
		if !r.refusal.pack.whole || bound >= r.refusal.pack.size {
			return bound, nil
		}
		refusal := *r.refusal
		refusal.bound = bound
		r.bound, r.refusal, r.told = bound, &refusal, false
	}
	return 0, e.tellRefusal(ctx, key, r)
}

// refusePublish turns a publish of head refused at bound into the refusal a
// person and the agent read, and tells the session once for the tip the
// branch is at (before) and the bound: a later HEAD refused while both stay
// is not told again. Any other error passes through.
func (e *Engine) refusePublish(ctx context.Context, key domain.RunID, meta runMeta, repo, head, before string, bound int64, err error) error {
	var pack *packOverBound
	if !errors.As(err, &pack) {
		return err
	}
	r := packRefusal{
		head: head, bound: bound, episode: "publish:" + before,
		refusal: &publishTooLarge{branch: meta.Branch, repo: repo, bound: bound, pack: pack},
	}
	e.mu.Lock()
	prior, ok := e.refused[key]
	e.mu.Unlock()
	r.told = ok && prior.told && prior.episode == r.episode && prior.bound == bound
	return e.tellRefusal(ctx, key, r)
}

// refuseCommit is refusePublish for the server's commit of a session's
// changes staged on head. A later commit is a new attempt, so nothing is
// remembered.
func (e *Engine) refuseCommit(ctx context.Context, key domain.RunID, meta runMeta, repo, head string, bound int64, err error) error {
	var pack *packOverBound
	if !errors.As(err, &pack) {
		return err
	}
	return e.tellRefusal(ctx, key, packRefusal{
		episode: "commit:" + head,
		refusal: &publishTooLarge{branch: meta.Branch, repo: repo, bound: bound, commit: true, pack: pack},
	})
}

// tellRefusal tells the session about r unless it was told, remembers a
// publish refusal with whether the telling worked, and returns the refusal.
// The inbox refuses a key used again with other words, so the key carries
// everything the words do.
func (e *Engine) tellRefusal(ctx context.Context, key domain.RunID, r packRefusal) error {
	var tellErr error
	if !r.told && e.cfg.TellRun != nil {
		run, _ := domain.ParentRun(key)
		idempotency := "pack-refused:" + string(key) + ":" + r.episode + ":" + strconv.FormatInt(r.refusal.bound, 10) + ":" + describeSize(r.refusal.pack.size, r.refusal.pack.whole)
		if tellErr = e.cfg.TellRun(ctx, run, r.refusal.notice(), idempotency); tellErr != nil {
			tellErr = fmt.Errorf("gitengine: tell session %s: %w", run, tellErr)
		}
	}
	r.told = r.told || tellErr == nil
	if r.head != "" {
		e.mu.Lock()
		e.refused[key] = r
		e.mu.Unlock()
	}
	if tellErr != nil {
		return errors.Join(r.refusal, tellErr)
	}
	return r.refusal
}

func (e *Engine) forgetRefusal(key domain.RunID) {
	e.mu.Lock()
	delete(e.refused, key)
	e.mu.Unlock()
}

// receiveSessionPack copies into repo, from source, the objects of head that
// repo lacks, as one pack of at most bound bytes. git fetch honours no
// max-input-size, so index-pack --max-input-size writes the pack and stops
// at the bound, into a quarantine that is dropped on refusal. The pack leaves
// out everything reachable from the repository's refs, so a merge of what
// the repository already holds costs only the merge. guest marks objects
// from a VM, indexed under the guest-receive limits.
func (e *Engine) receiveSessionPack(ctx context.Context, run domain.RunID, repo, source, head string, bound int64, guest bool) error {
	if e.hasObject(ctx, repo, head) {
		return nil
	}
	tips, err := e.git(ctx, repo, "for-each-ref", "--format=%(objectname)")
	if err != nil {
		return err
	}
	objects := filepath.Join(repo, "objects")
	quarantine, err := os.MkdirTemp(objects, "tmp_objdir-incoming-")
	if err != nil {
		return fmt.Errorf("gitengine: quarantine objects of session %s: %w", run, err)
	}
	defer func() { _ = os.RemoveAll(quarantine) }()
	// pack reads the source and the repository, whose refs it walks to leave
	// out what the repository holds; incoming is where the pack lands.
	pack, incoming := filepath.Join(quarantine, "pack"), filepath.Join(quarantine, "incoming")
	for dir, borrowed := range map[string]string{
		pack:     filepath.Join(source, "objects") + "\n" + objects + "\n",
		incoming: objects + "\n",
	} {
		if err = os.MkdirAll(filepath.Join(dir, "info"), 0o700); err != nil {
			return fmt.Errorf("gitengine: quarantine objects of session %s: %w", run, err)
		}
		if err = os.WriteFile(filepath.Join(dir, "info", "alternates"), []byte(borrowed), 0o600); err != nil {
			return fmt.Errorf("gitengine: quarantine objects of session %s: %w", run, err)
		}
	}
	var input strings.Builder
	input.WriteString(head + "\n")
	for _, tip := range strings.Fields(tips) {
		input.WriteString("^" + tip + "\n")
	}
	config := []string{"-C", repo, "-c", "safe.directory=*"}
	env := e.gitEnv()
	if guest {
		config, env = append(config, guestReceiveConfig...), guestReceiveEnv(env)
	}
	packCmd := exec.CommandContext(ctx, e.cfg.GitPath, append(slices.Clone(config), "pack-objects", "--revs", "--stdout", "-q")...)
	packCmd.Env = append(slices.Clone(env), "GIT_OBJECT_DIRECTORY="+pack)
	packCmd.Stdin = strings.NewReader(input.String())
	var packStderr, indexStderr bytes.Buffer
	packCmd.Stderr = &packStderr
	stream, err := packCmd.StdoutPipe()
	if err != nil {
		return err
	}
	indexCmd := exec.CommandContext(ctx, e.cfg.GitPath, append(slices.Clone(config), "index-pack", "--stdin", "--max-input-size="+strconv.FormatInt(bound, 10))...)
	indexCmd.Env = append(slices.Clone(env), "GIT_OBJECT_DIRECTORY="+incoming)
	counted := &countingReader{r: stream}
	indexCmd.Stdin = counted
	indexCmd.Stderr = &indexStderr
	if err = packCmd.Start(); err != nil {
		return fmt.Errorf("gitengine: pack objects of session %s: %w", run, err)
	}
	indexErr := indexCmd.Run()
	refused := indexErr != nil && strings.Contains(indexStderr.String(), packTooLargeMarker)
	switch {
	case refused:
		// Count the rest of the pack, so the refusal names its size, for at
		// most the deadline a diff watch's publish runs under.
		countCtx, cancel := context.WithTimeout(ctx, snapshotTimeout)
		stop := context.AfterFunc(countCtx, func() { _ = packCmd.Process.Kill() })
		_, _ = io.Copy(io.Discard, counted)
		stop()
		cancel()
	case indexErr != nil:
		_ = packCmd.Process.Kill()
	}
	packErr := packCmd.Wait()
	switch {
	case refused:
		return &packOverBound{size: counted.n.Load(), whole: packErr == nil, detail: strings.TrimSpace(indexStderr.String()), refs: sha256.Sum256([]byte(tips))}
	case indexErr == nil && packErr != nil:
		return fmt.Errorf("gitengine: pack objects of session %s: %w: %s", run, packErr, strings.TrimSpace(packStderr.String()))
	case indexErr != nil:
		return fmt.Errorf("gitengine: receive objects of session %s: %w: %s %s", run, indexErr,
			strings.TrimSpace(indexStderr.String()), strings.TrimSpace(packStderr.String()))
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

// publishPack copies head's objects from source into ws's repository and
// moves ref there from before to head, returning the branch's tip. It holds
// the workspace's lock shared throughout: the evidence gc, which holds it
// alone, prunes the quarantine and every object no ref reaches yet.
func (e *Engine) publishPack(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repo, source, ref, head, before string, bound int64, guest bool) (string, error) {
	lock := e.repoLock(ws)
	lock.RLock()
	defer lock.RUnlock()
	if err := e.receiveSessionPack(ctx, run, repo, source, head, bound, guest); err != nil {
		return "", err
	}
	return e.moveRunRef(ctx, run, repo, ref, head, before)
}

// moveRunRef points ref at head, whose objects receiveSessionPack brought
// in, if ref still names before: a publish moves the branch only to the
// commit it checked, never to whatever a concurrent publish staged since.
// When ref moved meanwhile to a descendant of head, a later publish landed
// and its tip is returned.
func (e *Engine) moveRunRef(ctx context.Context, run domain.RunID, repo, ref, head, before string) (string, error) {
	if _, err := e.git(ctx, repo, "rev-list", "--quiet", "--objects", head, "--not", "--all"); err != nil {
		return "", fmt.Errorf("gitengine: publish session branch %s: the repository lacks objects of %s: %w", run, head, err)
	}
	_, casErr := e.git(ctx, repo, "update-ref", "-m", "cloudfield: publish session "+string(run), ref, head, before)
	if casErr == nil {
		return head, nil
	}
	now, _ := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", ref)
	if now == head || (now != "" && e.isAncestor(ctx, repo, head, now)) {
		return now, nil
	}
	return "", fmt.Errorf("gitengine: publish session branch %s: %w", run, casErr)
}

// keepUnpublished tries once to publish a checkout's HEAD that is not on
// its published branch, and refuses to let the checkout go when that, or
// telling whether there is such a HEAD, fails for any reason: removal drops
// the only copy of those commits. Checkout cleanup tries again later. Only a
// checkout with no identity record or no workspace repository, whose HEAD
// no publish could ever carry, goes. A HEAD the branch already contains,
// such as one a member fast-forwarded past, is not published again, and a
// branch a member deleted is not brought back. A VM may be stopped, so its
// HEAD is the one publishStaged finds.
func (e *Engine) keepUnpublished(ctx context.Context, run domain.RunID, checkout string) error {
	if _, err := os.Stat(checkout); err != nil {
		return nil
	}
	meta, err := e.readRunMeta(run)
	if errors.Is(err, ErrRunMetadataNotFound) {
		return nil
	}
	if err == nil {
		if meta.VM {
			_, err = e.publishStaged(ctx, run, meta)
		} else {
			var repo, tip, head string
			if repo, tip, err = e.publishedTip(ctx, run, meta); err == nil && tip != "" {
				if head, err = e.checkoutHead(ctx, run, checkout); err == nil && head != tip && !e.isAncestor(ctx, repo, head, tip) {
					_, err = e.publishRunBranch(ctx, run)
				}
			}
		}
	}
	if err != nil && !errors.Is(err, ErrRepoNotFound) {
		return fmt.Errorf("gitengine: keep the checkout of session %s, whose commits are not published: %w", run, err)
	}
	return nil
}

// publishedTip is run's workspace repository and its branch's tip there, ""
// when the branch is gone.
func (e *Engine) publishedTip(ctx context.Context, run domain.RunID, meta runMeta) (repo, tip string, err error) {
	_, ref, err := publishRefs(run, meta)
	if err != nil {
		return "", "", err
	}
	if repo, err = e.existingRepoPath(meta.Workspace); err != nil {
		return "", "", err
	}
	tip, _ = e.git(ctx, repo, "rev-parse", "--verify", "--quiet", ref)
	return repo, tip, nil
}

// publishStaged publishes, from the session's store alone, the HEAD a VM's
// last publish staged there, when the run branch lacks it: the VM may be
// stopped. A branch a member deleted is not brought back. It returns that
// HEAD, or "" when there is nothing to publish.
func (e *Engine) publishStaged(ctx context.Context, run domain.RunID, meta runMeta) (string, error) {
	repo, tip, err := e.publishedTip(ctx, run, meta)
	if err != nil || tip == "" {
		return "", err
	}
	staged, _, err := publishRefs(run, meta)
	if err != nil {
		return "", err
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	head, err := e.git(ctx, store, "rev-parse", "--verify", "--quiet", staged)
	if err != nil || head == tip || e.isAncestor(ctx, repo, head, tip) {
		return "", nil
	}
	bound, err := e.publishBound(ctx, run, repo, head)
	if err != nil {
		return "", err
	}
	return head, e.importVMHead(ctx, run, meta, repo, store, head, tip, bound)
}
