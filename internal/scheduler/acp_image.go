package scheduler

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
)

// Only the run's projector writes here. Keep the bytes out of the item log
// and reuse a file if the keeper replays a message after a restart.
func saveReplyImage(dir, encoded string, syncFile func(*os.File) error) (acphost.Content, error) {
	if len(encoded) > base64.StdEncoding.EncodedLen(domain.MaxImageBytes) {
		return acphost.Content{}, errors.New("image exceeds the 8 MiB limit")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return acphost.Content{}, fmt.Errorf("decode agent image: %w", err)
	}
	_, mime, err := memberhome.ValidateImage(data)
	if err != nil {
		return acphost.Content{}, err
	}
	id := fmt.Sprintf("%x", sha256.Sum256(data))
	ref := acphost.Content{Type: "image", MimeType: mime, URI: "cloudfield://reply/" + id}
	path := filepath.Join(dir, id)
	// A replay may find an image whose rename succeeded but whose sync failed.
	finish := func() (acphost.Content, error) {
		if syncFile != nil {
			for _, name := range []string{path, dir, filepath.Dir(dir)} {
				f, openErr := os.Open(name)
				if openErr != nil {
					return acphost.Content{}, openErr
				}
				if syncErr := errors.Join(syncFile(f), f.Close()); syncErr != nil {
					return acphost.Content{}, fmt.Errorf("%w: %w", acphost.ErrReplyImageWrite, syncErr)
				}
			}
		}
		return ref, nil
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return acphost.Content{}, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return acphost.Content{}, err
	}
	total := int64(len(data))
	count := len(files)
	for _, file := range files {
		if file.Name() == id {
			if syncFile == nil {
				return ref, nil
			}
			old, readErr := os.ReadFile(path)
			if readErr != nil {
				return acphost.Content{}, readErr
			}
			if bytes.Equal(old, data) {
				return finish()
			}
			count--
			continue
		}
		info, statErr := file.Info()
		if statErr != nil {
			return acphost.Content{}, statErr
		}
		total += info.Size()
	}
	if count >= 64 || total > 128<<20 {
		return acphost.Content{}, errors.New("session reply image limit reached")
	}
	tmp, err := os.CreateTemp(dir, ".writing-")
	if err != nil {
		return acphost.Content{}, err
	}
	_, writeErr := tmp.Write(data)
	if err = errors.Join(writeErr, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		var linkErr *os.LinkError
		if errors.As(err, &linkErr) {
			return acphost.Content{}, fmt.Errorf("%w: %w", acphost.ErrReplyImageWrite, linkErr.Err)
		}
		return acphost.Content{}, err
	}
	return finish()
}

func (s *Scheduler) ReadACPImage(run domain.RunID, id string) ([]byte, string, error) {
	if len(id) != sha256.Size*2 {
		return nil, "", errors.New("invalid reply image ID")
	}
	if _, err := hex.DecodeString(id); err != nil {
		return nil, "", errors.New("invalid reply image ID")
	}
	data, err := os.ReadFile(filepath.Join(s.cfg.PTY.ItemLogPath(run)+".images", id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", fmt.Errorf("reply image: %w", os.ErrNotExist)
	}
	if err != nil {
		return nil, "", fmt.Errorf("read reply image: %w", err)
	}
	_, mime, err := memberhome.ValidateImage(data)
	if err != nil {
		return nil, "", err
	}
	return data, mime, nil
}
