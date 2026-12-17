package scheduler

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
)

// Only the run's projector writes here. Keep the bytes out of the item log
// and reuse a file if the keeper replays a message after a restart.
func saveReplyImage(dir, encoded string) (acphost.Content, error) {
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
	ref := acphost.Content{Type: "image", MimeType: mime, URI: "aether://reply/" + id}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return acphost.Content{}, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return acphost.Content{}, err
	}
	total := int64(len(data))
	for _, file := range files {
		if file.Name() == id {
			return ref, nil
		}
		info, statErr := file.Info()
		if statErr != nil {
			return acphost.Content{}, statErr
		}
		total += info.Size()
	}
	if len(files) >= 64 || total > 128<<20 {
		return acphost.Content{}, errors.New("session reply image limit reached")
	}
	tmp, err := os.CreateTemp(dir, ".writing-")
	if err != nil {
		return acphost.Content{}, err
	}
	_, writeErr := tmp.Write(data)
	if err = errors.Join(writeErr, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, id))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		var linkErr *os.LinkError
		if errors.As(err, &linkErr) {
			return acphost.Content{}, fmt.Errorf("store reply image: %w", linkErr.Err)
		}
		return acphost.Content{}, err
	}
	return ref, nil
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
