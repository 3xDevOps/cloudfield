package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func nativeSessions(cfg Config, objects *artifact.Folder) (string, func(context.Context, store.WorkerCaptureIntent, artifact.Point, func(*os.Root) error) error) {
	if !cfg.ControllerOnly || cfg.Workers == nil || (!cfg.Workers.TimedRelease && !cfg.Workers.CaptureGitOnly) || cfg.Installs == nil || !cfg.Installs.workerEditors {
		return "", nil
	}
	dir := filepath.Join(cfg.DataDir, "native")
	state := cfg.Workers.StateDir
	return dir, func(ctx context.Context, i store.WorkerCaptureIntent, p artifact.Point, consume func(*os.Root) error) (err error) {
		if objects == nil || state == "" || !guest.ValidCheckoutKey(string(i.Run)) || p.Run != i.Run || p.Generation != i.Generation || p.Wake != i.Wake || p.Live || p.Manifest == (artifact.Digest{}) {
			return store.ErrConflict
		}
		tmp, err := os.MkdirTemp(filepath.Join(dir, string(i.Run)), ".read-")
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
		dst := filepath.Join(tmp, "state")
		if err = objects.RestoreState(ctx, p, dst); err != nil {
			return err
		}
		raw, err := os.ReadFile(filepath.Join(dst, "dirs.json"))
		if err != nil {
			return err
		}
		var dirs []string
		if json.Unmarshal(raw, &dirs) != nil || !slices.Equal(dirs, []string{state}) {
			return store.ErrConflict
		}
		disk, err := os.Open(filepath.Join(dst, "disk.img"))
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, disk.Close()) }()
		return native.ReadVM(ctx, disk, consume)
	}
}
