package gitengine

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// defaultPublishBound bounds the pack one session branch publish adds to a
// workspace repository. The repository's own boundKey replaces it, as it
// replaces defaultPushBound.
const defaultPublishBound int64 = 512 << 20

// publishIdleTimeout ends a publish whose pack has stopped arriving, as
// guestReceiveIdleTimeout ends a VM's receive.
const publishIdleTimeout = 2 * time.Minute

// publishIndexingTimeout bounds the time a publish spends indexing its
// pack once the whole pack has arrived.
const publishIndexingTimeout = 10 * time.Minute

// errNotForward marks a publish refused because the branch is at a tip the
// session did not publish and its HEAD does not descend from.
var errNotForward = errors.New("gitengine: the branch is not at the session's tip")

// errPackTooLarge marks a receive refused at the workspace's bound.
var errPackTooLarge = errors.New("gitengine: pack exceeds the workspace's bound")

// packOverBound is a pack refused at the workspace's bound: size bytes, or
// at least size when counting it was cut short.
type packOverBound struct {
	size   int64
	whole  bool
	detail string
}

func (p *packOverBound) Error() string {
	return fmt.Sprintf("%v: %s: %s", errPackTooLarge, describeSize(p.size, p.whole), p.detail)
}

func (p *packOverBound) Unwrap() error { return errPackTooLarge }

// countingReader counts what is read through it, for a reader on another
// goroutine, and calls read, when set, after each read that brought bytes
// or reached the end, telling which.
type countingReader struct {
	r    io.Reader
	n    atomic.Int64
	read func(eof bool)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	if c.read != nil && (n > 0 || errors.Is(err, io.EOF)) {
		c.read(errors.Is(err, io.EOF))
	}
	return n, err
}

// packObjectList lists, as pack-objects reads them, the objects rev-list
// finds for revs in source that repo lacks. rev-list can list one repo
// holds, such as a blob a sparse walk misses when the session moved it to
// another directory, and the bound must not charge it.
func (e *Engine) packObjectList(ctx context.Context, source, repo string, env []string, revs string) (string, error) {
	listed, err := e.gitInput(ctx, source, env, []byte(revs), "rev-list", "--objects", "--stdin")
	if err != nil {
		return "", err
	}
	lines := strings.Split(listed, "\n")
	ids := make([]string, 0, len(lines))
	for _, line := range lines {
		id, _, _ := strings.Cut(line, " ")
		ids = append(ids, id)
	}
	missing, err := e.missingObjects(ctx, repo, ids)
	if err != nil {
		return "", err
	}
	var list strings.Builder
	for i, id := range ids {
		if missing[id] {
			list.WriteString(lines[i] + "\n")
		}
	}
	return list.String(), nil
}

// fetchFsckArgs is the index-pack option that checks objects as git fetch
// into repo would: --strict when fetch.fsckObjects, or else
// transfer.fsckObjects, is on, with the repository's fetch.fsck.<msg-id>
// severities and skip list. git 2.43's index-pack takes severities only
// after --strict, which also checks that every object the pack names is in
// it or in repo, as a publish's pack is.
func (e *Engine) fetchFsckArgs(ctx context.Context, repo string) ([]string, error) {
	on := ""
	for _, key := range []string{"fetch.fsckObjects", "transfer.fsckObjects"} {
		out, err := e.git(ctx, repo, "config", "--type=bool", "--get", key)
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("gitengine: read %s of %s: %w", key, repo, err)
		}
		on = out
		break
	}
	if on != "true" {
		return nil, nil
	}
	out, err := e.git(ctx, repo, "config", "--get-regexp", `^fetch\.fsck\.`)
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return nil, fmt.Errorf("gitengine: read fetch.fsck of %s: %w", repo, err)
	}
	var severities []string
	for line := range strings.SplitSeq(out, "\n") {
		key, value, found := strings.Cut(strings.TrimPrefix(line, "fetch.fsck."), " ")
		if found {
			severities = append(severities, key+"="+value)
		}
	}
	if len(severities) == 0 {
		return []string{"--strict"}, nil
	}
	return []string{"--strict=" + strings.Join(severities, ",")}, nil
}

// publishTooLarge is a session commit or branch publish refused for adding
// more than its workspace's bound. The session keeps what it refused.
type publishTooLarge struct {
	branch string
	repo   string
	bound  int64
	commit bool
	pack   *packOverBound
	// refused is a branch publish's refusal, nil for a commit's.
	refused *RefusedPublish
}

func (p *publishTooLarge) Error() string {
	return "gitengine: " + strings.ReplaceAll(p.notice(), "\n", " ")
}

func (p *publishTooLarge) Unwrap() []error {
	if p.refused == nil {
		return []error{errPackTooLarge}
	}
	return []error{errPackTooLarge, p.refused}
}

// RefusedPublish is a session branch Cloudfield did not publish: its
// workspace's bound refused the commits, or a retry found a member moved or
// deleted the branch (Outcome).
type RefusedPublish struct {
	domain.PublishRefusal
}

func (r *RefusedPublish) Error() string {
	return fmt.Sprintf("gitengine: branch %s of session %s not published: %s", r.Branch, r.Key, r.Outcome)
}

// PublishRefusals lists every RefusedPublish err holds, such as one per
// repository from PublishRunBranch.
func PublishRefusals(err error) []domain.PublishRefusal {
	var out []domain.PublishRefusal
	var walk func(error)
	walk = func(err error) {
		switch e := err.(type) {
		case nil:
		case *RefusedPublish:
			out = append(out, e.PublishRefusal)
		case interface{ Unwrap() []error }:
			for _, inner := range e.Unwrap() {
				walk(inner)
			}
		case interface{ Unwrap() error }:
			walk(e.Unwrap())
		}
	}
	walk(err)
	return out
}

// FinalFailure is the failed commit or publish of one repository of a
// session, other than a refusal, or its checkout kept as it holds work its
// branch lacks: its Key and Branch, the Outcome (commit-failed,
// publish-failed or checkout-kept) and, for a publish, the Head it was to
// publish, with the error. A kept checkout's Failure is why, as a person
// reads it.
type FinalFailure struct {
	domain.PublishRefusal
	Err error
}

func (f *FinalFailure) Error() string { return f.Err.Error() }

func (f *FinalFailure) Unwrap() error { return f.Err }

// FinalFailures lists every FinalFailure err holds, one per repository
// from CommitAll, PublishRunBranch, PublishKept or RemoveRunCheckout.
func FinalFailures(err error) []*FinalFailure {
	var out []*FinalFailure
	var walk func(error)
	walk = func(err error) {
		switch e := err.(type) {
		case nil:
		case *FinalFailure:
			out = append(out, e)
		case interface{ Unwrap() []error }:
			for _, inner := range e.Unwrap() {
				walk(inner)
			}
		case interface{ Unwrap() error }:
			walk(e.Unwrap())
		}
	}
	walk(err)
	return out
}

// finalFailure is err, the outcome of key's commit or publish, as a
// FinalFailure, unless it is none, a refusal or a missing checkout.
func (e *Engine) finalFailure(ctx context.Context, key domain.RunID, outcome domain.PublishOutcome, err error) error {
	if err == nil || errors.Is(err, ErrCheckoutNotFound) || len(PublishRefusals(err)) > 0 {
		return err
	}
	f := &FinalFailure{Err: err}
	f.Key, f.Outcome = key, outcome
	meta, metaErr := e.readRunMeta(key)
	if metaErr != nil {
		return f
	}
	f.Branch = meta.Branch
	if outcome == domain.PublishFailed {
		f.Head = e.publishHead(ctx, key, meta)
	}
	return f
}

// publishHead is the commit a publish of key's checkout publishes: its
// HEAD or, in a VM, the HEAD the VM last reported, else the one staged. It
// is "" when that cannot be read.
func (e *Engine) publishHead(ctx context.Context, key domain.RunID, meta runMeta) string {
	if meta.VM {
		// The publish may have failed at its own deadline.
		headCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_, head, reported, err := e.stagedHead(headCtx, key, meta)
		if err != nil || reported != "" {
			return reported
		}
		return head
	}
	checkout, err := e.existingCheckoutPath(key)
	if err != nil {
		return ""
	}
	head, _ := e.resolveCheckoutHEAD(checkout)
	return head
}

// PublishRefusalNote is what an ended session's page says about r. The
// command names the repository as one shell argument.
func (e *Engine) PublishRefusalNote(r domain.PublishRefusal) string {
	switch r.Outcome {
	case domain.PublishBranchMoved:
		return fmt.Sprintf("Cloudfield did not publish branch %s: a member moved it to a commit that does not hold the session's HEAD %s. The commits stay with the session's checkout until a ref of the workspace holds that HEAD or the session is deleted.",
			r.Branch, r.Head)
	case domain.PublishBranchDeleted:
		return fmt.Sprintf("Cloudfield did not publish branch %s: a member deleted it, and no ref of the workspace holds the session's HEAD %s. The commits stay with the session's checkout until a ref of the workspace holds that HEAD or the session is deleted.",
			r.Branch, r.Head)
	case domain.PublishCommitFailed:
		return fmt.Sprintf("Cloudfield could not commit the session's changes to branch %s:\n%s\nThe changes stay in the session's checkout; while it is on the server, the server commits and publishes them again within the hour, or when it next starts.",
			r.Branch, r.Failure)
	case domain.PublishFailed:
		return fmt.Sprintf("Cloudfield could not publish commit %s to branch %s:\n%s\nThe commit stays with the session's checkout; the server publishes it again within the hour, or when it next starts.",
			r.Head, r.Branch, r.Failure)
	case domain.PublishCheckoutKept:
		return fmt.Sprintf("Cloudfield keeps this session's checkout of branch %s:\n%s\nIt checks again within the hour. Resume starts a new sandbox with the checkout, and Discard deletes it.", r.Branch, r.Failure)
	}
	size, setting := fmt.Sprintf("%s (%d bytes)", readableSize(r.Size), r.Size), fmt.Sprintf("to at least %d bytes", r.Size)
	if !r.Whole {
		size, setting = "at least "+size, fmt.Sprintf("above %d bytes", r.Size)
	}
	return fmt.Sprintf("Cloudfield did not publish branch %s: its new commits are %s, over this workspace's %s bound. To publish them, an operator raises the bound on the server, setting it %s:\n%s\nThe commits are kept; the server publishes them within the hour after that, or when it next starts.",
		r.Branch, size, readableSize(r.Bound), setting, e.PublishRefusalCommand(r))
}

// PublishRefusalCommand sets r's workspace bound to r's size, which lets
// its commits through, or to "<bytes>" when that size is a lower bound.
func (e *Engine) PublishRefusalCommand(r domain.PublishRefusal) string {
	// The row's workspace is one a publish found, so its id is valid.
	repo, _ := e.repoPath(r.Workspace)
	value := "<bytes>"
	if r.Whole {
		value = strconv.FormatInt(r.Size, 10)
	}
	return setBoundCommand(repo, value)
}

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
// already refused at that bound fails again at once: the diff watch and
// checkout cleanup retry a failed publish on every check, and each retry
// would copy up to the bound again only to be refused. Only a new HEAD or
// bound counts again, not another ref's move, which a busy workspace makes
// far more often than one that supplies the HEAD's commits; such a ref
// takes effect at the next count. A retry tells the session if it could not
// be told before.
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
	if r.bound != bound {
		return bound, nil
	}
	return 0, e.tellRefusal(ctx, key, r)
}

// refusePublish turns a publish of head refused at bound into the refusal a
// person and the agent read, and tells the session once for the tip the
// branch is at (before) and the bound: a later HEAD refused while both stay
// is not told again. Any other error passes through.
func (e *Engine) refusePublish(ctx context.Context, key domain.RunID, meta runMeta, repo, head, before string, bound int64, err error) error {
	if errors.Is(err, errNotForward) {
		return e.tellNotForward(ctx, key, meta, repo, head, before, err)
	}
	var pack *packOverBound
	if !errors.As(err, &pack) {
		return err
	}
	parent, _ := domain.ParentRun(key)
	r := packRefusal{
		head: head, bound: bound, episode: "publish:" + before,
		refusal: &publishTooLarge{branch: meta.Branch, repo: repo, bound: bound, pack: pack, refused: &RefusedPublish{domain.PublishRefusal{
			Run: parent, Key: key, Workspace: meta.Workspace, Branch: meta.Branch, Tip: before, Head: head,
			Size: pack.size, Whole: pack.whole, Bound: bound, Outcome: domain.PublishRefused,
		}}},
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

// tellNotForward tells the session, once per tip and head, that its branch
// stays at tip, which the session did not publish and head does not
// contain, and how an operator replaces it with head, whose objects the
// refused publish already brought into repo.
func (e *Engine) tellNotForward(ctx context.Context, key domain.RunID, meta runMeta, repo, head, tip string, err error) error {
	_, ref, refErr := publishRefs(key, meta)
	if e.cfg.TellRun == nil || refErr != nil {
		return err
	}
	if abs, absErr := filepath.Abs(repo); absErr == nil {
		repo = abs
	}
	run, _ := domain.ParentRun(key)
	body := fmt.Sprintf("Cloudfield did not publish branch %s: it is at %s, which this session did not publish, and the session's HEAD %s does not contain it. The commits stay in the session. To replace the branch with the session's HEAD, an operator runs on the server the command below; the commits at %s that %s lacks then leave the branch, and stay in its reflog. If git reports a missing object, the session's next publish copies the commits again:\nsudo git -C %s update-ref %s %s %s",
		meta.Branch, tip, head, tip, head, shellquote.Quote(repo), shellquote.Quote(ref), head, tip)
	if tellErr := e.cfg.TellRun(ctx, run, body, "not-forward:"+string(key)+":"+tip+":"+head); tellErr != nil {
		return errors.Join(err, fmt.Errorf("gitengine: tell session %s: %w", run, tellErr))
	}
	return err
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
// out everything reachable from the repository's refs that source holds, so
// a merge of what the repository already holds costs only the merge. source
// is read only in its view. The pack moves in only once a checkout's head
// passes refuseCheckoutUnheld, or a VM's connects to repo's refs. Only
// a local checkout is exempt from the guest-receive limits.
func (e *Engine) receiveSessionPack(ctx context.Context, run domain.RunID, repo, source, head, before string, bound int64, kind packSource) error {
	if e.hasObject(ctx, repo, head) {
		return nil
	}
	haves, err := e.sharedTips(ctx, repo, source)
	if err != nil {
		return err
	}
	objects := filepath.Join(repo, "objects")
	quarantine, err := os.MkdirTemp(objects, "tmp_objdir-incoming-")
	if err != nil {
		return fmt.Errorf("gitengine: quarantine objects of session %s: %w", run, err)
	}
	defer func() { _ = os.RemoveAll(quarantine) }()
	if err = os.MkdirAll(filepath.Join(quarantine, "info"), 0o700); err != nil {
		return fmt.Errorf("gitengine: quarantine objects of session %s: %w", run, err)
	}
	if err = os.WriteFile(filepath.Join(quarantine, "info", "alternates"), []byte(objects+"\n"), 0o600); err != nil {
		return fmt.Errorf("gitengine: quarantine objects of session %s: %w", run, err)
	}
	var input strings.Builder
	input.WriteString(head + "\n")
	for _, tip := range haves {
		input.WriteString("^" + tip + "\n")
	}
	config := []string{"-c", "safe.directory=*"}
	env := e.gitEnv()
	guest := kind != packFromCheckout
	if guest {
		config, env = append(config, guestReceiveConfig...), guestReceiveEnv(env)
	}
	objectList, err := e.packObjectList(ctx, source, repo, env, input.String())
	if err != nil {
		return fmt.Errorf("gitengine: list objects of session %s: %w", run, err)
	}
	fsck, err := e.fetchFsckArgs(ctx, repo)
	if err != nil {
		return err
	}
	// The pack has no deadline of its own, as a large one that keeps arriving
	// may take long; it ends once no byte has arrived for publishIdle.
	packCtx, stopPack := context.WithCancel(ctx)
	defer stopPack()
	// indexing is set once the whole pack has arrived; overIndexing records
	// it as the timer fires, before stopping the pack closes its stream.
	var indexing, overIndexing atomic.Bool
	idle := time.AfterFunc(e.publishIdle, func() {
		overIndexing.Store(indexing.Load())
		stopPack()
	})
	defer idle.Stop()
	packCmd, err := e.repoCommand(packCtx, source, append(append([]string{"-C", source}, config...), "pack-objects", "--stdout", "-q")...)
	if err != nil {
		return err
	}
	packCmd.Env = env
	packCmd.Stdin = strings.NewReader(objectList)
	packCmd.WaitDelay = packWaitDelay
	var packStderr, indexStderr bytes.Buffer
	packCmd.Stderr = &packStderr
	stream, err := packCmd.StdoutPipe()
	if err != nil {
		return err
	}
	indexArgs := append(append([]string{"-C", repo}, config...), "index-pack", "--stdin", "--max-input-size="+strconv.FormatInt(bound, 10))
	indexCmd := exec.CommandContext(packCtx, e.cfg.GitPath, append(indexArgs, fsck...)...)
	quarantined := append(slices.Clone(env), "GIT_OBJECT_DIRECTORY="+quarantine)
	indexCmd.Env = quarantined
	// Once the whole pack has arrived, index-pack's delta resolution has
	// publishIndexing.
	counted := &countingReader{r: stream, read: func(eof bool) {
		if eof {
			indexing.Store(true)
			idle.Reset(e.publishIndexing)
		} else {
			idle.Reset(e.publishIdle)
		}
	}}
	indexCmd.Stdin = counted
	indexCmd.Stderr = &indexStderr
	if err = packCmd.Start(); err != nil {
		return fmt.Errorf("gitengine: pack objects of session %s: %w", run, err)
	}
	indexErr := runInProcessGroup(indexCmd)
	if indexErr != nil && packCtx.Err() != nil && ctx.Err() == nil {
		_ = packCmd.Wait()
		if overIndexing.Load() {
			return fmt.Errorf("gitengine: receive objects of session %s: indexing the pack took longer than %s", run, e.publishIndexing)
		}
		return fmt.Errorf("gitengine: receive objects of session %s: no pack bytes arrived for %s", run, e.publishIdle)
	}
	idle.Stop()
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
		return &packOverBound{size: counted.n.Load(), whole: packErr == nil, detail: strings.TrimSpace(indexStderr.String())}
	case indexErr == nil && packErr != nil:
		return fmt.Errorf("gitengine: pack objects of session %s: %w: %s", run, packErr, strings.TrimSpace(packStderr.String()))
	case indexErr != nil && kind == packFromCapture && len(fsck) != 0 && strings.Contains(indexStderr.String(), "fatal: fsck error in pack"):
		// Retrying the same captured tree cannot change a workspace's
		// object checks. Other index failures may be temporary.
		return fmt.Errorf("gitengine: %w: index-pack of the saved tree: %w. git said: %s", ErrObjectsRefused, indexErr, sessionText(indexStderr.String()))
	case indexErr != nil:
		return fmt.Errorf("gitengine: receive objects of session %s: %w: %s %s", run, indexErr,
			strings.TrimSpace(indexStderr.String()), strings.TrimSpace(packStderr.String()))
	}
	// index-pack checks no links, so this check is what keeps a ref from
	// naming objects repo lacks, or holds only from someone else. A VM's
	// store borrows repo, so its objects need only connect to repo's refs.
	if guest {
		_, err = e.gitIn(ctx, repo, quarantined, "rev-list", "--objects", "--quiet", head, "--not", "--all")
	} else {
		err = e.refuseCheckoutUnheld(ctx, run, repo, source, quarantined, head, before, objectList)
	}
	if err != nil {
		return fmt.Errorf("gitengine: receive objects of session %s: %w", run, err)
	}
	if err = migrateQuarantine(quarantine, filepath.Join(objects, "pack")); err != nil {
		return fmt.Errorf("gitengine: receive objects of session %s: %w", run, err)
	}
	return nil
}

// refuseCheckoutUnheld is refuseUnheld for the publish of a checkout's
// head into repo, read with env: given are the session's fork point, before
// and the tips of repo's refs the session holds under their own content;
// sent are the objects listed in objectList, which repo indexed from the
// session's bytes.
func (e *Engine) refuseCheckoutUnheld(ctx context.Context, run domain.RunID, repo, source string, env []string, head, before, objectList string) error {
	checkout, err := e.existingCheckoutPath(run)
	if errors.Is(err, ErrCheckoutNotFound) {
		checkout = ""
	} else if err != nil {
		return err
	}
	given, err := e.givenTips(ctx, run, repo, source, source, checkout, before)
	if err != nil {
		return err
	}
	sent := make(map[string]bool)
	for line := range strings.SplitSeq(objectList, "\n") {
		if id, _, _ := strings.Cut(line, " "); validObjectID(id) {
			sent[id] = true
		}
	}
	s := sessionObjects{run: run, store: source, checkout: checkout, repo: repo, given: given}
	return e.refuseUnheld(ctx, s, repo, env, []string{head}, sent)
}

type packSource uint8

const (
	packFromCheckout packSource = iota
	packFromVM
	packFromCapture
	packFromSavedBranch
)

// publishPack copies head's objects from source into ws's repository and
// moves ref there from before to head, returning the branch's tip. It holds
// the workspace's lock shared throughout: the evidence gc, which holds it
// alone, prunes the quarantine and every object no ref reaches yet. A
// second publish of the same session waits for the one in flight.
func (e *Engine) publishPack(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repo, source, ref, head, before string, bound int64, fastForward bool, kind packSource) (string, error) {
	session := e.publishLock(run)
	session.Lock()
	defer session.Unlock()
	// A rename holds the same lock, so a branch read before it is stale.
	if meta, err := e.readRunMeta(run); isBranchRef(ref) && !errors.Is(err, ErrRunMetadataNotFound) {
		if err != nil {
			return "", err
		}
		if meta, err = e.settleRename(ctx, run, meta, repo); err != nil {
			return "", err
		}
		if ref != "refs/heads/"+meta.Branch {
			return "", fmt.Errorf("gitengine: publish session branch %s: %w from %s to %s", run, errBranchMoved, strings.TrimPrefix(ref, "refs/heads/"), meta.Branch)
		}
	}
	lock := e.repoLock(ws)
	lock.RLock()
	defer lock.RUnlock()
	if err := e.receiveSessionPack(ctx, run, repo, source, head, before, bound, kind); err != nil {
		return "", err
	}
	// The workspace repository, which now holds head's objects, is what
	// decides a fast-forward.
	if fastForward && before != "" && !e.isAncestor(ctx, repo, before, head) {
		return "", fmt.Errorf("gitengine: publish session branch %s: %w: its HEAD %s is not a fast-forward of %s in the workspace repository", run, errNotForward, head, before)
	}
	// A capture already pins the intended commit under its own digest.
	// A store needs the record before the move to survive a crash between
	// moving the branch and recording the published tip.
	if kind != packFromCapture {
		if _, err := e.git(ctx, source, "update-ref", publishingTipRef, head); err != nil {
			return "", fmt.Errorf("gitengine: record the tip session %s publishes: %w", run, err)
		}
	}
	return e.moveRunRef(ctx, run, repo, ref, head, before)
}

func (e *Engine) publishLock(run domain.RunID) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	lock := e.publishLocks[run]
	if lock == nil {
		lock = &sync.Mutex{}
		e.publishLocks[run] = lock
	}
	return lock
}

func publishMessage(run domain.RunID) string {
	return "cloudfield: publish session " + string(run)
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
	// The marker is written again with each publish that moves the
	// branch, so a branch that lost it, as an operator's hand deletion
	// does, is protected again from then on.
	lines := []string{"update " + ref + " " + head + " " + cmp.Or(before, zeroObjectID)}
	if isBranchRef(ref) {
		marker, err := e.markerObject(ctx, repo)
		if err != nil {
			return "", err
		}
		lines = append(lines, "update "+ownedRef(ref)+" "+marker)
	}
	casErr := e.updateRefs(ctx, repo, publishMessage(run), lines...)
	if casErr == nil {
		return head, nil
	}
	now, _ := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", ref)
	if now == head || (now != "" && e.isAncestor(ctx, repo, head, now)) {
		return now, nil
	}
	return "", fmt.Errorf("gitengine: publish session branch %s: %w", run, casErr)
}

// keepUnpublished lets a checkout go only once a ref of the workspace holds
// its HEAD: removal drops the only copy of commits no ref holds. When the
// branch is behind the HEAD, it publishes the HEAD once. It writes nothing
// over a branch a member moved elsewhere or deleted, and keeps the checkout
// beside it; it keeps it too when any of this cannot be read. Checkout
// cleanup tries again later. Only a checkout with no identity record or no
// workspace repository, whose HEAD no publish could ever carry, goes, and
// so does a spare no session claimed, whose commits are its setup's alone.
// It keeps a checkout whose last commit failed, or in which CheckUncarried
// found work a commit cannot carry, whatever its branch holds.
// A running VM is asked for its HEAD, which is published first. A stopped
// VM's HEAD is the one its last publish staged, unless the VM reported, or
// the server's commit installed, one that was never staged. A VM the
// runtime no longer has, which stopped before the session's final commit,
// keeps its disk once its diff watch had started, or always when a server
// that kept no record of its watches made the checkout.
func (e *Engine) keepUnpublished(ctx context.Context, run domain.RunID, checkout string) error {
	if _, err := os.Stat(checkout); err != nil {
		return nil
	}
	meta, err := e.readRunMeta(run)
	if errors.Is(err, ErrRunMetadataNotFound) || (err == nil && meta.Spare) {
		return nil
	}
	// A .git the server refuses to read holds nothing a publish could ever
	// carry, so it is no reason to keep the checkout.
	if gitErr := e.checkoutGitFiles(checkout); errors.Is(gitErr, ErrInvalidPath) {
		return nil
	}
	var repo, tip, head, store string
	var gone, returned bool
	if err == nil {
		repo, tip, err = e.publishedTip(ctx, run, meta)
	}
	if err == nil {
		returned, err = e.atReturned(ctx, run, meta, checkout)
	}
	if err == nil && meta.VM && !returned {
		var g *guest.Git
		if g, err = e.vmGit(ctx, run); errors.Is(err, guest.ErrVMNotRunning) {
			gone, err = errors.Is(err, runtime.ErrNotFound), nil
		} else if err == nil {
			var vmHead string
			if vmHead, err = g.Head(ctx, string(run)); err != nil {
				err = fmt.Errorf("ask its VM for its HEAD: %w", vmErr(err))
			} else {
				_, err = e.publishVMHead(ctx, run, run, meta, vmHead)
			}
		}
	}
	if err == nil {
		err = e.keptMarks(run)
	}
	if err == nil && returned {
		return nil
	}
	if err == nil && meta.VM {
		var reported string
		store, head, reported, err = e.stagedHead(ctx, run, meta)
		if err == nil && reported != "" && reported != head {
			err = fmt.Errorf("its VM reported HEAD %s, which was never copied to the server", reported)
		}
		if refused, readErr := os.ReadFile(filepath.Join(store, vmCopyRefusedFile)); err == nil && readErr == nil {
			err = errors.New(string(refused))
		}
		_, statErr := os.Stat(filepath.Join(store, vmWatchedFile))
		if watched := statErr == nil || !meta.RecordsWatch; err == nil && watched && gone && meta.FinalTree == "" {
			err = errors.New("its VM is gone and stopped before the session's final commit, so the changes it made after its last publish are on its disk alone")
		}
	} else if err == nil {
		if head, err = e.checkoutHead(ctx, run, checkout); err == nil {
			store, err = e.snapshotStorePath(run)
		}
	}
	switch {
	case err != nil, head == "":
	case tip == "":
		if held, _ := e.git(ctx, repo, "for-each-ref", "--count=1", "--format=%(refname)", "--contains", head); held == "" {
			err = fmt.Errorf("its branch %s is gone and no other ref holds its HEAD %s", meta.Branch, head)
		}
	case head == tip || e.isAncestor(ctx, repo, head, tip):
	case !e.isAncestor(ctx, store, tip, head) && !e.publishedBySession(ctx, run, meta, store, tip):
		err = fmt.Errorf("its branch %s is at %s, which does not hold its HEAD %s", meta.Branch, tip, head)
	case meta.VM:
		// As below, the branch moves only from the tip checked here.
		var bound int64
		if bound, err = e.publishBound(ctx, run, repo, head); err == nil {
			_, err = e.importVMHead(context.WithoutCancel(ctx), run, meta, repo, store, head, tip, bound)
		}
	default:
		// The branch moves only from the tip checked here, and the publish is
		// not cut at the removal's deadline: it ends itself once its pack
		// stops arriving. A tip the session published itself may be rewritten,
		// as the session rewrote it after an amend; any other only by a
		// fast-forward.
		_, err = e.publishCheckout(context.WithoutCancel(ctx), run, meta, checkout, repo, tip, head, !e.publishedBySession(ctx, run, meta, store, tip))
	}
	why := err
	if errors.Is(err, ErrObjectsRefused) || errors.Is(err, ErrObjectsChecking) {
		err = checkoutKept{fmt.Errorf("gitengine: keep the checkout of session %s: %w", run, err)}
	} else if err != nil && !errors.Is(err, ErrRepoNotFound) {
		err = fmt.Errorf("gitengine: keep the checkout of session %s, %w: %w", run, ErrCheckoutKept, err)
	} else {
		return nil
	}
	f := &FinalFailure{Err: err}
	f.Key, f.Branch, f.Outcome, f.Failure = run, meta.Branch, domain.PublishCheckoutKept, ReasonText(why)
	return f
}

// ErrCheckoutKept is the error of a checkout removal that keeps the
// checkout because it holds work its branch lacks.
var ErrCheckoutKept = errors.New("which holds work its branch lacks")

type checkoutKept struct{ error }

func (checkoutKept) Is(target error) bool { return target == ErrCheckoutKept }
func (k checkoutKept) Unwrap() error      { return k.error }

// KeptCheckout is err as why a checkout removal keeps the checkout.
func KeptCheckout(err error) error { return checkoutKept{err} }

// publishedBySession reports whether tip is the session's own: the fork
// point the server made its branch at, the last tip a publish of the
// session moved its branch to, or the tip its last publish set out to move
// it to, as its store records. The branch holds its fork point only until
// a publish moves it, as a push can only move it forward. A store with no
// record yet, as of a session older than the record, gets one from the
// workspace repository's reflog of the branch (seedPublishedTip).
func (e *Engine) publishedBySession(ctx context.Context, run domain.RunID, meta runMeta, store, tip string) bool {
	if tip != "" && tip == meta.Base {
		return true
	}
	recorded := false
	for _, ref := range []string{publishedTipRef, publishingTipRef} {
		got, err := e.refTip(ctx, store, ref)
		if err == nil && got == tip {
			return true
		}
		recorded = recorded || err != nil || got != ""
	}
	return !recorded && e.seedPublishedTip(ctx, run, meta, store, tip)
}

// seedPublishedTip records tip as the session's published tip when the
// newest entry of the workspace repository's reflog for the branch moved it
// to tip with a message only the server writes: a publish's, or the fetch
// from the session's store a publish ran before the record existed. A
// push logs "push".
func (e *Engine) seedPublishedTip(ctx context.Context, run domain.RunID, meta runMeta, store, tip string) bool {
	repo, err := e.existingRepoPath(meta.Workspace)
	if tip == "" || err != nil {
		return false
	}
	_, ref, err := publishRefs(run, meta)
	if err != nil {
		return false
	}
	entry, err := e.git(ctx, repo, "reflog", "show", "-n", "1", "--format=%H %gs", ref, "--")
	id, message, _ := strings.Cut(entry, " ")
	if err != nil || id != tip || (message != publishMessage(run) && !strings.HasPrefix(message, "fetch --quiet "+store+" +")) {
		return false
	}
	_, err = e.git(ctx, store, "update-ref", publishedTipRef, tip)
	return err == nil
}

// branchPublished is what run's branch holds of head, the checkout's HEAD:
// head when the branch holds it, as when a member pushed past it, or when
// the branch or the repository is gone; else the branch's tip, and head's
// publish failed, such as one refused at the workspace's bound.
func (e *Engine) branchPublished(ctx context.Context, run domain.RunID, meta runMeta, head string) (string, error) {
	repo, tip, err := e.publishedTip(ctx, run, meta)
	switch {
	case errors.Is(err, ErrRepoNotFound):
		return head, nil
	case err != nil:
		return "", err
	case tip != "" && !e.isAncestor(ctx, repo, head, tip):
		return tip, nil
	}
	return head, nil
}

// ErrNothingToPublish is a retry of a refused publish that finds the
// session's checkout, its identity record or its workspace repository gone.
var ErrNothingToPublish = errors.New("gitengine: nothing of the session is kept to publish")

// RetryRefusedPublish publishes again, under the bound the workspace has
// now, the HEAD of the kept checkout of r.Key, an ended session's
// repository whose publish was refused; a VM's is the HEAD its last publish
// staged. The branch moves only from the tip read here: from the session's
// own tip to any HEAD, such as an amended commit, or from any other tip
// the HEAD descends from. It writes nothing over a branch at any other tip
// or deleted, and returns a RefusedPublish with that outcome. It
// returns nil once a ref of the workspace holds the HEAD, and
// ErrNothingToPublish when nothing of the session is kept to publish. The publish has no deadline: it ends
// itself once its pack stops arriving. A retry with the HEAD, the bound
// and the branch tip unchanged since the refusal returns it at once.
// owner is the workspace the session runs in, whose stream the branch's
// event goes to.
func (e *Engine) RetryRefusedPublish(ctx context.Context, r domain.PublishRefusal, owner domain.WorkspaceID) error {
	checkout, err := e.checkoutPath(r.Key)
	if err != nil {
		return err
	}
	if _, err = os.Stat(checkout); errors.Is(err, os.ErrNotExist) {
		return e.nothingToPublish(ctx, r, "has no checkout")
	} else if err != nil {
		return fmt.Errorf("gitengine: retry the publish of session %s: %w", r.Key, err)
	}
	meta, err := e.readRunMeta(r.Key)
	if errors.Is(err, ErrRunMetadataNotFound) || (err == nil && meta.Spare) {
		return e.nothingToPublish(ctx, r, "has no identity record")
	}
	if err != nil {
		return err
	}
	if err = e.checkBranchName(ctx, meta.Branch); err != nil {
		return err
	}
	repo, tip, err := e.publishedTip(ctx, r.Key, meta)
	if errors.Is(err, ErrRepoNotFound) {
		return fmt.Errorf("%w: %w", ErrNothingToPublish, err)
	}
	if err != nil {
		return err
	}
	var head, store, reported string
	if meta.VM {
		store, head, reported, err = e.stagedHead(ctx, r.Key, meta)
		if err == nil && reported != "" && reported != head {
			err = fmt.Errorf("gitengine: retry the publish of session %s: its VM reported HEAD %s, which was never copied to the server", r.Key, reported)
		}
	} else if head, err = e.checkoutHead(ctx, r.Key, checkout); err == nil {
		store, err = e.snapshotStorePath(r.Key)
	}
	if err != nil || head == "" {
		return err
	}
	if r.Outcome == domain.PublishFailed && r.Head != "" {
		head = r.Head
	}
	unpublished := &RefusedPublish{r}
	unpublished.Head, unpublished.Failure = head, ""
	if unpublished.Bound == 0 {
		if unpublished.Bound, err = e.workspaceBound(ctx, repo, defaultPublishBound); err != nil {
			return err
		}
	}
	if r.Outcome == domain.PublishRefused && head == r.Head && tip == r.Tip {
		bound, boundErr := e.workspaceBound(ctx, repo, defaultPublishBound)
		if boundErr != nil {
			return boundErr
		}
		if bound == r.Bound {
			return unpublished
		}
	}
	own := e.publishedBySession(ctx, r.Key, meta, store, tip)
	switch {
	case tip != "" && (head == tip || e.isAncestor(ctx, repo, head, tip)):
		return nil
	case tip == "":
		if held, _ := e.git(ctx, repo, "for-each-ref", "--count=1", "--format=%(refname)", "--contains", head); held != "" {
			return nil
		}
		unpublished.Outcome = domain.PublishBranchDeleted
		return unpublished
	case !own && !e.isAncestor(ctx, store, tip, head):
		unpublished.Outcome = domain.PublishBranchMoved
		return unpublished
	}
	if _, err = e.registerWatch(owner, r.Key, meta); err != nil {
		return err
	}
	if !meta.VM {
		_, err = e.publishCheckout(ctx, r.Key, meta, checkout, repo, tip, head, !own)
		return err
	}
	bound, err := e.publishBound(ctx, r.Key, repo, head)
	if err != nil {
		return err
	}
	_, err = e.importVMHead(ctx, r.Key, meta, repo, store, head, tip, bound)
	return err
}

// nothingToPublish is ErrNothingToPublish for r's session, which lacks
// what, or nil when r's branch already holds the refused HEAD: checkout
// cleanup publishes a HEAD before it removes the checkout.
func (e *Engine) nothingToPublish(ctx context.Context, r domain.PublishRefusal, what string) error {
	if repo, err := e.existingRepoPath(r.Workspace); err == nil && e.checkBranchName(ctx, r.Branch) == nil {
		tip, tipErr := e.refTip(ctx, repo, "refs/heads/"+r.Branch)
		if tipErr == nil && tip != "" && (tip == r.Head || e.isAncestor(ctx, repo, r.Head, tip)) {
			return nil
		}
	}
	return fmt.Errorf("%w: session %s %s", ErrNothingToPublish, r.Key, what)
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
	tip, err = e.refTip(ctx, repo, ref)
	return repo, tip, err
}

// refTip is ref's commit in repo, "" when git confirms there is no such ref:
// rev-parse --verify --quiet then exits 1 and prints nothing. Any other
// failure, such as a config git cannot parse, is an error, never a missing
// ref.
func (e *Engine) refTip(ctx context.Context, repo, ref string) (string, error) {
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, "-C", repo, "-c", "safe.directory=*", "-c", "core.commitGraph=false", "-c", "core.multiPackIndex=false", "rev-parse", "--verify", "--quiet", ref)
	cmd.Env = e.gitEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && stdout.Len() == 0 && stderr.Len() == 0 {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("gitengine: read %s of %s: %w: %s", ref, repo, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// stagedHead is the session's store, the HEAD a VM's last publish staged
// there and the HEAD the VM last reported, each "" when there is none.
func (e *Engine) stagedHead(ctx context.Context, run domain.RunID, meta runMeta) (store, head, reported string, err error) {
	staged, _, err := publishRefs(run, meta)
	if err != nil {
		return "", "", "", err
	}
	if store, err = e.snapshotStorePath(run); err != nil {
		return "", "", "", err
	}
	// A session whose launch failed may have no store yet.
	if _, statErr := os.Stat(store); errors.Is(statErr, os.ErrNotExist) {
		return store, "", "", nil
	}
	if head, err = e.refTip(ctx, store, staged); err != nil {
		return "", "", "", err
	}
	data, err := os.ReadFile(filepath.Join(store, vmReportedFile))
	if errors.Is(err, os.ErrNotExist) {
		return store, head, "", nil
	}
	if reported = strings.TrimSpace(string(data)); err == nil && !validObjectID(reported) {
		err = fmt.Errorf("gitengine: %s of session %s holds %q, not a commit", vmReportedFile, run, reported)
	}
	return store, head, reported, err
}

// vmReportedFile, in a VM session's store, holds the HEAD the VM last
// reported, which may not be staged yet.
const vmReportedFile = "reported-head"

// recordVMHead records head as the HEAD run's VM holds. Until it is staged,
// it may be on the VM's disk alone: cleanup keeps that disk while what the
// VM reported is not what is staged. git keeps no ref to an object it
// lacks, so this is a file.
func recordVMHead(run domain.RunID, store, head string) error {
	if err := os.WriteFile(filepath.Join(store, vmReportedFile), []byte(head+"\n"), 0o600); err != nil {
		return fmt.Errorf("gitengine: record the HEAD session %s reported: %w", run, err)
	}
	if err := os.Remove(filepath.Join(store, vmCopyRefusedFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("gitengine: forget the refused copy of session %s: %w", run, err)
	}
	return nil
}

// vmCopyRefusedFile, in a VM session's store, holds the error of a copy of
// the VM's HEAD over what one copy may bring. That HEAD is on the VM's disk
// alone, which cleanup keeps until the VM reports another.
const vmCopyRefusedFile = "copy-refused"

// publishStaged publishes, from the session's store alone, the HEAD a VM's
// last publish staged there, when it is ahead of the run branch: the VM may
// be stopped. It writes nothing over a branch a member deleted or moved
// elsewhere. It returns the tip it leaves the branch at, or "" when there is
// nothing to publish.
func (e *Engine) publishStaged(ctx context.Context, run domain.RunID, meta runMeta) (string, error) {
	repo, tip, err := e.publishedTip(ctx, run, meta)
	if err != nil {
		return "", err
	}
	store, head, reported, err := e.stagedHead(ctx, run, meta)
	if err != nil || head == "" || tip == "" || head == tip || e.isAncestor(ctx, repo, head, tip) {
		return "", err
	}
	if reported != "" && reported != head {
		return "", fmt.Errorf("gitengine: publish session branch %s: its VM reported HEAD %s, which was never copied to the server, after it staged %s", run, reported, head)
	}
	if !e.isAncestor(ctx, store, tip, head) && !e.publishedBySession(ctx, run, meta, store, tip) {
		return "", fmt.Errorf("gitengine: publish session branch %s: %s is at %s, which does not hold the staged HEAD %s", run, meta.Branch, tip, head)
	}
	bound, err := e.publishBound(ctx, run, repo, head)
	if err != nil {
		return "", err
	}
	return e.importVMHead(ctx, run, meta, repo, store, head, tip, bound)
}
