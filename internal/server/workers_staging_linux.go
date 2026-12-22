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

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/workerplacement"
	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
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
	// File is the pack's name beside the record.
	File string `json:"file"`
}

func (r packRecord) stage() *hostpb.CheckoutStage {
	return &hostpb.CheckoutStage{PackDigest: r.Digest, Commit: r.Commit, Branch: r.Branch, BaseBranch: r.BaseBranch}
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
// reserved.
func (p *checkoutPacks) stage(run string, generation int64, commit, branch, baseBranch string, write func(io.Writer) error) (*hostpb.CheckoutStage, error) {
	d, err := p.at(run, generation)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err = p.dropEarlier(filepath.Dir(d), generation); err != nil {
		return nil, err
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
	// A pack with no record was never answered: nothing names its digest.
	if err = os.RemoveAll(d); err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}
	if err = os.MkdirAll(d, 0o700); err != nil {
		return nil, fmt.Errorf("server: %w", err)
	}
	path, size, digest, err := sshd.SpoolPack(d, write)
	if err != nil {
		return nil, err
	}
	r = packRecord{Digest: digest, Size: size, Commit: commit, Branch: branch, BaseBranch: baseBranch, File: filepath.Base(path)}
	raw, err := json.Marshal(r)
	if err == nil {
		err = selfupdate.WriteFileAtomic(filepath.Join(d, packRecordFile), raw)
	}
	if err != nil {
		return nil, fmt.Errorf("server: keep the checkout of session %s generation %d: %w", run, generation, errors.Join(err, os.Remove(path)))
	}
	return r.stage(), nil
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

// specCheckouts is the checkout of the spec each session's create was
// last asked with, as the runtime sent it. A stage sends that very
// message, so the worker binds what it keeps to the checkout the create
// names.
type specCheckouts struct {
	mu   sync.Mutex
	held map[domain.RunID]specCheckout
}

type specCheckout struct {
	generation int64
	checkout   *hostpb.CheckoutStage
}

func (c *specCheckouts) keep(run domain.RunID, generation int64, checkout *hostpb.CheckoutStage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held[run] = specCheckout{generation: generation, checkout: proto.CloneOf(checkout)}
}

func (c *specCheckouts) of(run domain.RunID, generation int64) (*hostpb.CheckoutStage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if h, ok := c.held[run]; ok && h.generation == generation {
		return h.checkout, nil
	}
	return nil, fmt.Errorf("server: no create of session %s generation %d was asked for with a checkout since this server started", run, generation)
}

// first binds the checkout of the create r is of to the link of the
// worker r selected. The order is the one the controller's view assigns
// that worker now, and must be the one r was selected under. Its Check
// holds only while r is still the stored, open reservation of that
// generation: the same worker, order, create and spec.
func (s *workerSessions) first(run domain.RunID, r workerplacement.Reservation) (sshd.FirstCheckout, error) {
	none := sshd.FirstCheckout{}
	generation := r.Request.Generation
	if r.Request.Session != string(run) || r.Worker == "" || r.Request.CreateID == "" || r.Seq < 1 || r.Closed {
		return none, fmt.Errorf("the reservation is no open selection of a worker for session %s", run)
	}
	checkout, err := s.specs.of(run, generation)
	if err != nil {
		return none, err
	}
	open, size, err := s.packs.open(string(run), generation, checkout.GetPackDigest())
	if err != nil {
		return none, err
	}
	order, err := s.control.Assigned(s.scope, r.Worker)
	switch {
	case err != nil:
		return none, err
	case order.OrderRef != r.OrderRef || order.OrderSeq != uint64(r.Seq):
		return none, fmt.Errorf("worker %s is not assigned under the order generation %d of session %s was selected with", r.Worker, generation, run)
	}
	check := func(context.Context) error {
		now, ok, readErr := s.placer.Reservation(string(run), generation)
		switch {
		case readErr != nil:
			return readErr
		case !ok || now.Closed || now.Worker != r.Worker || now.OrderRef != r.OrderRef || now.Seq != r.Seq ||
			now.Request.CreateID != r.Request.CreateID || now.Spec != r.Spec:
			return fmt.Errorf("generation %d of session %s is no longer reserved on worker %s as it was staged for", generation, run, r.Worker)
		}
		return nil
	}
	return sshd.FirstCheckout{
		Links: s.control.Links, Scope: s.scope, Order: order, Run: run, Generation: generation, Create: r.Request.CreateID,
		Checkout: checkout, Pack: open, PackSize: size, Check: check,
	}, nil
}

// stage is workerlifecycle.Config.Stage.
func (s *workerSessions) stage(ctx context.Context, run domain.RunID, r workerplacement.Reservation) error {
	f, err := s.first(run, r)
	if err != nil {
		return err
	}
	return f.Send(ctx)
}

// unstage is workerlifecycle.Config.Unstage. The pack goes only once the
// worker answered that it holds nothing staged for the create.
func (s *workerSessions) unstage(ctx context.Context, run domain.RunID, r workerplacement.Reservation) error {
	f, err := s.first(run, r)
	if err != nil {
		return err
	}
	if err = f.Discard(ctx); err != nil {
		return err
	}
	return s.packs.drop(string(run), r.Request.Generation)
}

// releasedCreate is the ID of the create statement of the generation
// that src released, from released, the reservation this controller
// stored for exactly that generation. It is refused unless that create
// was answered as made, on the worker the release names, under a
// statement of this controller's own scope: nothing of the reservation
// the session is placing with now stands in for it.
func releasedCreate(released workerplacement.Reservation, ok bool, scope workerplacement.Scope, run domain.RunID, src store.WorkerReturn) (string, error) {
	statement, selected := released.Statement()
	switch {
	case !ok || !selected || released.Create.State != hostcall.StatusDone:
		return "", fmt.Errorf("no create is stored as made for generation %d of session %s, which its release names", src.Generation, run)
	case released.Operator != scope.Operator || statement.Cell != scope.Cell || statement.Team != scope.Team || statement.Controller != scope.Controller:
		return "", fmt.Errorf("the create of generation %d of session %s was not this controller's", src.Generation, run)
	case statement.Session != string(run) || statement.Generation != src.Generation || statement.Worker != src.Worker || statement.CreateID == "":
		return "", fmt.Errorf("the create stored for generation %d of session %s is not the one worker %s released", src.Generation, run, src.Worker)
	}
	return statement.CreateID, nil
}

// stageSaved is workerlifecycle.Config.StageSaved: the recovery reads
// what the confirmed release src stored, under the create statement of
// the generation that was released, and the worker r selected takes
// exactly that for the create r is of.
func (s *workerSessions) stageSaved(ctx context.Context, run domain.RunID, r workerplacement.Reservation, src store.WorkerReturn) error {
	f, err := s.first(run, r)
	if err != nil {
		return err
	}
	released, ok, err := s.placer.Reservation(string(run), src.Generation)
	if err != nil {
		return err
	}
	create, err := releasedCreate(released, ok, s.placing, run, src)
	if err != nil {
		return err
	}
	_, err = s.recovery.RestoreReleased(ctx, workerrecovery.Released{
		Source:     workerrecovery.Session{Team: s.placing.Team, Worker: src.Worker, Run: run, Generation: src.Generation},
		Controller: s.placing.Controller, Create: create,
		Operation: src.Operation, Wake: src.Wake,
		Worker: r.Worker, Generation: r.Request.Generation, Kept: s.kept,
	}, func(ctx context.Context, to workerrecovery.Target, disks workerrecovery.Restore) error {
		if to.Worker != r.Worker || to.Generation != r.Request.Generation || to.Source.Run != run {
			return fmt.Errorf("the saved disks are for generation %d of session %s on %s, not the create that is reserved", to.Generation, to.Source.Run, to.Worker)
		}
		return f.StageSaved(ctx, []string{s.state.Dir}, disks)
	})
	return err
}
