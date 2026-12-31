package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// NativeLaunch is the writable conversation share of the admitted create.
type NativeLaunch struct {
	Harness, Guest, Source, CWD, CreateID string
	Image                                 artifact.Digest
	UID, GID                              int
}

type nativeLaunches interface {
	NativeLaunch(domain.RunID, string, int64) (NativeLaunch, error)
}

func (s *Scheduler) nativeHistory(run *domain.Run) (io.ReadSeekCloser, artifact.Digest, error) {
	var zero artifact.Digest
	f, err := os.OpenFile(s.cfg.PTY.ItemLogPath(run.ID), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) && !run.ACP {
		return nil, zero, nil
	}
	if err != nil {
		return nil, zero, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, zero, errors.Join(store.ErrConflict, err, f.Close())
	}
	digest, err := acphost.SealedHistoryDigest(f)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		return nil, zero, errors.Join(err, f.Close())
	}
	return f, digest, nil
}

func (s *Scheduler) nativeHome(run *domain.Run, launch NativeLaunch) (*os.Root, artifact.Digest, error) {
	var zero artifact.Digest
	if s.cfg.Homes == nil || launch.Harness != run.Harness || launch.Guest == "" || launch.CWD == "" || launch.Image == zero {
		return nil, zero, store.ErrConflict
	}
	base, rel := s.cfg.Homes.Root(), string(run.HomeMember())
	switch {
	case run.Harness == "codex" && run.AccountLogin.Added():
		if s.cfg.Logins == nil {
			return nil, zero, store.ErrConflict
		}
		home, err := s.cfg.Logins.Path(run.AccountMember(), run.Harness, run.AccountLogin)
		if err != nil {
			return nil, zero, err
		}
		base, rel = filepath.Dir(home), filepath.Base(home)
	case launch.Source == filepath.Join(s.scratchRoot(), string(run.ID), "home"):
		base, rel = s.scratchRoot(), filepath.Join(string(run.ID), "home")
	}
	if filepath.Join(base, rel) != launch.Source {
		return nil, zero, store.ErrConflict
	}
	parent, err := os.OpenRoot(base)
	if err != nil {
		return nil, zero, err
	}
	defer func() { _ = parent.Close() }()
	home, err := rootfs.OpenRoot(parent, rel)
	account := run.Account()
	// A personal Claude session keeps the same conversation home when
	// its owner switches the paying login while the guest is released.
	if run.Harness == "claude" && account.Member == run.MemberID && run.HomeMember() == run.MemberID {
		account = account.Default()
	}
	raw, _ := json.Marshal([]string{string(run.HomeMember()), account.String(), launch.Guest, rel})
	return home, sha256.Sum256(raw), err
}

func (s *Scheduler) nativeProfiles(run domain.RunID) (native.Profiles, error) {
	root, err := s.openNativeRoot(run)
	if err != nil {
		return native.Profiles{}, err
	}
	defer func() { _ = root.Close() }()
	name := string(run)
	if err = root.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return native.Profiles{}, err
	}
	info, err := root.Lstat(name)
	if err != nil || !info.IsDir() {
		return native.Profiles{}, errors.Join(store.ErrConflict, err)
	}
	if err = fsyncDir(s.cfg.NativeDir); err != nil {
		return native.Profiles{}, err
	}
	return native.Profiles{Dir: filepath.Join(s.cfg.NativeDir, name)}, nil
}

// ReleaseStopped holds the session through each save and database write.
// Reread the selection even after a failed write, whose commit is uncertain.
func (w workerCapture) pruneNative(ctx context.Context, db *store.DB) error {
	if w.s.cfg.NativeDir == "" {
		return nil
	}
	run := w.intent.Run
	current, _, err := db.NativeSelection(ctx, run)
	if err != nil {
		return err
	}
	root, err := w.s.openNativeRoot(run)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	dir, err := rootfs.OpenRoot(root, string(run))
	if errors.Is(err, os.ErrNotExist) && current == nil {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() {
			continue
		}
		var pin artifact.Digest
		if pin.UnmarshalText([]byte(name)) == nil {
			if current != nil && (pin == current.Pin || pin == current.Previous) {
				continue
			}
		} else if !strings.HasPrefix(name, ".profile-") && !strings.HasPrefix(name, ".sqlite-") && !strings.HasPrefix(name, ".resume-") && !strings.HasPrefix(name, ".read-") {
			continue
		}
		if err = dir.RemoveAll(name); err != nil {
			return err
		}
	}
	return nil
}

func (s *Scheduler) withNative(ctx context.Context, db *store.DB, run *domain.Run, i store.WorkerCaptureIntent, point artifact.Point, ref *native.Ref, previous *native.Ref, resume bool) error {
	source, ok := s.cfg.WorkerSessions.(nativeLaunches)
	if !ok || s.cfg.PTY == nil || !run.Mode.Interactive() || run.ACP != (run.Mode == domain.LaunchACP) {
		return store.ErrConflict
	}
	p, ok := harness.Lookup(run.Harness)
	if !ok || p.ConversationID == nil || !p.ConversationID.MatchString(run.HarnessSessionID) {
		return store.ErrConflict
	}
	if taken, err := db.AgentSessionRecordedElsewhere(ctx, run.ID, run.HarnessSessionID); err != nil || taken {
		return errors.Join(store.ErrConflict, err)
	}
	s.mu.Lock()
	e := s.runs[run.ID]
	changed := e != nil && e.agentSessionID != "" && e.agentSessionID != run.HarnessSessionID
	s.mu.Unlock()
	if changed {
		return store.ErrConflict
	}
	launch, err := source.NativeLaunch(run.ID, run.Machine, run.VMGeneration)
	if err != nil {
		return err
	}
	home, profile, err := s.nativeHome(run, launch)
	if err != nil {
		return err
	}
	defer func() { _ = home.Close() }()
	log, history, err := s.nativeHistory(run)
	if err != nil {
		return err
	}
	if log != nil {
		defer func() { _ = log.Close() }()
	}
	scope := native.Scope{Profile: profile, Run: run.ID, Team: i.Team, Worker: i.Worker, ControllerRevision: i.Epoch, Generation: i.Generation, Wake: i.Wake, Image: launch.Image,
		Adapter: run.Harness, Mode: string(run.Mode), NativeID: run.HarnessSessionID, CWD: launch.CWD, ACPHistory: history}
	switch run.Harness {
	case "pi":
		scope.Schema = 3
	case "claude":
		scope.Schema = 1
	case "codex":
		if s.cfg.NativeVM == nil {
			return errors.New("scheduler: no stopped Codex state reader")
		}
		scope.Schema, scope.CodexVM, scope.CodexHome = 5, true, launch.Guest
	default:
		return store.ErrConflict
	}
	if resume {
		scope.Attempt = ref.Scope.Attempt
	} else {
		pause, state, pauseErr := db.WorkerCallStatus(ctx, run.ID, i.Generation)
		if pauseErr != nil {
			return pauseErr
		}
		if launch.CreateID != i.CreateID || pause.Op != "pause" || state != store.HostOpDone || pause.ID == "" || pause.Seq <= 0 {
			return store.ErrConflict
		}
		scope.Attempt = pause.Seq
	}
	if point.Manifest == (artifact.Digest{}) {
		ref.Scope = scope
	} else if ref.Scope != scope {
		return store.ErrConflict
	}
	profiles, err := s.nativeProfiles(run.ID)
	if err != nil {
		return err
	}
	if previous != nil {
		if err = profiles.Verify(ctx, *previous); err != nil {
			return err
		}
		ref.Previous = previous.Pin
	}
	if scope.CodexVM && point.Manifest == (artifact.Digest{}) {
		return nil
	}
	use := func(vm *os.Root) error {
		src := native.Profile{Home: home, VM: vm}
		if resume {
			return profiles.Resume(ctx, src, *ref, log, launch.UID, launch.GID)
		}
		if ref.Pin != (artifact.Digest{}) {
			return profiles.Check(ctx, src, *ref, log)
		}
		saved, saveErr := profiles.Save(ctx, src, scope, ref.Previous, log)
		if saveErr == nil {
			*ref = saved
		}
		return saveErr
	}
	if !scope.CodexVM {
		return use(nil)
	}
	if !point.Clean {
		return store.ErrConflict
	}
	var checked bool
	var checkErr error
	err = s.cfg.NativeVM(ctx, i, point, func(vm *os.Root) error {
		if checked || vm == nil {
			checkErr = store.ErrConflict
		} else {
			checked = true
			checkErr = use(vm)
		}
		return checkErr
	})
	if err != nil || checkErr != nil {
		return errors.Join(err, checkErr)
	}
	if !checked {
		return store.ErrConflict
	}
	return nil
}

func (s *Scheduler) captureNative(ctx context.Context, db *store.DB, run *domain.Run, i store.WorkerCaptureIntent, point artifact.Point, digest artifact.Digest) (*native.Ref, error) {
	if s.cfg.NativeDir == "" {
		return nil, nil
	}
	var ref native.Ref
	var previous *native.Ref
	var err error
	if point.Manifest == (artifact.Digest{}) {
		_, previous, err = db.NativeSelection(ctx, run.ID)
	} else {
		ref, previous, err = db.WorkerNativePair(ctx, i, digest)
	}
	if err != nil {
		return nil, err
	}
	if err := s.withNative(ctx, db, run, i, point, &ref, previous, false); err != nil {
		return nil, err
	}
	return &ref, nil
}

// CheckWorkerNative rechecks the decision and the live controller files
// on both sides of the independent copy confirmation.
func (s *Scheduler) CheckWorkerNative(ctx context.Context, i store.WorkerCaptureIntent, point artifact.Point, digest artifact.Digest) error {
	db := s.cfg.StatePoints.(*store.DB)
	run, err := db.GetRun(ctx, i.Run)
	if err != nil {
		return err
	}
	if run.Machine != i.Worker || run.VMGeneration != i.Generation || digest == (artifact.Digest{}) {
		return store.ErrConflict
	}
	_, err = s.captureNative(ctx, db, run, i, point, digest)
	return err
}

// ResumeWorkerNative checks a confirmed release against the new route
// under the lifecycle's hold before the first boot is sent.
func (s *Scheduler) ResumeWorkerNative(ctx context.Context, id domain.RunID, worker string, generation int64) error {
	db := s.cfg.StatePoints.(*store.DB)
	src, err := db.WorkerReturnOf(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if src.Operation != fmt.Sprintf("stopped-%s-%d-%d", id, src.Generation, src.Wake) {
		return nil
	}
	i, ref, point, err := db.ReturningNative(ctx, id, src)
	if err != nil {
		return err
	}
	run, err := db.GetRun(ctx, id)
	if err != nil {
		return err
	}
	if run.Machine != worker || run.VMGeneration != generation || generation <= src.Generation {
		return store.ErrConflict
	}
	if err = s.cfg.StateObjects.CheckState(ctx, point); err != nil {
		return err
	}
	return s.withNative(ctx, db, run, i, point, &ref, nil, true)
}
