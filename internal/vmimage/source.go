package vmimage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// resolve finds ref in its registry, anonymously as Docker pulls it, or for
// an cloudfield/ reference in Docker. digest is the one the registry serves for
// ref, "" for an image from Docker. cleanup removes the spooled docker save.
func (s *Store) resolve(ctx context.Context, ref string) (img v1.Image, digest string, cleanup func(), err error) {
	if runtime.LocalOnlyImage(ref) {
		img, cleanup, err = s.fromDocker(ctx, ref)
		return img, "", cleanup, err
	}
	parsed, err := name.ParseReference(ref)
	if err != nil {
		return nil, "", nil, fmt.Errorf("vmimage: image reference %s: %w", ref, err)
	}
	desc, err := remote.Get(parsed, remote.WithContext(ctx),
		remote.WithPlatform(v1.Platform{OS: "linux", Architecture: goruntime.GOARCH}))
	if err == nil {
		img, err = desc.Image()
	}
	if err != nil {
		return nil, "", nil, fmt.Errorf("vmimage: pull %s: %w", ref, err)
	}
	return img, desc.Digest.String(), func() {}, nil
}

func (s *Store) fromDocker(ctx context.Context, ref string) (v1.Image, func(), error) {
	if s.docker == nil {
		return nil, nil, fmt.Errorf("vmimage: image %s is built locally and is not in the store: %w", ref, runtime.ErrNotFound)
	}
	rc, err := s.docker.SaveImage(ctx, ref)
	if err != nil {
		return nil, nil, err
	}
	img, cleanup, err := s.spoolImage(ref, "Docker", rc)
	if closeErr := rc.Close(); closeErr != nil && err == nil {
		cleanup()
		err = fmt.Errorf("vmimage: read %s from Docker: %w", ref, closeErr)
	}
	if err != nil {
		return nil, nil, err
	}
	return img, cleanup, nil
}

// build makes the base disk id of img and tags it ref, or only tags it when
// the base already exists.
func (s *Store) build(ctx context.Context, img v1.Image, id, ref string) error {
	if tagged, err := s.tagIfExists(ref, id); tagged || err != nil {
		return err
	}
	file, err := img.ConfigFile()
	if err != nil {
		return fmt.Errorf("read image config: %w", err)
	}
	if file.OS != "linux" || file.Architecture != goruntime.GOARCH {
		return fmt.Errorf("image is for %s/%s, this server runs linux/%s", file.OS, file.Architecture, goruntime.GOARCH)
	}
	work, err := os.MkdirTemp(s.tmpDir(), "base-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()
	if s.configsOnly {
		// An empty file in the disk's place, so commit and the sweep treat
		// every base alike.
		err = os.WriteFile(filepath.Join(work, "disk.raw"), nil, 0o600)
	} else {
		err = buildRoot(ctx, img, work)
	}
	if err != nil {
		return err
	}
	cfg := ImageConfig{
		User:       file.Config.User,
		Env:        file.Config.Env,
		WorkingDir: file.Config.WorkingDir,
		Labels:     file.Config.Labels,
	}
	_, err = s.commit(work, record{ID: id, Config: cfg}, ref)
	return err
}

// buildRoot makes disk.raw in work, an ext4 disk of img's files.
func buildRoot(ctx context.Context, img v1.Image, work string) error {
	stage := filepath.Join(work, "root")
	if err := os.Mkdir(stage, 0o755); err != nil {
		return err
	}
	if err := extractImage(ctx, img, stage); err != nil {
		return err
	}
	if err := mkfs(ctx, filepath.Join(work, "disk.raw"), rootSize, "cloudfield-root", stage); err != nil {
		return err
	}
	return os.RemoveAll(stage)
}

func (s *Store) tagIfExists(ref, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := os.Stat(filepath.Join(s.basesDir(), dirName(id)))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, s.tagLocked(ref, id)
}

func extractImage(ctx context.Context, img v1.Image, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	rc := mutate.Extract(img)
	err = extract(ctx, rc, root)
	// mutate.Extract ends the tar cleanly even when a layer fails and
	// reports the failure after it, so a read past where extract stopped
	// returns that failure, or data when extract stopped on its own error.
	if _, readErr := rc.Read(make([]byte, 1)); readErr != nil && !errors.Is(readErr, io.EOF) {
		err = sourceError{fmt.Errorf("vmimage: read image layers: %w", readErr)}
	}
	return errors.Join(err, rc.Close())
}
