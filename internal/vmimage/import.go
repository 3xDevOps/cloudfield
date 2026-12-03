package vmimage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

// ImportImage builds the base disk of an image sent to this machine as
// `docker save` output, checks that its config digest is id and that its
// layers are the ones that config names, and tags it ref. A host gets the
// images that exist only on its primary this way.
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
	if err = checkLayers(img); err != nil {
		return Base{}, fmt.Errorf("vmimage: image %s: %w", ref, err)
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
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load(id)
}

// checkLayers reads every layer of img and compares it with the diff ID its
// config names, which the config digest covers; a docker save archive's
// layers are otherwise taken as they are.
func checkLayers(img v1.Image) error {
	file, err := img.ConfigFile()
	if err != nil {
		return err
	}
	layers, err := img.Layers()
	if err != nil {
		return err
	}
	if len(layers) != len(file.RootFS.DiffIDs) {
		return fmt.Errorf("it has %d layers and its config names %d", len(layers), len(file.RootFS.DiffIDs))
	}
	for i, layer := range layers {
		rc, err := layer.Uncompressed()
		if err != nil {
			return err
		}
		sum := sha256.New()
		_, err = io.Copy(sum, rc)
		if err = errors.Join(err, rc.Close()); err != nil {
			return err
		}
		if got := "sha256:" + hex.EncodeToString(sum.Sum(nil)); got != file.RootFS.DiffIDs[i].String() {
			return fmt.Errorf("layer %d has diff ID %s, and its config names %s", i+1, got, file.RootFS.DiffIDs[i])
		}
	}
	return nil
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
