package gitengine

import (
	"cmp"
	"compress/zlib"
	"context"
	"crypto/sha1" //nolint:gosec // git names sha1 objects by their SHA-1.
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// maxObjectChecks checks run at once, each with one thread (guestReceiveConfig).
var maxObjectChecks = max(1, runtime.NumCPU()/4)

// checkWait bounds how long reads wait for a session's pack check, from its
// start, before they fail with ErrObjectsChecking; the check goes on.
const checkWait = 5 * time.Second

// checkGrace is how long a diff watch retries a snapshot that meets a check
// still running before it says the diff is not current; a variable for tests.
var checkGrace = time.Minute

// A pack's check ends after checkFloor, a variable for tests, plus a second
// per checkRate bytes, at most packCheckTimeout. checkRate is a quarter of
// the slowest rate measured, 104 KiB a second for highly compressible files.
var checkFloor = 45 * time.Second

const checkRate, packCheckTimeout = 25 << 10, 15 * time.Minute

func checkLimit(size int64) time.Duration {
	return min(checkFloor+time.Duration(size/checkRate)*time.Second, packCheckTimeout)
}

// A check past its limit is tried again once as long again has passed, with
// twice the limit, up to checkCeiling, a variable for tests; one past the
// ceiling is not tried again.
var checkCeiling = 2 * time.Hour

// withRunningLimit ends its context with the cause context.DeadlineExceeded
// once limit has passed in 64 timers on end, so that a stop of every process
// at once, as of a paused VM whose clock goes on, takes one of them at most.
func withRunningLimit(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	go func() {
		step := time.NewTimer(limit / 64)
		defer step.Stop()
		for range 64 {
			select {
			case <-step.C:
				step.Reset(limit / 64)
			case <-ctx.Done():
				return
			}
		}
		cancel(context.DeadlineExceeded)
	}()
	return ctx, func() { cancel(nil) }
}

// checkoutFsck are the fsck checks a checkout's objects need not pass: of
// the objects they name, which a partial or shallow checkout may lack, and
// of content git reads as it is.
var checkoutFsck = []string{"badDate", "badDateOverflow", "badEmail", "badName", "badTimezone", "missingEmail", "missingNameBeforeEmail", "missingSpaceBeforeDate",
	"missingSpaceBeforeEmail", "zeroPaddedDate", "nulInCommit", "zeroPaddedFilemode", "gitmodulesMissing", "gitmodulesBlob", "gitmodulesLarge", "gitmodulesName",
	"gitmodulesSymlink", "gitmodulesUrl", "gitmodulesPath", "gitmodulesUpdate", "gitattributesMissing", "gitattributesLarge", "gitattributesLineLength", "gitattributesBlob"}

// ErrObjectsRefused is the error of a read of a checkout holding an object
// the server's check refused; ErrObjectsChecking, of one still checked.
var (
	ErrObjectsRefused  = errors.New("the server refused an object of the checkout")
	ErrObjectsChecking = errors.New("the session's objects are being checked; try again when the check ends")
)

// checkAgain is the refusal of a pack whose check passed its limit below
// checkCeiling: it is checked again later.
type checkAgain struct{ error }

func (c checkAgain) Unwrap() error { return c.error }

// Refused reports whether err holds a refusal a person must act on: an
// object the server's check refused, apart from a check checked again later.
func Refused(err error) bool {
	return errors.Is(err, ErrObjectsRefused) && !errors.As(err, new(checkAgain))
}

type engineLocksKey struct{}

// underEngineLocks marks ctx as held under fileWriteMu or repoMaintenanceMu,
// which every session's operations wait on: a reader refresh under it checks
// no object itself and waits for no pack check.
func underEngineLocks(ctx context.Context) context.Context {
	return context.WithValue(ctx, engineLocksKey{}, true)
}

func holdsEngineLocks(ctx context.Context) bool {
	held, _ := ctx.Value(engineLocksKey{}).(bool)
	return held
}

var errPacksUnchecked = errors.New("the checkout holds a pack not yet checked")

// packResult is a pack's check; one that passed limit is checked again from
// retry, unless retry is zero, and waits for that turn while waiting is set.
type packResult struct {
	names   []string
	err     error
	limit   time.Duration
	retry   time.Time
	waiting *retryWait
}

func (r packResult) due() bool { return !r.retry.IsZero() && !time.Now().Before(r.retry) }

// objectCheck records a session's checked packs by copyKey and its running
// check, if any, which closes done with err and ends at stop; turn holds its
// one check.
type objectCheck struct {
	short   *shortObject // protected by the run's alternates lock
	mu      sync.Mutex
	checked map[string]packResult
	done    chan struct{}
	stop    context.CancelFunc
	started time.Time
	err     error
	turn    chan struct{}
	place   chan struct{}
}

func (e *Engine) objectCheckOf(run domain.RunID) *objectCheck {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.objectChecks == nil {
		e.objectChecks = make(map[domain.RunID]*objectCheck)
	}
	c := e.objectChecks[run]
	if c == nil {
		c = &objectCheck{checked: make(map[string]packResult), turn: make(chan struct{}, 1)}
		e.objectChecks[run] = c
	}
	return c
}

// keep marks in copies.kept the reader's files of each pack in listed that
// passed. Once every pack passed, the record keeps only those. A pack never
// checked comes first: it takes the session's checks again out of their
// queue, so it is checked at once; then a refusal; then a check due again.
func (c *objectCheck) keep(src *os.Root, listed map[string]bool, dst string, copies *objectCopies) error {
	copies.kept = make(map[string]bool)
	c.mu.Lock()
	defer c.mu.Unlock()
	now := make(map[string]packResult)
	unchecked, fresh := false, false
	var refused error
	for base := range completePacks(listed) {
		info, err := src.Lstat(base + ".pack")
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		key, err := copyKey(info)
		if err != nil {
			return err
		}
		result, ok := c.checked[key]
		if !ok || result.due() {
			unchecked, fresh = true, fresh || !ok
			continue
		} else if result.waiting != nil {
			refused = cmp.Or(refused, fmt.Errorf("pack/%s: %w", base, result.waiting.err()))
			continue
		} else if result.err != nil {
			refused = cmp.Or(refused, fmt.Errorf("pack/%s: %w", base, result.err))
			continue
		}
		for _, name := range result.names {
			if _, err = os.Lstat(filepath.Join(dst, name)); err != nil {
				ok = false
			}
			copies.kept[name] = true
		}
		if !ok {
			delete(c.checked, key)
			unchecked, fresh = true, true
			continue
		}
		now[key] = result
	}
	if fresh {
		for _, result := range c.checked {
			if result.waiting != nil {
				result.waiting.leave()
			}
		}
		return errPacksUnchecked
	} else if refused != nil {
		return refused
	} else if unchecked {
		return errPacksUnchecked
	}
	c.checked = now
	return nil
}

func (e *Engine) awaitPackCheck(ctx context.Context, run domain.RunID, checkout string, c *objectCheck) error {
	c.mu.Lock()
	if c.done == nil {
		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			c.mu.Unlock()
			return errors.New("gitengine: the engine is closed")
		}
		e.prunesRunning.Add(1)
		e.mu.Unlock()
		done := make(chan struct{})
		checkCtx, stop := context.WithCancel(e.pruneCtx)
		c.done, c.stop, c.started = done, stop, time.Now()
		go func() {
			defer e.prunesRunning.Done()
			err := e.checkPacks(checkCtx, run, checkout, c)
			stop()
			c.mu.Lock()
			c.done, c.err = nil, err
			c.mu.Unlock()
			close(done)
		}()
	}
	done, started := c.done, c.started
	c.mu.Unlock()
	if holdsEngineLocks(ctx) {
		return fmt.Errorf("gitengine: %w", ErrObjectsChecking)
	}
	wait := time.NewTimer(time.Until(started.Add(checkWait)))
	defer wait.Stop()
	select {
	case <-done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.err
	case <-ctx.Done():
		return fmt.Errorf("gitengine: %w: %w", ErrObjectsChecking, ctx.Err())
	case <-wait.C:
		return fmt.Errorf("gitengine: %w", ErrObjectsChecking)
	}
}

// untilChecked runs read again each time it fails with ErrObjectsChecking,
// until ctx ends: once run's pack check ended, once a check turn came to
// run, or, when neither is awaited, after a pause that doubles up to a
// second. A check that ended with an error gives that error. A check ends
// by its own limit. Under the engine locks it waits for nothing.
func (e *Engine) untilChecked(ctx context.Context, run domain.RunID, read func() error) error {
	c := e.objectCheckOf(run)
	pause := 50 * time.Millisecond
	var seen chan struct{}
	for {
		err := read()
		if !errors.Is(err, ErrObjectsChecking) || holdsEngineLocks(ctx) {
			return err
		}
		c.mu.Lock()
		done := c.done
		c.mu.Unlock()
		e.checkTurns.mu.Lock()
		place := c.place
		e.checkTurns.mu.Unlock()
		// A turn given and not yet taken stays closed until it passes on.
		if place != nil && place == seen {
			select {
			case <-place:
				place = nil
			default:
			}
		}
		seen = place
		var paused <-chan time.Time
		if done == nil && place == nil {
			paused = time.After(pause)
			pause = min(2*pause, time.Second)
		}
		select {
		case <-done:
			c.mu.Lock()
			checkErr := c.err
			c.mu.Unlock()
			if checkErr != nil {
				return checkErr
			}
		case <-place:
		case <-paused:
		case <-ctx.Done():
			if errors.Is(err, ctx.Err()) {
				return err
			}
			return fmt.Errorf("%w: %w", err, ctx.Err())
		}
	}
}

// checkPacks records each pack that passed or was refused, a check past its
// limit as a refusal until it is due again; any other error fails only this
// check. First checks run before checks again.
func (e *Engine) checkPacks(ctx context.Context, run domain.RunID, checkout string, c *objectCheck) error {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	repo, err := e.checkRepo(run)
	if err != nil {
		return err
	}
	gitDir, objects, err := e.openCheckoutDirs(checkout)
	if err != nil {
		return err
	}
	defer func() { _ = gitDir.Close(); _ = objects.Close() }()
	src, err := rootfs.OpenRoot(objects, "pack")
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	listed, err := packFiles(ctx, src)
	if err != nil {
		return err
	}
	type pending struct {
		in    *os.File
		info  fs.FileInfo
		key   string
		limit time.Duration
		again bool
		last  packResult
	}
	var todo []pending
	for base := range completePacks(listed) {
		in, openErr := rootfs.Open(src, base+".pack")
		if openErr != nil {
			info, statErr := src.Lstat(base + ".pack")
			if errors.Is(statErr, fs.ErrNotExist) || statErr == nil && !info.Mode().IsRegular() {
				continue
			}
			return fmt.Errorf("gitengine: open checkout objects/pack/%s.pack: %w", base, openErr)
		}
		defer func() { _ = in.Close() }()
		p := pending{in: in}
		if p.info, err = in.Stat(); err == nil {
			p.key, err = copyKey(p.info)
		}
		if err != nil {
			return err
		}
		c.mu.Lock()
		last, done := c.checked[p.key]
		c.mu.Unlock()
		p.limit = min(checkLimit(p.info.Size()), checkCeiling)
		if last.due() {
			done, p.limit, p.again, p.last = false, min(2*last.limit, checkCeiling), true, last
		}
		if !done && !slices.ContainsFunc(todo, func(q pending) bool { return q.key == p.key }) {
			todo = append(todo, p)
		}
	}
	slices.SortStableFunc(todo, func(a, b pending) int {
		if a.again == b.again {
			return 0
		} else if a.again {
			return 1
		}
		return -1
	})
	for _, p := range todo {
		if p.again {
			err = e.takeRetryTurn(ctx, c, p.key, p.info.Size(), p.last)
		} else {
			err = e.checkTurns.take(ctx, c)
		}
		if errors.Is(err, errRetryLeft) {
			return nil
		} else if err != nil {
			return err
		}
		packCtx, cancel := withRunningLimit(ctx, p.limit)
		names, checkErr := e.checkPack(packCtx, run, p.in, p.info.Size(), checkout, repo, store)
		cancel()
		if p.again {
			<-c.turn
			e.retryTurns.release()
		} else {
			e.checkTurns.release(c)
		}
		var retry time.Time
		if checkErr != nil && errors.Is(context.Cause(packCtx), context.DeadlineExceeded) && ctx.Err() == nil {
			passed := fmt.Sprintf("the check of the %d-byte pack passed its %s limit", p.info.Size(), p.limit)
			if p.limit < checkCeiling {
				retry = time.Now().Add(p.limit)
				checkErr = checkAgain{fmt.Errorf("gitengine: %s; it is checked again from %s with a %s limit: %w",
					passed, retry.UTC().Format(time.RFC3339), min(2*p.limit, checkCeiling), checkErr)}
			} else {
				checkErr = fmt.Errorf("gitengine: %w: the %d-byte pack's check passed its %s maximum: split it in the session with git repack -a -d --max-pack-size=64m, or close it and Discard its checkout",
					ErrObjectsRefused, p.info.Size(), p.limit)
			}
			if !errors.Is(checkErr, ErrObjectsRefused) {
				checkErr = fmt.Errorf("%w: %w", ErrObjectsRefused, checkErr)
			}
		}
		if checkErr != nil && ctx.Err() != nil {
			return fmt.Errorf("gitengine: %w: %w", ErrObjectsChecking, ctx.Err())
		}
		if checkErr != nil && !errors.Is(checkErr, ErrObjectsRefused) {
			return checkErr
		}
		c.mu.Lock()
		c.checked[p.key] = packResult{names: names, err: checkErr, limit: p.limit, retry: retry}
		c.mu.Unlock()
	}
	return nil
}

// checkRepo is the workspace repository of run's check, or "" in a
// session VM's guest, for a checkout without its identity record, which
// commits all the same (commitAll), and for an extra repository's checkout
// whose workspace was removed while its session runs.
func (e *Engine) checkRepo(run domain.RunID) (string, error) {
	if e.cfg.Relay != nil {
		return "", nil
	}
	meta, err := e.readRunMeta(run)
	if errors.Is(err, ErrRunMetadataNotFound) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	repo, err := e.existingRepoPath(meta.Workspace)
	if errors.Is(err, ErrRepoNotFound) {
		return "", nil
	}
	return repo, err
}

// checkPack takes a pack holding the same bytes as one of repo's from repo;
// any other is indexed in a quarantine and checked there (fsckAlone).
func (e *Engine) checkPack(ctx context.Context, run domain.RunID, in *os.File, size int64, checkout, repo, store string) ([]string, error) {
	reader := filepath.Join(store, checkoutReaderDir)
	dst := filepath.Join(reader, "objects", "pack")
	sum, err := fileSum(ctx, in, size)
	if err != nil {
		return nil, err
	}
	if repo != "" {
		if names, linkErr := linkRepoPack(ctx, sum, size, repo, dst); linkErr != nil || names != nil {
			return names, linkErr
		}
	}
	release, err := e.reserveCopy(dst)(size)
	if err != nil {
		return nil, err
	}
	defer release()
	var format string
	if repo != "" {
		format, err = e.git(ctx, repo, "rev-parse", "--show-object-format")
	} else {
		format, err = e.checkoutObjectFormat(checkout)
	}
	if err != nil {
		return nil, err
	}
	if format == "" {
		format = "sha1"
	}
	quarantine, err := e.newQuarantine(ctx, format, reader)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(quarantine) }()
	cmd := e.quarantineGit(ctx, quarantine, "index-pack", "--stdin", "--max-input-size="+strconv.FormatInt(size, 10))
	cmd.Stdin = contextReader{ctx, io.NewSectionReader(in, 0, size)}
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		if words := sessionText(string(out)); words != "" {
			return nil, fmt.Errorf("gitengine: %w: index-pack of the checkout's pack: %w. git said: %s", ErrObjectsRefused, runErr, words)
		}
		return nil, fmt.Errorf("gitengine: %w: index-pack of the checkout's pack: %w", ErrObjectsRefused, runErr)
	}
	if err = e.fsckAlone(ctx, run, quarantine); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(quarantine, "objects", "pack"))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if err = migrateQuarantine(filepath.Join(quarantine, "objects"), dst); err != nil {
		return nil, err
	}
	for _, name := range names {
		if objectLinked != nil {
			objectLinked(name)
		}
	}
	return names, nil
}

func (e *Engine) newQuarantine(ctx context.Context, format, reader string) (string, error) {
	quarantine, err := os.MkdirTemp(reader, "check-")
	if err != nil {
		return "", err
	}
	if _, err = e.git(ctx, "", "init", "--bare", "--quiet", "--object-format="+format, quarantine); err != nil {
		return "", errors.Join(err, os.RemoveAll(quarantine))
	}
	return quarantine, nil
}

func (e *Engine) quarantineGit(ctx context.Context, quarantine string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, slices.Concat([]string{"-C", quarantine, "-c", "safe.directory=*"}, guestReceiveConfig, args)...)
	cmd.Env = guestReceiveEnv(e.gitEnv())
	return cmd
}

// fsckAlone checks quarantine's objects without checkoutFsck, or the ids git
// does not know, then with the workspace's fetch.fsck severities.
func (e *Engine) fsckAlone(ctx context.Context, run domain.RunID, quarantine string) error {
	// A session VM's guest holds no workspace repository, so not its
	// fetch.fsck severities, which the server applies when it takes the
	// guest's objects: the guest refuses only what git cannot index.
	if e.cfg.Relay != nil {
		return nil
	}
	repo, err := e.checkRepo(run)
	if err != nil {
		return err
	}
	var workspace []string
	if repo != "" {
		if workspace, err = e.fetchFsckArgs(ctx, repo); err != nil {
			return err
		}
	}
	var fsck []string
	for _, flag := range workspace {
		_, severities, _ := strings.Cut(flag, "=")
		for _, severity := range strings.FieldsFunc(severities, func(r rune) bool { return r == ',' }) {
			fsck = append(fsck, "-c", "fsck."+severity)
		}
	}
	fsck = append(fsck, "fsck", "--strict", "--no-dangling", "--no-progress")
	for ignore := checkoutFsck; ; {
		var args []string
		for _, id := range ignore {
			args = append(args, "-c", "fsck."+id+"=ignore")
		}
		out, fsckErr := e.quarantineGit(ctx, quarantine, append(args, fsck...)...).CombinedOutput()
		_, id, _ := strings.Cut(strings.TrimSpace(string(out)), "Unhandled message id: ")
		if known := slices.DeleteFunc(slices.Clone(ignore), func(s string) bool { return strings.ToLower(s) == id }); fsckErr != nil && len(known) < len(ignore) {
			ignore = known
			continue
		} else if fsckErr != nil {
			// git's notices are of the quarantine's own HEAD and refs.
			said := slices.DeleteFunc(strings.Split(string(out), "\n"), func(line string) bool { return strings.HasPrefix(line, "notice: ") })
			if words := sessionText(strings.Join(said, "\n")); words != "" {
				return fmt.Errorf("gitengine: %w: git fsck failed. git said: %s", ErrObjectsRefused, words)
			}
			return fmt.Errorf("gitengine: %w: git fsck failed: %w", ErrObjectsRefused, fsckErr)
		}
		return nil
	}
}

// checkAside moves the loose objects copied aside into dst once they pass.
func (e *Engine) checkAside(ctx context.Context, run domain.RunID, dst string, copies *objectCopies) error {
	aside := filepath.Join(filepath.Dir(dst), asideDir)
	defer func() { _ = os.RemoveAll(aside); clear(copies.aside); copies.asideBytes = 0 }()
	if len(copies.aside) == 0 {
		return nil
	}
	release, err := copies.charge(copies.asideBytes)
	if err != nil {
		return err
	}
	defer release()
	turnCtx, cancel := context.WithTimeout(ctx, checkWait)
	defer cancel()
	if err = e.checkTurns.take(turnCtx, copies.check); err != nil {
		return err
	}
	defer e.checkTurns.release(copies.check)
	ids := slices.Collect(maps.Keys(copies.aside))
	quarantine, err := e.newQuarantine(ctx, map[int]string{40: "sha1", 64: "sha256"}[len(ids[0])], filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(quarantine) }()
	var packErr, indexErr strings.Builder
	pack, index := e.quarantineGit(ctx, quarantine, "pack-objects", "-q", "--stdout"), e.quarantineGit(ctx, quarantine, "index-pack", "--stdin")
	pack.Stdin, pack.Stderr, index.Stderr = strings.NewReader(strings.Join(ids, "\n")+"\n"), &packErr, &indexErr
	pack.Env = append(pack.Env, "GIT_OBJECT_DIRECTORY="+aside)
	if index.Stdin, err = pack.StdoutPipe(); err == nil {
		if err = pack.Start(); err == nil {
			err = errors.Join(index.Run(), pack.Wait())
		}
	}
	if err != nil {
		return fmt.Errorf("gitengine: %w: index-pack of the checkout's loose objects: %w. git said: %s", ErrObjectsRefused, err, sessionText(packErr.String()+"\n"+indexErr.String()))
	}
	// A wrong declared size packs under another id, maybe another's: one each.
	packs := filepath.Join(quarantine, "objects", "pack")
	idx, err := fs.Glob(os.DirFS(packs), "*.idx")
	var data []byte
	if err == nil && len(idx) == 1 {
		data, err = os.ReadFile(filepath.Join(packs, idx[0]))
	}
	size, table := len(ids[0])/2, 8+256*4
	if err != nil || len(data) < table+len(ids)*size || int(binary.BigEndian.Uint32(data[table-4:])) != len(ids) {
		return fmt.Errorf("gitengine: %w: the index of the checkout's %d loose objects %v: %v", ErrObjectsRefused, len(ids), idx, err)
	}
	for i := range ids {
		got := hex.EncodeToString(data[table+i*size : table+(i+1)*size])
		if !copies.aside[got] {
			return fmt.Errorf("gitengine: %w: a loose object of the checkout is not well-formed: it packs as object %s", ErrObjectsRefused, got)
		}
		delete(copies.aside, got)
	}
	if err = e.fsckAlone(ctx, run, quarantine); err != nil {
		return err
	}
	for _, id := range ids {
		if err = os.MkdirAll(filepath.Join(dst, id[:2]), 0o700); err == nil {
			err = os.Rename(filepath.Join(aside, id[:2], id[2:]), filepath.Join(dst, id[:2], id[2:]))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// linkRepoPack returns no names when repo has no such pack or refuses a link.
func linkRepoPack(ctx context.Context, sum string, size int64, repo, dst string) ([]string, error) {
	dir := filepath.Join(repo, "objects", "pack")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		base, ok := strings.CutSuffix(entry.Name(), ".pack")
		info, infoErr := entry.Info()
		if !ok || infoErr != nil || !info.Mode().IsRegular() || info.Size() != size {
			continue
		}
		names := []string{base + ".pack", base + ".idx"}
		if linked, linkErr := linkSamePack(ctx, sum, size, dir, names, dst); linkErr != nil || linked {
			return names, linkErr
		}
	}
	return nil, nil
}

func linkSamePack(ctx context.Context, sum string, size int64, dir string, names []string, dst string) (bool, error) {
	files := make([]*os.File, 0, len(names))
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()
	for _, name := range names {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return false, nil
		}
		files = append(files, f)
	}
	if have, err := fileSum(ctx, files[0], size); err != nil || have != sum {
		return false, err
	}
	for i, f := range files {
		if err := linkOpenFile(f, filepath.Join(dst, names[i])); err != nil && !errors.Is(err, fs.ErrExist) {
			return false, removeFile(filepath.Join(dst, names[0]))
		}
	}
	return true, nil
}

func fileSum(ctx context.Context, f *os.File, size int64) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, contextReader{ctx, io.NewSectionReader(f, 0, size)}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Remember only a refusal. A changed or missing file sends the reader
// through the full check, as does any failure to inspect it.
type shortObject struct {
	id   string
	info fs.FileInfo
	err  error
}

func (s *shortObject) unchanged(objects *os.Root) bool {
	dir, err := rootfs.OpenRoot(objects, s.id[:2])
	if err != nil {
		return false
	}
	defer func() { _ = dir.Close() }()
	info, err := dir.Lstat(s.id[2:])
	return err == nil && os.SameFile(s.info, info) && statOf(s.info) == statOf(info)
}

func checkLoose(ctx context.Context, in *os.File, dst string, copies *objectCopies) error {
	id := filepath.Base(filepath.Dir(dst)) + filepath.Base(dst)
	info, err := in.Stat()
	if err != nil {
		return err
	}
	release, err := copies.charge(info.Size())
	if err != nil {
		return err
	}
	defer release()
	held := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(dst))), asideDir, id[:2])
	if err = os.MkdirAll(held, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(held, "check-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	raw := io.TeeReader(contextReader{ctx, io.LimitReader(in, info.Size())}, tmp)
	h := sha1.New() //nolint:gosec // git names sha1 objects by their SHA-1.
	if len(id) == 64 {
		h = sha256.New()
	}
	z, err := zlib.NewReader(raw)
	if err == nil {
		_, err = io.Copy(h, z)
	}
	if err == nil {
		_, err = io.Copy(io.Discard, raw)
	}
	if err = errors.Join(err, tmp.Close()); errors.Is(err, io.ErrUnexpectedEOF) {
		err = fmt.Errorf("gitengine: %w: file %s is cut short and git will not replace it: delete it in the session, resumed if it ended",
			ErrObjectsRefused, filepath.Join(".git", "objects", id[:2], id[2:]))
		copies.check.short = &shortObject{id: id, info: info, err: err}
		return err
	} else if err != nil {
		return fmt.Errorf("gitengine: %w: read the checkout's object %s: %w", ErrObjectsRefused, id, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != id {
		return fmt.Errorf("gitengine: %w: the checkout's object file %s holds object %s", ErrObjectsRefused, id, got)
	}
	if err = os.Link(tmp.Name(), filepath.Join(held, id[2:])); errors.Is(err, fs.ErrExist) {
		err = nil
	}
	if err == nil {
		copies.aside[id], copies.asideBytes = true, copies.asideBytes+info.Size()
	}
	return err
}

// forgetChecks drops key's record of its pack checks and stops its check,
// running or waiting for a turn, with its place in the queue; a new
// checkout at key starts without them.
func (e *Engine) forgetChecks(key domain.RunID) {
	e.mu.Lock()
	c := e.objectChecks[key]
	delete(e.objectChecks, key)
	e.mu.Unlock()
	if c == nil {
		return
	}
	c.mu.Lock()
	stop := c.stop
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// retryTurns gives the one turn for a check past its first limit, apart
// from checkTurns, in the order asked.
type retryTurns struct {
	mu      sync.Mutex
	busy    bool
	waiting []*retryWait
}

// retryWait is a pack's check again waiting for its turn: ready closes when
// the turn comes, left when a new pack of the session needs a first check.
type retryWait struct {
	turns        *retryTurns
	ready, left  chan struct{}
	leaveOnce    sync.Once
	size         int64
	limit, after time.Duration
}

func (w *retryWait) leave() { w.leaveOnce.Do(func() { close(w.left) }) }

// err is the pack's refusal while it waits, with its place in the queue as
// it is now.
func (w *retryWait) err() error {
	w.turns.mu.Lock()
	ahead := slices.Index(w.turns.waiting, w)
	w.turns.mu.Unlock()
	place := "next in line"
	if ahead == 1 {
		place = "behind 1 other check"
	} else if ahead > 1 {
		place = fmt.Sprintf("behind %d other checks", ahead)
	}
	return checkAgain{fmt.Errorf("%w: The check of the %d-byte pack passed its %s limit. It is waiting its turn to be checked again with a %s limit: %s",
		ErrObjectsRefused, w.size, w.limit, w.after, place)}
}

// drop takes w out of the queue, and reports false when its turn came first.
func (t *retryTurns) drop(w *retryWait) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	i := slices.Index(t.waiting, w)
	if i >= 0 {
		t.waiting = slices.Delete(t.waiting, i, i+1)
	}
	return i >= 0
}

func (t *retryTurns) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.waiting) == 0 {
		t.busy = false
		return
	}
	close(t.waiting[0].ready)
	t.waiting = t.waiting[1:]
}

// errRetryLeft ends a check again's wait for a new pack's first check.
var errRetryLeft = errors.New("the check again left its queue")

// takeRetryTurn gives c's session the turn for a check past its first limit.
// Until the turn comes, the pack's result is a check again waiting; ctx
// ending or a new pack of the session takes it out of the queue.
func (e *Engine) takeRetryTurn(ctx context.Context, c *objectCheck, key string, size int64, last packResult) error {
	t := &e.retryTurns
	t.mu.Lock()
	if !t.busy {
		t.busy = true
		t.mu.Unlock()
	} else {
		w := &retryWait{turns: t, ready: make(chan struct{}), left: make(chan struct{}), size: size, limit: last.limit, after: min(2*last.limit, checkCeiling)}
		t.waiting = append(t.waiting, w)
		t.mu.Unlock()
		c.mu.Lock()
		c.checked[key] = packResult{err: last.err, limit: last.limit, waiting: w}
		c.mu.Unlock()
		var err error
		select {
		case <-w.ready:
		case <-w.left:
			err = errRetryLeft
		case <-ctx.Done():
			err = fmt.Errorf("gitengine: %w: %w", ErrObjectsChecking, ctx.Err())
		}
		if err != nil && !t.drop(w) {
			t.release()
		}
		c.mu.Lock()
		c.checked[key] = last
		c.mu.Unlock()
		if err != nil {
			return err
		}
	}
	select {
	case c.turn <- struct{}{}:
		return nil
	case <-ctx.Done():
		t.release()
		return fmt.Errorf("gitengine: %w: %w", ErrObjectsChecking, ctx.Err())
	}
}

type checkTurns struct {
	mu      sync.Mutex
	running int
	waiting []*objectCheck
}

// take gives c's session a turn once it holds none, in the order asked, so
// a session asking again is behind each session waiting already. When ctx
// ends, the session keeps its place for its next ask.
func (t *checkTurns) take(ctx context.Context, c *objectCheck) error {
	select {
	case c.turn <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("gitengine: %w: %w", ErrObjectsChecking, ctx.Err())
	}
	for {
		t.mu.Lock()
		if c.place == nil && t.running < maxObjectChecks && len(t.waiting) == 0 {
			t.running++
			t.mu.Unlock()
			return nil
		} else if c.place == nil {
			c.place = make(chan struct{})
			t.waiting = append(t.waiting, c)
		}
		place := c.place
		t.mu.Unlock()
		select {
		case <-place:
		case <-ctx.Done():
			<-c.turn
			return fmt.Errorf("gitengine: %w: %w", ErrObjectsChecking, ctx.Err())
		}
		t.mu.Lock()
		if c.place == place {
			c.place = nil
			t.mu.Unlock()
			return nil
		}
		t.mu.Unlock()
	}
}

func (t *checkTurns) release(c *objectCheck) {
	t.mu.Lock()
	t.passOn()
	t.mu.Unlock()
	<-c.turn
}

// passOn gives a turn that ended to the first waiting, which has checkWait
// to take it before it passes on. The caller holds mu.
func (t *checkTurns) passOn() {
	if len(t.waiting) == 0 {
		t.running--
		return
	}
	c, place := t.waiting[0], t.waiting[0].place
	t.waiting = t.waiting[1:]
	close(place)
	time.AfterFunc(checkWait, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if c.place == place {
			c.place = nil
			t.passOn()
		}
	})
}
