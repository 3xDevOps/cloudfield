package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

type stagedPublication struct {
	draftterminal.Publications
	pin             draft.Request
	pub             draft.Publication
	path, imagePath string
}

func (s stagedPublication) OpenImage(_ context.Context, pin draft.Request, selected draft.Result) (*os.File, error) {
	if pin != s.pin || selected.Digest != s.pub.Digest {
		return nil, errors.New("unexpected image")
	}
	return os.Open(s.imagePath)
}

func (s stagedPublication) Authorize(_ context.Context, _ *sql.Tx, r draft.Request) error {
	if r != s.pin {
		return errors.New("unexpected request")
	}
	return nil
}

func (s stagedPublication) Program(context.Context, *sql.Tx, draft.Request, draft.Result, *draft.Snapshot) (draft.Publication, string, error) {
	return s.pub, s.path, nil
}

func TestWorkerPublication(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	owner := draft.Owner{Cluster: "cluster", Team: "team", Member: "member"}
	db, err := sql.Open("sqlite", filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	objects, err := artifact.Open(filepath.Join(root, "objects"), owner.Team, [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	j, err := draftterminal.NewJournal(ctx, db, owner, objects, func(context.Context, *sql.Tx, draft.Request, draftterminal.Transfer) (int64, workerrecovery.Target, error) {
		return 0, workerrecovery.Target{}, errors.New("unexpected edit")
	})
	if err != nil {
		t.Fatal(err)
	}
	pin := draft.Request{Owner: owner, Version: 1, ControllerRevision: 1, MembershipRevision: 1, AuthorizationRevision: 1,
		Session: "run", Draft: "draft", Operation: "launch", Action: "pin", Scope: "launch", Expected: 1, ArgumentDigest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
	raw := strings.Repeat("b", 64)
	const program = "program"
	path := filepath.Join(root, "program")
	if err := os.WriteFile(path, []byte(program), 0400); err != nil {
		t.Fatal(err)
	}
	pub := draft.Publication{Session: pin.Session, Snapshot: draft.Snapshot{Total: 1, Seal: draft.Seal{Owner: owner, Version: 1, Draft: pin.Draft, Generation: 1, Digest: raw, Complete: true, Verified: true, RootMount: 1,
		Files: []draft.SealedFile{{Path: "item", Device: 1, Inode: 1, Links: 1, Mount: 1, Size: 1, Ranges: []draft.FileRange{{Kind: "data", End: 1}}}}}},
		Disk: vmimage.ProgramVersion{Version: 1, Team: owner.Team, Member: owner.Member, Generation: 1, Size: int64(len(program)), Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(program)))}}
	source := stagedPublication{pin: pin, pub: pub, path: path}
	selected := draftterminal.Launch{Pin: pin, Dir: filepath.Join(root, "pin")}
	p := WorkerPublication{Publisher: draftterminal.Publisher{Journal: j, Source: source}, Launch: selected, ImageDigest: raw}
	checked := 0
	p.Check = func(_ context.Context, out draft.Result) error {
		if out.Digest != raw {
			t.Fatal(out)
		}
		checked++
		return nil
	}
	held := pub.Disk.Digest
	w := WorkerSessions{Team: owner.Team, Environment: func(context.Context, string, string) (string, error) { return held, nil }}
	if err := w.PublishOnLaunch(func(context.Context, string, string) (WorkerPublication, error) { return p, nil }); err != nil {
		t.Fatal(err)
	}
	hosts := workerHosts{s: &workerSessions{environment: w.Environment}}
	// A missing publication never falls back to an empty image.
	var missing *WorkerPublicationError
	if _, err := hosts.Environment(ctx, "run", "image"); !errors.As(err, &missing) || missing.Result.Failure != "missing" {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO drafts VALUES(?,?,?,?,1,'',1,1,?)`, owner.Cluster, owner.Team, owner.Member, pin.Draft, raw); err != nil {
		t.Fatal(err)
	}
	p.Launch.Pin.Operation = "next"
	source.pin = p.Launch.Pin
	p.Publisher.Source = source
	for _, run := range []string{"other", "run"} {
		if digest, err := hosts.Environment(ctx, run, "image"); err == nil || digest != "" || checked != 0 {
			t.Fatal(digest, err, checked)
		}
	}
	held = raw
	if digest, err := hosts.Environment(ctx, "run", "image"); err != nil || digest != raw || checked != 1 {
		t.Fatal(digest, err, checked)
	}
}
