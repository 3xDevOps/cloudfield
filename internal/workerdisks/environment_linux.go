package workerdisks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
)

type environmentDisk struct {
	Size   int64           `json:"size"`
	Digest artifact.Digest `json:"digest"`
}

type environment struct {
	Binding record          `json:"binding"`
	Member  string          `json:"member"`
	Version uint64          `json:"version"`
	Base    environmentDisk `json:"base"`
	Program environmentDisk `json:"program"`
}

type stagedEnvironment struct {
	environment
	Files artifact.Digest `json:"files"`
}

// Staging and create each hold the session turn. Include ctime to detect
// writes even if mtime is restored. The VM links these private files into
// its own directory only after lookup.
func (e environment) files(dir string) (artifact.Digest, error) {
	sum := sha256.New()
	if err := json.NewEncoder(sum).Encode(e); err != nil {
		return artifact.Digest{}, err
	}
	for _, part := range []struct {
		name string
		disk environmentDisk
	}{{"base.raw", e.Base}, {"program.raw", e.Program}} {
		var st unix.Stat_t
		if err := unix.Lstat(filepath.Join(dir, part.name), &st); err != nil {
			return artifact.Digest{}, err
		}
		if st.Mode != unix.S_IFREG|0o400 || st.Nlink != 1 || part.disk.Size <= 0 || st.Size != part.disk.Size {
			return artifact.Digest{}, errors.New("worker disks: expected a private read-only environment disk of the selected size")
		}
		_, _ = fmt.Fprintf(sum, "%d %d %d %d %d %d\n", st.Dev, st.Ino, st.Uid, st.Gid, st.Mtim.Nano(), st.Ctim.Nano())
	}
	return artifact.Digest(sum.Sum(nil)), nil
}

// The VM receives disk.img, never a share of the state directory. Files
// beside it follow the same generation through removal and quarantine.
func (p *Provider) environmentDirs(ctx context.Context, b hostvm.Binding) (dir, scratch string, err error) {
	root, err := p.root(b.Team)
	if err != nil {
		return "", "", err
	}
	if !runPattern.MatchString(b.Run) || b.Generation < 1 || b.Create == "" {
		return "", "", errors.New("worker disks: missing session, generation or create")
	}
	binding := recordPath(root, b.Run)
	dir = filepath.Join(statePath(root, b.Run, b.Generation), "environment")
	checkout := checkoutPath(root, checkoutKey(b.Team, b.Run))
	for _, path := range []string{binding, filepath.Join(checkout, checkoutDisk), filepath.Join(dir, "selection.json")} {
		if err = plainUnder(p.dataDir, path); err != nil {
			return "", "", err
		}
	}
	if info, statErr := os.Lstat(binding); statErr != nil || !info.Mode().IsRegular() {
		return "", "", errors.Join(statErr, errors.New("worker disks: expected a regular binding file"))
	}
	if _, err = p.Bound(ctx, b); err != nil {
		return "", "", err
	}
	return dir, filepath.Join(root, "state"), ctx.Err()
}

// StageEnvironment publishes both raw disks under the caller's session turn.
// A retry must name the same publication and find both disks intact.
func (p *Provider) StageEnvironment(ctx context.Context, b hostvm.Binding, member string, version uint64, base, program Image) error {
	dir, scratch, err := p.environmentDirs(ctx, b)
	if err != nil {
		return err
	}
	if member == "" || version == 0 {
		return errors.New("worker disks: missing environment member or version")
	}
	disks := []struct {
		name  string
		image Image
	}{{"base.raw", base}, {"program.raw", program}}
	for _, disk := range disks {
		image := disk.image
		if image.Data == nil || image.File != "" || image.Blocks || image.Size <= 0 || image.Digest == (artifact.Digest{}) {
			return errors.New("worker disks: expected raw environment disks with sizes and digests")
		}
	}
	want := environment{
		Binding: recordOf(b), Member: member, Version: version,
		Base: environmentDisk{base.Size, base.Digest}, Program: environmentDisk{program.Size, program.Digest},
	}
	replay := func() error {
		_, _, checkErr := readEnvironment(ctx, dir, b, hex.EncodeToString(base.Digest[:]), &want)
		if checkErr != nil {
			return checkErr
		}
		return errors.Join(syncDir(filepath.Dir(dir)), syncDir(scratch))
	}
	if _, err = os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return err
		}
		return replay()
	}
	// Worker startup sweeps these directories before accepting transfers.
	tmp, err := os.MkdirTemp(scratch, ".environment-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for _, disk := range disks {
		f, openErr := os.OpenFile(filepath.Join(tmp, disk.name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
		if openErr != nil {
			return openErr
		}
		disk.image.Data = environmentReader{ctx, disk.image.Data}
		if err = disk.image.WriteRaw(f); err != nil {
			return fmt.Errorf("worker disks: stage %s: %w", disk.name, err)
		}
	}
	files, err := want.files(tmp)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(stagedEnvironment{environment: want, Files: files})
	if err != nil {
		return err
	}
	if err = publishNew(filepath.Join(tmp, "selection.json"), raw); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	err = unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, dir, unix.RENAME_NOREPLACE)
	if errors.Is(err, fs.ErrExist) {
		return replay()
	}
	if err != nil {
		return fmt.Errorf("worker disks: publish environment: %w", err)
	}
	return errors.Join(syncDir(filepath.Dir(dir)), syncDir(scratch))
}

// Environment checks that the create names the same base and that neither
// verified disk has changed. Only staging and its retries read disk bytes.
func (p *Provider) Environment(ctx context.Context, b hostvm.Binding, digest string) (string, string, error) {
	dir, _, err := p.environmentDirs(ctx, b)
	if err != nil {
		return "", "", err
	}
	return readEnvironment(ctx, dir, b, digest, nil)
}

func readEnvironment(ctx context.Context, dir string, b hostvm.Binding, digest string, replay *environment) (string, string, error) {
	path := filepath.Join(dir, "selection.json")
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return "", "", errors.Join(err, errors.New("worker disks: expected an environment selection"))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	var kept stagedEnvironment
	if err = json.Unmarshal(raw, &kept); err != nil {
		return "", "", err
	}
	if kept.Binding != recordOf(b) || kept.Member == "" || kept.Version == 0 ||
		hex.EncodeToString(kept.Base.Digest[:]) != digest || replay != nil && kept.environment != *replay {
		return "", "", errors.New("worker disks: environment selection does not match the create")
	}
	files, err := kept.files(dir)
	if err != nil || files != kept.Files {
		return "", "", errors.Join(err, errors.New("worker disks: staged environment changed"))
	}
	base, program := filepath.Join(dir, "base.raw"), filepath.Join(dir, "program.raw")
	if replay == nil {
		return base, program, nil
	}
	for name, disk := range map[string]environmentDisk{base: kept.Base, program: kept.Program} {
		f, openErr := os.Open(name)
		if openErr != nil {
			return "", "", openErr
		}
		_, checkErr := io.Copy(io.Discard, artifact.VerifiedDisk(environmentReader{ctx, f}, disk.Digest, disk.Size))
		if err = errors.Join(checkErr, f.Close()); err != nil {
			return "", "", fmt.Errorf("worker disks: verify %s: %w", filepath.Base(name), err)
		}
	}
	return base, program, nil
}

type environmentReader struct {
	ctx context.Context
	r   io.Reader
}

func (r environmentReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
