//go:build linux

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

const packRecordFile = "checkout.json"

// packRecord is what the controller keeps of the checkout it answered for
// one generation of a session: the pack it spooled and what names it. The
// record outlives its pack, so the generation's checkout is answered the
// same after the pack is gone.
type packRecord struct {
	Digest     string `json:"digest"`
	Size       int64  `json:"size"`
	Commit     string `json:"commit"`
	Branch     string `json:"branch"`
	BaseBranch string `json:"base_branch"`
	Origin     string `json:"origin,omitempty"`
	// File is the pack's name beside the record.
	File string `json:"file"`
	// Target, UID and GID are where the create's spec puts the checkout
	// in the VM and whose it is there, once a create named them.
	Target string `json:"target,omitempty"`
	UID    uint32 `json:"uid,omitempty"`
	GID    uint32 `json:"gid,omitempty"`
}

func (r packRecord) stage() *hostpb.CheckoutStage {
	return &hostpb.CheckoutStage{PackDigest: r.Digest, Commit: r.Commit, Branch: r.Branch, BaseBranch: r.BaseBranch, Origin: r.Origin}
}

// named is the checkout as the create's spec names it.
func (r packRecord) named() *hostpb.CheckoutStage {
	c := r.stage()
	c.Target, c.Uid, c.Gid = r.Target, r.UID, r.GID
	return c
}

// checkoutPacks keeps the pack of the base commit of each create's
// checkout under dir, one directory a generation of a session. A pack is
// written once: git packs of the same commit differ in their bytes, and a
// create names its pack by digest.
type checkoutPacks struct {
	dir string
	mu  sync.Mutex
}

func (p *checkoutPacks) at(run string, generation int64) (string, error) {
	if run == "" || run != filepath.Base(run) || strings.HasPrefix(run, ".") || generation < 1 {
		return "", fmt.Errorf("server: %q generation %d is no generation of a session", run, generation)
	}
	return filepath.Join(p.dir, run, strconv.FormatInt(generation, 10)), nil
}

func (p *checkoutPacks) read(d string) (packRecord, bool, error) {
	raw, err := os.ReadFile(filepath.Join(d, packRecordFile))
	if errors.Is(err, fs.ErrNotExist) {
		return packRecord{}, false, nil
	}
	if err != nil {
		return packRecord{}, false, fmt.Errorf("server: read a checkout's record: %w", err)
	}
	var r packRecord
	if err = json.Unmarshal(raw, &r); err != nil {
		return packRecord{}, false, fmt.Errorf("server: read a checkout's record: %w", err)
	}
	return r, true, nil
}

// stage answers the checkout of generation of run, of base commit on
// branch from baseBranch. The first answer spools the pack write gives
// and every later one is that answer again: a generation whose record
// names another commit or branch is refused. What earlier generations of
// run left is removed, since each of them was settled before this one was
// reserved. With no writer it only reads a reserved generation's answer.
func (p *checkoutPacks) stage(run string, generation int64, commit, branch, baseBranch string, write func(io.Writer) (string, error)) (*hostpb.CheckoutStage, error) {
	d, err := p.at(run, generation)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if write != nil {
		if err = p.dropEarlier(filepath.Dir(d), generation); err != nil {
			return nil, err
		}
	}
	r, ok, err := p.read(d)
	if err != nil {
		return nil, err
	}
	if ok {
		if r.Commit != commit || r.Branch != branch || r.BaseBranch != baseBranch {
			return nil, fmt.Errorf("server: generation %d of session %s was staged from %s on %s, not %s on %s", generation, run, r.Commit, r.Branch, commit, branch)
		}
		return r.stage(), nil
	}
	if write == nil {
		return nil, fmt.Errorf("server: no checkout kept for generation %d of session %s: %w", generation, run, workerplacement.ErrSuperseded)
	}
	// A pack with no record was never answered: nothing names its digest.
	if err = os.RemoveAll(d); err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}
	if err = os.MkdirAll(d, 0o700); err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}
	var origin string
	path, size, digest, err := sshd.SpoolPack(d, func(w io.Writer) error {
		var writeErr error
		origin, writeErr = write(w)
		return writeErr
	})
	if err != nil {
		return nil, err
	}
	r = packRecord{Digest: digest, Size: size, Commit: commit, Branch: branch, BaseBranch: baseBranch, Origin: origin, File: filepath.Base(path)}
	if err = p.write(d, r); err != nil {
		return nil, fmt.Errorf("server: keep the checkout of session %s generation %d: %w", run, generation, errors.Join(err, os.Remove(path)))
	}
	return r.stage(), nil
}

func (p *checkoutPacks) write(d string, r packRecord) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return selfupdate.WriteFileAtomic(filepath.Join(d, packRecordFile), raw)
}

// name keeps the checkout a create of generation of run names in its
// spec: the checkout stage answered for that generation, with its place
// in the VM and its owner. It is kept with the record, so a stage after a
// restart sends the same checkout, and a create that names another one
// under the same generation is refused.
func (p *checkoutPacks) name(run string, generation int64, checkout *hostpb.CheckoutStage) error {
	d, err := p.at(run, generation)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok, err := p.read(d)
	switch {
	case err != nil:
		return err
	case !ok || !filepath.IsAbs(checkout.GetTarget()) || !proto.Equal(r.stage(), &hostpb.CheckoutStage{
		PackDigest: checkout.GetPackDigest(), Commit: checkout.GetCommit(), Branch: checkout.GetBranch(), BaseBranch: checkout.GetBaseBranch(), Origin: checkout.GetOrigin(),
	}):
		return fmt.Errorf("server: the create of session %s generation %d names a checkout this server did not answer for it", run, generation)
	case r.Target == "":
		r.Target, r.UID, r.GID = checkout.GetTarget(), checkout.GetUid(), checkout.GetGid()
		return p.write(d, r)
	case !proto.Equal(r.named(), checkout):
		return fmt.Errorf("server: the create of session %s generation %d names another checkout than its first create did", run, generation)
	}
	return nil
}

// named is the checkout the create of generation of run names, once name
// kept it.
func (p *checkoutPacks) named(run string, generation int64) (*hostpb.CheckoutStage, error) {
	d, err := p.at(run, generation)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok, err := p.read(d)
	switch {
	case err != nil:
		return nil, err
	case !ok || r.Target == "":
		return nil, fmt.Errorf("server: no create of session %s generation %d was asked for with a checkout", run, generation)
	}
	return r.named(), nil
}

// forget removes everything kept for run up to generation: once a release
// of that generation is confirmed, no create of it is asked for again.
func (p *checkoutPacks) forget(run string, generation int64) error {
	d, err := p.at(run, generation)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dropEarlier(filepath.Dir(d), generation+1)
}

// dropEarlier removes what generations of the session at dir before
// generation left. Called with p.mu held.
func (p *checkoutPacks) dropEarlier(dir string, generation int64) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("server: %w", err)
	}
	for _, e := range entries {
		if n, parseErr := strconv.ParseInt(e.Name(), 10, 64); parseErr == nil && n < generation {
			if err = os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return fmt.Errorf("server: %w", err)
			}
		}
	}
	return nil
}

// open is what opens the pack that generation of run was answered with
// under digest, and its size. A pack that is gone is an error and never
// written anew.
func (p *checkoutPacks) open(run string, generation int64, digest string) (func() (io.ReadCloser, error), int64, error) {
	d, err := p.at(run, generation)
	if err != nil {
		return nil, 0, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok, err := p.read(d)
	switch {
	case err != nil:
		return nil, 0, err
	case !ok || r.Digest != digest || r.File == "" || r.File != filepath.Base(r.File):
		return nil, 0, fmt.Errorf("server: no pack of digest %q is kept for session %s generation %d", digest, run, generation)
	}
	path := filepath.Join(d, r.File)
	info, err := os.Stat(path)
	switch {
	case err != nil:
		return nil, 0, fmt.Errorf("server: the pack of session %s generation %d: %w", run, generation, err)
	case info.Size() != r.Size:
		return nil, 0, fmt.Errorf("server: the pack of session %s generation %d is %d bytes, not the %d it was kept with", run, generation, info.Size(), r.Size)
	}
	return func() (io.ReadCloser, error) { return os.Open(path) }, r.Size, nil
}

// drop removes the pack of generation of run and keeps its record: once
// its create is made, or what was staged for it is discarded.
func (p *checkoutPacks) drop(run string, generation int64) error {
	d, err := p.at(run, generation)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok, err := p.read(d)
	if err != nil || !ok || r.File == "" || r.File != filepath.Base(r.File) {
		return err
	}
	if err = os.Remove(filepath.Join(d, r.File)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("server: remove the pack of session %s generation %d: %w", run, generation, err)
	}
	return nil
}

// first binds the checkout of the create r is of to the link of the
// worker r selected: the checkout that create's spec names, with the pack
// kept for it. Nothing is staged on a worker that is not shown to run
// this server's build, whatever selected it. A discard makes nothing and
// asks for no build: what was staged while the builds were one is removed
// while they differ, under the same order and stored reservation.
func (s *workerSessions) first(ctx context.Context, run domain.RunID, r workerplacement.Reservation, discard bool) (sshd.FirstCheckout, error) {
	none := sshd.FirstCheckout{}
	if !discard {
		if err := s.eligible(ctx, r.Worker); err != nil {
			return none, err
		}
	}
	order, check, err := s.stageBinding(run, r, discard)
	if err != nil {
		return none, err
	}
	generation := r.Request.Generation
	checkout, err := s.packs.named(string(run), generation)
	if err != nil {
		return none, err
	}
	f := sshd.FirstCheckout{
		Links: s.control.Links, Scope: s.scope, Order: order, Run: run, Generation: generation, Create: r.Request.CreateID,
		Checkout: checkout, Check: check, Blocks: s.joined,
	}
	if !discard {
		f.Pack, f.PackSize, err = s.packs.open(string(run), generation, checkout.GetPackDigest())
		if err != nil {
			return none, err
		}
	}
	return f, nil
}

// stage is workerlifecycle.Config.Stage.
func (s *workerSessions) stage(ctx context.Context, run domain.RunID, r workerplacement.Reservation) error {
	f, err := s.first(ctx, run, r, false)
	if err != nil {
		return err
	}
	return f.Send(ctx)
}

// unstage is workerlifecycle.Config.Unstage. The pack goes only once the
// worker answered that it holds nothing staged for the create.
func (s *workerSessions) unstage(ctx context.Context, run domain.RunID, r workerplacement.Reservation) error {
	if r.Closed && r.Create.State == "" && r.Request.Session == string(run) {
		// A checkout is named before staging. A missing record proves nothing.
		if unnamed, err := s.unnamedCheckout(string(run), r.Request.Generation); err != nil || unnamed {
			return err
		}
	}
	f, err := s.first(ctx, run, r, true)
	if err != nil {
		return err
	}
	if err = f.Discard(ctx); err != nil {
		return err
	}
	return s.packs.drop(string(run), r.Request.Generation)
}

// madeCreate is the ID of the create statement of generation of run on
// worker, from made, the reservation this controller stored for exactly
// that generation. It is refused unless that create was answered as
// made, on that worker, under a statement of this controller's own
// operator, cell, team and key: nothing of another generation's
// reservation stands in for it.
func madeCreate(made workerplacement.Reservation, ok bool, scope workerplacement.Scope, run domain.RunID, generation int64, worker string) (string, error) {
	statement, selected := made.Statement()
	switch {
	case !ok || !selected || made.Create.State != hostcall.StatusDone:
		return "", fmt.Errorf("no create is stored as made for generation %d of session %s", generation, run)
	case made.Operator != scope.Operator || statement.Cell != scope.Cell || statement.Team != scope.Team || statement.Controller != scope.Controller:
		return "", fmt.Errorf("the create of generation %d of session %s was not this controller's", generation, run)
	case statement.Session != string(run) || statement.Generation != generation || statement.Worker != worker || statement.CreateID == "":
		return "", fmt.Errorf("the create stored for generation %d of session %s is not one made on worker %s", generation, run, worker)
	}
	return statement.CreateID, nil
}

// joinedStageTimeout bounds the way of a session's saved disks to a joined
// machine. A link that ends stops it sooner.
const joinedStageTimeout = time.Hour

// stageSaved is workerlifecycle.Config.StageSaved: the recovery reads
// what the confirmed release src stored, under the create statement of
// the generation that was released, and the worker r selected takes
// exactly that for the create r is of.
func (s *workerSessions) stageSaved(ctx context.Context, run domain.RunID, r workerplacement.Reservation, src store.WorkerReturn) error {
	if s.joined {
		// A team's own machine may be behind a slow line.
		defer runtime.Untimed(ctx)()
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, joinedStageTimeout)
		defer cancel()
	}
	f, err := s.first(ctx, run, r, false)
	if err != nil {
		return err
	}
	released, ok, err := s.placer.Reservation(string(run), src.Generation)
	// A confirmed release of a sandbox the team's controller made at an
	// earlier epoch is read as that controller stored it: madeCreate
	// refuses one of another key.
	if errors.Is(err, workerplacement.ErrSuperseded) {
		released, ok, err = s.placer.Superseded(string(run), src.Generation)
	}
	if err != nil {
		return err
	}
	create, err := madeCreate(released, ok, s.placing, run, src.Generation, src.Worker)
	if err != nil {
		return err
	}
	_, err = s.recovery.RestoreReleased(ctx, workerrecovery.Released{
		Source:     workerrecovery.Session{Team: s.placing.Team, Worker: src.Worker, Run: run, Generation: src.Generation},
		Controller: s.placing.Controller, Create: create,
		Operation: src.Operation, Wake: src.Wake,
		Worker: r.Worker, Generation: r.Request.Generation, Kept: s.kept, Blocks: s.joined,
	}, func(ctx context.Context, to workerrecovery.Target, disks workerrecovery.Restore) error {
		if to.Worker != r.Worker || to.Generation != r.Request.Generation || to.Source.Run != run {
			return fmt.Errorf("the saved disks are for generation %d of session %s on %s, not the create that is reserved", to.Generation, to.Source.Run, to.Worker)
		}
		return f.StageSaved(ctx, []string{s.state.Dir}, disks)
	})
	return err
}
