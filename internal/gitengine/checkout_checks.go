package gitengine

import (
	"compress/zlib"
	"context"
	"crypto/sha1" //nolint:gosec // git names sha1 objects by their SHA-1.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// maxObjectChecks is how many checks of checkout packs the server runs at
// once. Each runs index-pack with one thread (guestReceiveConfig), so on a
// two-CPU host one check leaves a CPU to everything else.
const maxObjectChecks = 2

// checkWait bounds how long reads wait for one run of a session's pack
// check, counted from its start, before they fail with errObjectsChecking;
// the check goes on.
const checkWait = 5 * time.Second

// packCheckTimeout bounds one run of a session's pack check.
const packCheckTimeout = 15 * time.Minute

var errObjectsChecking = errors.New("the session's objects are being checked; try again when the check ends")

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

// errPacksUnchecked is linkPacks' error for a checkout pack not yet checked.
var errPacksUnchecked = errors.New("the checkout holds a pack not yet checked")

// packResult is what checking one checkout pack gave: the files it put in
// the reader's pack folder, or why the pack was refused.
type packResult struct {
	names []string
	err   error
}

// objectCheck is one session's record of the checkout packs it checked, by
// the copyKey of the checkout's pack file, and its check that runs, if any,
// which closes done when it ends with err.
type objectCheck struct {
	mu      sync.Mutex
	checked map[string]packResult
	done    chan struct{}
	started time.Time
	err     error
}

func (e *Engine) objectCheckOf(run domain.RunID) *objectCheck {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.objectChecks == nil {
		e.objectChecks = make(map[domain.RunID]*objectCheck)
	}
	c := e.objectChecks[run]
	if c == nil {
		c = &objectCheck{checked: make(map[string]packResult)}
		e.objectChecks[run] = c
	}
	return c
}

// keep marks in copies.kept the reader's files of each complete pack in
// listed whose check passed, and fails with a pack's refusal, or with
// errPacksUnchecked while a pack waits for its check. Once every pack
// passed, the record keeps only those.
func (c *objectCheck) keep(src *os.Root, listed map[string]bool, dst string, copies *objectCopies) error {
	copies.kept = make(map[string]bool)
	c.mu.Lock()
	defer c.mu.Unlock()
	now := make(map[string]packResult)
	unchecked := false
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
		if !ok {
			unchecked = true
			continue
		} else if result.err != nil {
			return fmt.Errorf("pack/%s: %w", base, result.err)
		}
		for _, name := range result.names {
			if _, err = os.Lstat(filepath.Join(dst, name)); err != nil {
				ok = false
			}
			copies.kept[name] = true
		}
		if !ok {
			delete(c.checked, key)
			unchecked = true
			continue
		}
		now[key] = result
	}
	if unchecked {
		return errPacksUnchecked
	}
	c.checked = now
	return nil
}

// awaitPackCheck starts run's pack check unless one runs, and waits for it
// until ctx ends or checkWait from its start.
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
		c.done, c.started = done, time.Now()
		go func() {
			defer e.prunesRunning.Done()
			err := e.checkPacks(run, checkout, c)
			c.mu.Lock()
			c.done, c.err = nil, err
			c.mu.Unlock()
			close(done)
		}()
	}
	done, started := c.done, c.started
	c.mu.Unlock()
	if holdsEngineLocks(ctx) {
		return fmt.Errorf("gitengine: %w", errObjectsChecking)
	}
	wait := time.NewTimer(time.Until(started.Add(checkWait)))
	defer wait.Stop()
	select {
	case <-done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.err
	case <-ctx.Done():
		return fmt.Errorf("gitengine: %w: %w", errObjectsChecking, ctx.Err())
	case <-wait.C:
		return fmt.Errorf("gitengine: %w", errObjectsChecking)
	}
}

// checkPacks checks each complete pack of run's checkout that its record
// lacks, oldest first, one turn each, and records the result. A pack that
// fails is tried again once another passed, as its bases may be in that
// one. A refusal of the free disk or the end of the check is not recorded.
func (e *Engine) checkPacks(run domain.RunID, checkout string, c *objectCheck) error {
	ctx, cancel := context.WithTimeout(e.pruneCtx, packCheckTimeout)
	defer cancel()
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return err
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		return err
	}
	repo, err := e.repoPath(meta.Workspace)
	if err != nil {
		return err
	}
	gitDir, objects, err := e.openCheckoutDirs(checkout)
	if err != nil {
		return err
	}
	defer func() { _ = gitDir.Close(); _ = objects.Close() }()
	shallow, err := checkoutShallow(gitDir)
	if err != nil {
		return err
	}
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
		in   *os.File
		info fs.FileInfo
		key  string
		err  error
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
		_, done := c.checked[p.key]
		c.mu.Unlock()
		if !done && !slices.ContainsFunc(todo, func(q pending) bool { return q.key == p.key }) {
			todo = append(todo, p)
		}
	}
	slices.SortFunc(todo, func(a, b pending) int { return a.info.ModTime().Compare(b.info.ModTime()) })
	for len(todo) > 0 {
		var failed []pending
		for _, p := range todo {
			if err = e.checkTurns.take(ctx); err != nil {
				return err
			}
			names, checkErr := e.checkPack(ctx, p.in, p.info.Size(), repo, store, shallow)
			e.checkTurns.release()
			switch {
			case checkErr == nil:
				c.mu.Lock()
				c.checked[p.key] = packResult{names: names}
				c.mu.Unlock()
			case ctx.Err() != nil || errors.Is(checkErr, ErrSnapshotStorageLimit):
				return checkErr
			default:
				p.err = checkErr
				failed = append(failed, p)
			}
		}
		if len(failed) == len(todo) {
			c.mu.Lock()
			for _, p := range failed {
				c.checked[p.key] = packResult{err: p.err}
			}
			c.mu.Unlock()
			return nil
		}
		todo = failed
	}
	return nil
}

// checkPack puts the objects of the checkout pack in, of size bytes, into
// the reader and returns the names of the files it put there. A pack
// holding the same bytes as one of repo's is taken from repo; any other
// goes through index-pack --strict in a quarantine, so its objects are
// named by their content and its index is the server's. The quarantine
// takes the checkout's shallow list, so a shallow fetch's pack needs no
// parent beyond it.
func (e *Engine) checkPack(ctx context.Context, in *os.File, size int64, repo, store string, shallow []byte) ([]string, error) {
	reader := filepath.Join(store, checkoutReaderDir)
	dst := filepath.Join(reader, "objects", "pack")
	sum, err := fileSum(ctx, in, size)
	if err != nil {
		return nil, err
	}
	if names, linkErr := linkRepoPack(ctx, sum, size, repo, dst); linkErr != nil || names != nil {
		return names, linkErr
	}
	release, err := e.reserveCopy(dst)(size)
	if err != nil {
		return nil, err
	}
	defer release()
	quarantine, err := os.MkdirTemp(reader, "check-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(quarantine) }()
	format, err := e.git(ctx, repo, "rev-parse", "--show-object-format")
	if err == nil {
		_, err = e.git(ctx, "", "init", "--bare", "--quiet", "--object-format="+format, quarantine)
	}
	var objects string
	if err == nil {
		objects, err = filepath.Abs(filepath.Join(reader, "objects"))
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(quarantine, "objects", "info", "alternates"), []byte(objects+"\n"), 0o600)
	}
	if err == nil && shallow != nil {
		err = os.WriteFile(filepath.Join(quarantine, "shallow"), shallow, 0o600)
	}
	if err != nil {
		return nil, err
	}
	argv := append([]string{"-C", quarantine, "-c", "safe.directory=*"}, guestReceiveConfig...)
	argv = append(argv, "index-pack", "--strict", "--stdin", "--max-input-size="+strconv.FormatInt(size, 10))
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, argv...)
	cmd.Env = guestReceiveEnv(e.gitEnv())
	cmd.Stdin = contextReader{ctx, io.NewSectionReader(in, 0, size)}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err = cmd.Run(); err != nil {
		return nil, fmt.Errorf("gitengine: index-pack --strict of the checkout's pack: %w: %s", err, strings.TrimSpace(stderr.String()))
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

// linkRepoPack links into dst the pack of repo whose bytes hash to sum, with
// its own index, and returns their names; it returns none when repo has no
// such pack or a link is refused.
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

// linkSamePack links names, a pack in dir and its index, into dst when the
// pack's first size bytes hash to sum, and reports whether it did.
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

// fileSum is the SHA-256 of the first size bytes of f.
func fileSum(ctx context.Context, f *os.File, size int64) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, contextReader{ctx, io.NewSectionReader(f, 0, size)}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkLoose writes to dst a copy of the loose object in once its content
// hashes to dst's name: its folder's two digits, then its own.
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
	tmp, err := os.CreateTemp(filepath.Dir(dst), "check-")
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
	if err = errors.Join(err, tmp.Close()); err != nil {
		return fmt.Errorf("gitengine: read the checkout's object %s: %w", id, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != id {
		return fmt.Errorf("gitengine: the checkout's object file %s holds object %s", id, got)
	}
	if err = os.Link(tmp.Name(), dst); errors.Is(err, fs.ErrExist) {
		err = nil
	}
	return err
}

// checkTurns hands out up to maxObjectChecks turns to check checkout packs,
// in the order they were asked for.
type checkTurns struct {
	mu      sync.Mutex
	running int
	waiting []chan struct{}
}

func (t *checkTurns) take(ctx context.Context) error {
	t.mu.Lock()
	if t.running < maxObjectChecks && len(t.waiting) == 0 {
		t.running++
		t.mu.Unlock()
		return nil
	}
	turn := make(chan struct{})
	t.waiting = append(t.waiting, turn)
	t.mu.Unlock()
	select {
	case <-turn:
		return nil
	case <-ctx.Done():
		t.mu.Lock()
		defer t.mu.Unlock()
		if i := slices.Index(t.waiting, turn); i >= 0 {
			t.waiting = slices.Delete(t.waiting, i, i+1)
		} else {
			t.passOn()
		}
		return ctx.Err()
	}
}

func (t *checkTurns) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.passOn()
}

// passOn gives a turn that ended to the first waiting. The caller holds mu.
func (t *checkTurns) passOn() {
	if len(t.waiting) > 0 {
		close(t.waiting[0])
		t.waiting = t.waiting[1:]
		return
	}
	t.running--
}
