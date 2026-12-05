package gitengine

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
)

// openCheckoutDirs checks a session checkout's .git as checkoutGitFiles does
// and opens .git and .git/objects as roots. Every file the server writes into
// them goes through these handles.
func (e *Engine) openCheckoutDirs(checkout string) (gitDir, objects *os.Root, err error) {
	gitDir, _, err = e.openCheckoutGitIndex(checkout)
	if err != nil {
		return nil, nil, err
	}
	objects, err = rootfs.OpenRoot(gitDir, "objects")
	if err != nil {
		_ = gitDir.Close()
		return nil, nil, fmt.Errorf("gitengine: open %s/.git/objects: %w", checkout, err)
	}
	return gitDir, objects, nil
}

// checkoutLock is git's lock file for name in a checkout's .git: name.lock,
// created exclusively and renamed over name to commit it.
type checkoutLock struct {
	dir  *os.Root
	name string
	file *os.File
	done bool
}

func lockCheckoutFile(dir *os.Root, name string) (*checkoutLock, error) {
	file, err := dir.OpenFile(name+".lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, fmt.Errorf("gitengine: lock checkout %s: %w", name, err)
	}
	return &checkoutLock{dir: dir, name: name, file: file}, nil
}

// write fills the lock file and closes it, giving it mtime first unless that
// is zero; commit then puts it in place.
func (l *checkoutLock) write(data []byte, mtime time.Time) error {
	_, err := l.file.Write(data)
	if err == nil && !mtime.IsZero() {
		err = setFileTime(l.file, mtime)
	}
	if closeErr := l.file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("gitengine: write checkout %s: %w", l.name, err)
	}
	return nil
}

func (l *checkoutLock) commit() error {
	if err := l.dir.Rename(l.name+".lock", l.name); err != nil {
		return fmt.Errorf("gitengine: write checkout %s: %w", l.name, err)
	}
	l.done = true
	return nil
}

func (l *checkoutLock) release() {
	if !l.done {
		_ = l.file.Close()
		_ = l.dir.Remove(l.name + ".lock")
	}
}

// readGitFile reads the regular file name under a checkout's opened .git,
// never through a link.
func readGitFile(gitDir *os.Root, name string, limit int64) ([]byte, error) {
	file, err := rootfs.Open(gitDir, name)
	if err != nil {
		return nil, fmt.Errorf("gitengine: read checkout %s: %w", name, err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, fmt.Errorf("gitengine: read checkout %s: %w", name, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("gitengine: checkout %s exceeds %d bytes", name, limit)
	}
	return data, nil
}

// installObjects copies the object files under src, a server-owned object
// directory, into the checkout's objects. A pack's index goes in last, since
// it is what makes git use the pack, and a .keep beside it first, so a git
// repack in the checkout does not drop the pack before a ref names what it
// holds. release removes the .keep files it created.
func installObjects(objects *os.Root, src string) (release func(), err error) {
	var keeps []string
	release = func() {
		for _, name := range keeps {
			_ = objects.Remove(name)
		}
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	dirs, err := os.ReadDir(src)
	if err != nil {
		return release, fmt.Errorf("gitengine: list new objects: %w", err)
	}
	var indexes []string
	for _, dir := range dirs {
		if !dir.IsDir() || dir.Name() == "info" {
			continue
		}
		var files []os.DirEntry
		if files, err = os.ReadDir(filepath.Join(src, dir.Name())); err != nil {
			return release, fmt.Errorf("gitengine: list new objects: %w", err)
		}
		for _, file := range files {
			name := dir.Name() + "/" + file.Name()
			if strings.HasSuffix(name, ".idx") {
				indexes = append(indexes, name)
				continue
			}
			if err = installObject(objects, src, name); err != nil {
				return release, err
			}
		}
	}
	for _, name := range indexes {
		keep := strings.TrimSuffix(name, ".idx") + ".keep"
		file, keepErr := objects.OpenFile(keep, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o444)
		switch {
		case keepErr == nil:
			keeps = append(keeps, keep)
			_ = file.Close()
		case !errors.Is(keepErr, fs.ErrExist):
			return release, fmt.Errorf("gitengine: write checkout objects/%s: %w", keep, keepErr)
		}
		if err = installObject(objects, src, name); err != nil {
			return release, err
		}
	}
	return release, nil
}

// installObject writes src/name into objects as git writes an object file:
// a temporary file in the same directory, linked to its name, and an
// existing file of that name kept.
func installObject(objects *os.Root, src, name string) error {
	dirName, base := path.Split(name)
	dirName = path.Clean(dirName)
	if err := objects.Mkdir(dirName, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("gitengine: create checkout objects/%s: %w", dirName, err)
	}
	dir, err := rootfs.OpenRoot(objects, dirName)
	if err != nil {
		return fmt.Errorf("gitengine: open checkout objects/%s: %w", dirName, err)
	}
	defer func() { _ = dir.Close() }()
	in, err := os.Open(filepath.Join(src, filepath.FromSlash(name)))
	if err != nil {
		return fmt.Errorf("gitengine: read new object %s: %w", name, err)
	}
	defer func() { _ = in.Close() }()
	tmp := "tmp_obj_" + rand.Text()
	out, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o444)
	if err != nil {
		return fmt.Errorf("gitengine: write checkout objects/%s: %w", name, err)
	}
	defer func() { _ = dir.Remove(tmp) }()
	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		if err = dir.Link(tmp, base); errors.Is(err, fs.ErrExist) {
			err = nil
		}
	}
	if err != nil {
		return fmt.Errorf("gitengine: write checkout objects/%s: %w", name, err)
	}
	return nil
}

// scratchBeside makes a server-owned scratch directory next to the run's
// snapshot store; the caller removes it.
func (e *Engine) scratchBeside(run domain.RunID, kind string) (string, error) {
	store, err := e.snapshotStorePath(run)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(filepath.Dir(store), filepath.Base(store)+"."+kind+"-")
	if err != nil {
		return "", fmt.Errorf("gitengine: scratch directory for session %s: %w", run, err)
	}
	return dir, nil
}

// fetchCheckoutCommits brings into dst, a server-owned repository, the
// commits ids name and what they reach that dst lacks, through upload-pack in
// reader, a scratch repository that reads the checkout's objects. It returns
// each id peeled to its commit; an id the checkout does not hold as a commit
// or a tag of one is refused.
func (e *Engine) fetchCheckoutCommits(ctx context.Context, reader, dst string, ids []string) ([]string, error) {
	commits := make([]string, len(ids))
	var refspecs strings.Builder
	for i, id := range ids {
		commit, err := e.git(ctx, reader, "rev-parse", "--verify", "--quiet", id+"^{commit}")
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return nil, fmt.Errorf("gitengine: the checkout names %s, which is not a commit it holds", id)
		}
		if err != nil {
			return nil, err
		}
		ref := "refs/source/" + strconv.Itoa(i)
		if _, err = e.git(ctx, reader, "update-ref", ref, commit); err != nil {
			return nil, err
		}
		refspecs.WriteString(ref + ":" + ref + "\n")
		commits[i] = commit
	}
	return commits, e.fetchFromReader(ctx, reader, dst, refspecs.String())
}

// fetchFromReader fetches the refspecs or object ids in lines, one per line,
// from reader into dst as one pack, so no object file dst already reaches is
// touched. upload-pack takes no configuration from the fetch, so the one
// that lets an object be asked for by id is on its command line.
func (e *Engine) fetchFromReader(ctx context.Context, reader, dst, lines string) error {
	uploadPack := "'" + strings.ReplaceAll(e.cfg.GitPath, "'", `'\''`) + "' -c uploadpack.allowAnySHA1InWant=true upload-pack"
	if _, err := e.gitInput(ctx, dst, e.gitEnv("fetch.unpackLimit=1"), []byte(lines),
		"fetch", "--quiet", "--no-tags", "--stdin", "--upload-pack="+uploadPack, reader); err != nil {
		return fmt.Errorf("gitengine: read the checkout's objects: %w", err)
	}
	return nil
}

// installPack writes into the checkout's objects a pack of what wants reach
// in repo and haves do not, indexed in dir, a new server-owned directory.
// release, which the caller runs once a ref names the wants, lets git repack
// the pack again.
func (e *Engine) installPack(ctx context.Context, objects *os.Root, dir, repo string, wants, haves []string) (release func(), err error) {
	release = func() {}
	format, err := e.git(ctx, repo, "rev-parse", "--show-object-format")
	if err != nil {
		return release, err
	}
	if _, err = e.git(ctx, "", "init", "--bare", "--quiet", "--object-format="+format, dir); err != nil {
		return release, err
	}
	path := filepath.Join(dir, "incoming.pack")
	out, err := os.Create(path)
	if err != nil {
		return release, fmt.Errorf("gitengine: stage new objects: %w", err)
	}
	err = e.packObjects(ctx, repo, wants, haves, out)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return release, err
	}
	in, err := os.Open(path)
	if err != nil {
		return release, fmt.Errorf("gitengine: stage new objects: %w", err)
	}
	defer func() { _ = in.Close() }()
	var header [12]byte
	if _, err = io.ReadFull(in, header[:]); err != nil {
		return release, fmt.Errorf("gitengine: read new objects: %w", err)
	}
	if binary.BigEndian.Uint32(header[8:]) == 0 {
		return release, nil
	}
	if _, err = in.Seek(0, io.SeekStart); err != nil {
		return release, fmt.Errorf("gitengine: read new objects: %w", err)
	}
	cmd := exec.CommandContext(ctx, e.cfg.GitPath, "-C", dir, "-c", "safe.directory=*", "index-pack", "--stdin")
	cmd.Env = e.gitEnv()
	cmd.Stdin = in
	if output, runErr := cmd.CombinedOutput(); runErr != nil {
		return release, fmt.Errorf("gitengine: index new objects: %w: %s", runErr, strings.TrimSpace(string(output)))
	}
	return installObjects(objects, filepath.Join(dir, "objects"))
}
