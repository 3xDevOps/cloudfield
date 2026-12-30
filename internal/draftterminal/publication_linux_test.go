package draftterminal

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
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

type publishedPrograms struct {
	fixture
	root        string
	open        int
	finish, pin draft.Request
	point       Transfer
	images      map[int64]draft.Publication
}

func (p *publishedPrograms) Authorize(_ context.Context, _ *sql.Tx, r draft.Request) error {
	if r != p.finish && r != p.pin {
		return errMismatch
	}
	return nil
}

func (p *publishedPrograms) Open(_ context.Context, t Transfer, r draft.Request) (*os.File, error) {
	if t != p.point || r != p.finish {
		return nil, errMismatch
	}
	p.open++
	return os.Open(p.root)
}

func (p *publishedPrograms) Seal(_ context.Context, _ *sql.Tx, t Transfer, r draft.Request) (draft.Seal, error) {
	if t != p.point || r != p.finish {
		return draft.Seal{}, errMismatch
	}
	s := p.images[r.Expected].Seal
	s.Files = nil
	return s, nil
}

func (p *publishedPrograms) Program(_ context.Context, _ *sql.Tx, r draft.Request, pin draft.Result, measured *draft.Snapshot) (draft.Publication, string, error) {
	pub := p.images[pin.Generation]
	if measured != nil {
		pub.Snapshot = *measured
	}
	pub.Session = r.Session
	return pub, filepath.Join(p.root, pub.Disk.Digest), nil
}

func TestPublicationLaunch(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	owner := draft.Owner{Cluster: "cluster", Team: "team", Member: "member"}
	db, err := sql.Open("sqlite", filepath.Join(root, "publication.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.Exec(`CREATE TABLE edits(cluster,team,member,draft,operation PRIMARY KEY,generation,session);
 CREATE TABLE receipts(operation PRIMARY KEY,status)`); err != nil {
		t.Fatal(err)
	}
	objects, err := artifact.Open(filepath.Join(root, "objects"), owner.Team, [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	route := workerrecovery.Target{Source: workerrecovery.Session{Team: owner.Team, Run: "terminal", Worker: "worker", Generation: 7}}
	seq := int64(1)
	j, err := NewJournal(ctx, db, owner, objects, func(context.Context, *sql.Tx, draft.Request, Transfer) (int64, workerrecovery.Target, error) {
		return seq, route, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	adapter := Adapter{Owner: owner, Objects: objects, Journal: j}
	f := &publishedPrograms{root: root, images: map[int64]draft.Publication{}}
	edits, err := draft.New(ctx, db, &f.fixture)
	if err != nil {
		t.Fatal(err)
	}
	p := Publisher{Journal: j, Source: f, Complete: func(ctx context.Context, tx *sql.Tx, s *draft.Store, r draft.Request) (draft.Result, error) {
		out, applyErr := s.ApplyTx(ctx, tx, r)
		if applyErr == nil {
			_, applyErr = tx.ExecContext(ctx, "INSERT INTO receipts VALUES(?,?)", r.Operation, out.Status)
		}
		return out, applyErr
	}}
	const limit = 32_000_000_000
	edit := func(g, size int64, clean bool) Launch {
		t.Helper()
		name := fmt.Sprint(g)
		r := draft.Request{Owner: owner, Version: 1, ControllerRevision: 1, MembershipRevision: 1, AuthorizationRevision: 1,
			Session: "terminal", Draft: "draft", Operation: "edit" + name, Action: "edit", Scope: "edit", ArgumentDigest: strings.Repeat("e", 64),
			Expected: g - 1, Expires: time.Now().Add(time.Hour).Unix()}
		if out, editErr := edits.Apply(ctx, r); editErr != nil || out.Status != "editing" {
			t.Fatal(out, editErr)
		}
		e := Edit{owner, r.Draft, r.Operation, g}
		x := Transfer{Version: 1, Edit: e, Target: route, Point: artifact.Point{Capture: artifact.Capture{Run: route.Source.Run, Generation: route.Source.Generation, At: time.Now().UTC(), Clean: clean}, Disk: sha256.Sum256([]byte(name)), Size: int64(len(name))}}
		f.point, err = adapter.Retain(ctx, x, strings.NewReader(name))
		if err != nil {
			t.Fatal(err)
		}
		r.Operation, r.Action, r.Expected, r.ArgumentDigest = "finish"+name, "finish", g, strings.Repeat("a", 64)
		f.finish = r
		r.Session, r.Operation, r.Action, r.Scope, r.ArgumentDigest = "session"+name, "pin"+name, "pin", "launch", strings.Repeat("b", 64)
		f.pin = r
		disk := vmimage.ProgramVersion{Version: 1, Team: owner.Team, Member: owner.Member, Generation: uint64(g), Size: int64(len(name)), Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(name)))}
		if writeErr := os.WriteFile(filepath.Join(root, disk.Digest), []byte(name), 0400); writeErr != nil {
			t.Fatal(writeErr)
		}
		s := draft.Seal{Owner: owner, Version: 1, Draft: e.Draft, Generation: g, Digest: fmt.Sprintf("%064x", g), Complete: true, Verified: true, RootMount: 1,
			Files: []draft.SealedFile{{Path: "item", Device: 1, Inode: 1, Links: 1, Mount: 1, Size: size, Ranges: []draft.FileRange{{Kind: "data", End: size}}}}}
		f.images[g] = draft.Publication{Snapshot: draft.Snapshot{Seal: s, Total: size}, Disk: disk}
		return Launch{Edit: e, Finish: f.finish, Pin: f.pin, Dir: filepath.Join(root, r.Session)}
	}
	first := edit(1, limit, true)
	good := f.images[1]
	collect := func(*os.File) (draft.Inventory, error) {
		image, ok := f.images[f.finish.Expected]
		if !ok {
			return draft.Inventory{}, errMismatch
		}
		return draft.Inventory{RootMount: 1, Files: image.Files}, nil
	}
	rollback := func(walk func(*os.File) (draft.Inventory, error), image string) {
		t.Helper()
		if _, d, pinErr := p.pin(ctx, first, image, walk); pinErr == nil || d.Path != "" {
			t.Fatal(d, pinErr)
		}
		var published, receipts int64
		if queryErr := db.QueryRow("SELECT published,(SELECT COUNT(*) FROM receipts) FROM drafts").Scan(&published, &receipts); queryErr != nil || published != 0 || receipts != 0 {
			t.Fatal(published, receipts, queryErr)
		}
	}
	first.Finish.AuthorizationRevision++
	rollback(collect, good.Digest)
	if f.open != 0 {
		t.Fatal("unexpected worker read")
	}
	first.Finish = f.finish
	// A writable tree cannot complete the install.
	rollback(draft.CollectInventory, good.Digest)
	rollback(func(root *os.File) (draft.Inventory, error) { seq++; return collect(root) }, good.Digest)
	seq = 1
	rollback(collect, strings.Repeat("f", 64))
	bad := good
	bad.Disk.Member = "other"
	f.images[1] = bad
	rollback(collect, good.Digest)
	f.images[1] = good
	out, d, err := p.pin(ctx, first, good.Digest, collect)
	if err != nil || out.Status != "pinned" || out.Total != limit || d.Path == "" {
		t.Fatal(out, d, err)
	}
	second := edit(2, limit+1, true)
	over := f.images[2]
	out, d, err = p.pin(ctx, second, over.Digest, collect)
	if err != nil || out.Failure != "oversize" || out.Total != limit+1 || d.Path != "" {
		t.Fatal(out, d, err)
	}
	if retry, _, retryErr := p.Pin(ctx, second, over.Digest); retryErr != nil || !retry.Replayed || retry.Failure != "oversize" || retry.Total != out.Total {
		t.Fatal(retry, retryErr)
	}
	if point, latestErr := j.Latest(ctx, second.Edit); latestErr != nil || point != f.point {
		t.Fatal(latestErr)
	}
	third := edit(3, 100, true)
	// Let a second call complete while this one is measuring.
	overlap := func(root *os.File) (draft.Inventory, error) {
		if winner, _, winnerErr := p.pin(ctx, third, f.images[3].Digest, collect); winnerErr != nil || winner.Status != "pinned" || winner.Replayed {
			t.Fatal(winner, winnerErr)
		}
		return collect(root)
	}
	if replayed, _, replayErr := p.pin(ctx, third, f.images[3].Digest, overlap); replayErr != nil || replayed.Status != "pinned" || !replayed.Replayed {
		t.Fatal(replayed, replayErr)
	}
	opened := f.open
	f.pin = first.Pin
	first.Finish = draft.Request{}
	if removeErr := os.Remove(filepath.Join(root, good.Disk.Digest)); removeErr != nil {
		t.Fatal(removeErr)
	}
	out, d, err = p.Pin(ctx, first, good.Digest)
	if err != nil || !out.Replayed || out.Generation != 1 || f.open != opened {
		t.Fatal(out, err)
	}
	if data, readErr := os.ReadFile(d.Path); readErr != nil || string(data) != "1" {
		t.Fatal(readErr)
	}
	f.pin.MembershipRevision++
	if _, _, accessErr := p.Pin(ctx, first, good.Digest); !errors.Is(accessErr, errMismatch) {
		t.Fatal(accessErr)
	}
	partial := edit(4, 100, false)
	opened = f.open
	if _, disk, pinErr := p.pin(ctx, partial, f.images[4].Digest, collect); !errors.Is(pinErr, errMismatch) || f.open != opened || disk.Path != "" {
		t.Fatal("unexpected publication of an unclean capture", pinErr)
	}
}
