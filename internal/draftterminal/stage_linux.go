package draftterminal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

const stateDir = "draft"

type Edit struct {
	draft.Owner
	Draft, Operation string
	Generation       int64
}

type Transfer struct {
	Version int
	Edit
	Target workerrecovery.Target
	Point  artifact.Point
}

// Journal binds committed draft edits to their reserved worker routes.
// Retain must fence the writer and advance the durable point before acknowledgement.
// Claim must atomically check current authority, route and latest retained point
// and consume the destination reservation once, even if Stage loses its reply.
type Journal interface {
	Retain(context.Context, Transfer) error
	Claim(context.Context, Transfer) error
}

type Adapter struct {
	Owner   draft.Owner
	Objects *artifact.Folder
	Scratch string
	Journal Journal
}

func (a Adapter) check(t Transfer) error {
	s := t.Target.Source
	if t.Version != 1 || a.Objects == nil || a.Journal == nil ||
		t.Owner != a.Owner || t.Cluster == "" || t.Team == "" || t.Member == "" ||
		t.Draft == "" || t.Operation == "" || t.Generation <= 0 ||
		s.Team != t.Team || s.Run == "" || s.Worker == "" || s.Generation <= 0 ||
		t.Point.Run != s.Run || t.Point.Generation != s.Generation || t.Point.At.IsZero() ||
		t.Point.Live || t.Point.Size <= 0 || t.Point.Disk == (artifact.Digest{}) {
		return errors.New("invalid draft transfer")
	}
	return nil
}

// Retain accepts a fenced private disk even when the install did not finish.
// The destination can be reserved later by the journal.
func (a Adapter) Retain(ctx context.Context, t Transfer, disk io.Reader) (Transfer, error) {
	if err := a.check(t); err != nil {
		return Transfer{}, err
	}
	if t.Target.Worker != "" || t.Target.Generation != 0 || disk == nil || t.Point.Manifest != (artifact.Digest{}) {
		return Transfer{}, errors.New("expected a new draft capture")
	}
	defer a.Objects.Hold()()
	p, err := a.Objects.SaveState(ctx, t.Point.Capture, []string{stateDir}, artifact.VerifiedDisk(disk, t.Point.Disk, t.Point.Size))
	if err != nil {
		return Transfer{}, err
	}
	t.Point = p
	if err = a.Objects.CheckState(ctx, p); err != nil {
		return Transfer{}, err
	}
	if err = a.Journal.Retain(ctx, t); err != nil {
		return Transfer{}, err
	}
	return t, nil
}

// Stage takes the reserved worker's Stage method. It never boots or publishes.
func (a Adapter) Stage(ctx context.Context, t Transfer, install workerrecovery.Install) (err error) {
	if err = a.check(t); err != nil {
		return err
	}
	if t.Target.Worker == "" || t.Target.Generation <= t.Target.Source.Generation || install == nil || !filepath.IsAbs(a.Scratch) || t.Point.Manifest == (artifact.Digest{}) {
		return errors.New("missing draft staging resources")
	}
	if err = a.Journal.Claim(ctx, t); err != nil {
		return err
	}
	root, err := os.MkdirTemp(a.Scratch, "draft-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(root)) }()
	dir := filepath.Join(root, "state")
	if err = a.Objects.RestoreState(ctx, t.Point, dir); err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "dirs.json"))
	if err != nil {
		return err
	}
	var dirs []string
	if err = json.Unmarshal(raw, &dirs); err != nil {
		return err
	}
	if !slices.Equal(dirs, []string{stateDir}) {
		return errors.New("unexpected draft directories")
	}
	f, err := os.Open(filepath.Join(dir, "disk.img"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return install(ctx, t.Target, workerrecovery.Restore{Point: t.Point, Dirs: dirs, State: f})
}
