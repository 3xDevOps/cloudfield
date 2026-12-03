package vmimage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

// ImportImage builds the base disk of an image sent to this machine as
// `docker save` output, checks that its config digest is id, and tags it
// ref. A host gets the images that exist only on its primary this way.
func (s *Store) ImportImage(ctx context.Context, ref, id string, r io.Reader) (Base, error) {
	img, cleanup, err := s.spoolImage(ref, "the primary", r)
	if err != nil {
		return Base{}, err
	}
	defer cleanup()
	digest, err := img.ConfigName()
	if err != nil {
		return Base{}, fmt.Errorf("vmimage: image %s: %w", ref, err)
	}
	if digest.String() != id {
		return Base{}, fmt.Errorf("vmimage: image %s has config digest %s, not the %s it was sent as", ref, digest, id)
	}
	if _, err, _ = s.builds.Do("id:"+id, func() (any, error) {
		buildCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), buildTimeout)
		defer cancel()
		return nil, s.build(buildCtx, img, id, ref)
	}); err != nil {
		return Base{}, fmt.Errorf("vmimage: base disk for %s: %w", ref, err)
	}
	s.mu.Lock()
	err = s.tagLocked(ref, id)
	s.mu.Unlock()
	if err != nil {
		return Base{}, err
	}
	return s.LookupBase(ref)
}

// Images returns the config digests of the image base disks the store
// holds; saved and prepared bases are not images.
func (s *Store) Images() ([]string, error) {
	entries, err := os.ReadDir(s.basesDir())
	if err != nil {
		return nil, fmt.Errorf("vmimage: list base disks: %w", err)
	}
	var ids []string
	for _, e := range entries {
		if hex, ok := strings.CutPrefix(e.Name(), "sha256-"); ok {
			ids = append(ids, "sha256:"+hex)
		}
	}
	return ids, nil
}

// spoolImage reads the `docker save` output of ref, from source, into a
// file, which cleanup removes.
func (s *Store) spoolImage(ref, source string, r io.Reader) (v1.Image, func(), error) {
	spool, err := os.CreateTemp(s.tmpDir(), "docker-save-*.tar")
	if err != nil {
		return nil, nil, fmt.Errorf("vmimage: spool %s: %w", ref, err)
	}
	cleanup := func() { _ = os.Remove(spool.Name()) }
	_, err = io.Copy(spool, r)
	if err = errors.Join(err, spool.Close()); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("vmimage: read %s from %s: %w", ref, source, err)
	}
	img, err := tarball.ImageFromPath(spool.Name(), nil)
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("vmimage: read %s from %s: %w", ref, source, err)
	}
	return img, cleanup, nil
}
