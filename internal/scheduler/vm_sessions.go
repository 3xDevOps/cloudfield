package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// vmSessionRuntime runs each session in its own VM (runtime/vm), whose file
// service serves every host file it mounts as the session user's.
type vmSessionRuntime interface{ SessionVMs() }

// programBuilder builds the disks session VMs load agent programs from.
type programBuilder interface{ BuildPrograms([]runtime.Program) }

func (s *Scheduler) sessionVMs() bool {
	_, ok := s.cfg.Runtime.(vmSessionRuntime)
	return ok
}

// PinnedLogin reports whether a VM's unmarked mount m is one a plan made now
// marks with pinned: a regular file mounted from a member's home under homes,
// which the plans mount only for logins, or an added login's credentials
// under logins, not the account config copy beside them.
func PinnedLogin(homes, logins string) func(runtime.Mount) bool {
	return func(m runtime.Mount) bool {
		member := filepath.Dir(m.HostPath) == homes
		added := strings.HasPrefix(m.HostPath, logins+string(filepath.Separator)) && m.Subpath == memberhome.LoginCredentials
		if m.Kind != "" || m.Subpath == "" || !member && !added {
			return false
		}
		root, err := os.OpenRoot(m.HostPath)
		if err != nil {
			return false
		}
		defer func() { _ = root.Close() }()
		info, err := root.Lstat(m.Subpath)
		return err == nil && info.Mode().IsRegular()
	}
}

// layoutRuntime keeps, for a sandbox it made on another machine, the sum
// of what of its spec must stay the same in a sandbox that replaces it
// (vm.Runtime.Layout), and answers false for any other sandbox.
type layoutRuntime interface {
	Layout(runtime.ID) (string, bool)
}

// WorkerPlacements is a WorkerSessions that also reads where a session on
// workers is, and changes nothing by it.
type WorkerPlacements interface {
	// Placed is the worker that holds run's sandbox and the generation it
	// is of. worker is "" for a session on workers that none holds now,
	// and err is set for a session that is not on workers.
	Placed(ctx context.Context, run domain.RunID) (worker string, generation int64, err error)
}

// PrepareWorkerReplacement builds the sandbox that would replace, at
// generation, the one session id has on a worker at the generation
// source, and gives it to hand with the layout the session's record keeps
// of the sandbox it has. It sends it nowhere and keeps nothing of it.
// Only an Enhanced Codex session of one repository that a worker holds
// now, at exactly source, is prepared, for a generation after it: which
// later one is its caller's to justify, since an earlier attempt's
// generation may have been given up. It reads the session's row and its
// own record alone: no row is written,
// nothing is held, reserved, reopened or provisioned, and the sandbox it
// has, its record and its coordination socket stay as they are. A session
// whose record keeps no layout is refused.
func (s *Scheduler) PrepareWorkerReplacement(ctx context.Context, id domain.RunID, source, generation int64, hand func(ctx context.Context, spec runtime.Spec, layout string) error) error {
	placements, ok := s.cfg.WorkerSessions.(WorkerPlacements)
	if !ok {
		return errors.New("scheduler: this server replaces no sandbox on a worker")
	}
	worker, placed, err := placements.Placed(ctx, id)
	switch {
	case err != nil:
		return fmt.Errorf("prepare a sandbox in place of session %s's: %w", id, err)
	case worker == "":
		return fmt.Errorf("prepare a sandbox in place of session %s's: no worker holds one now", id)
	case placed != source:
		return fmt.Errorf("prepare a sandbox in place of session %s's: its sandbox is of generation %d, not the generation %d it is replaced from", id, placed, source)
	case generation <= source:
		return fmt.Errorf("prepare a sandbox in place of session %s's: its sandbox is of generation %d, and %d is not after it", id, source, generation)
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	if run.Spare || !run.ACP || run.Mode != domain.LaunchACP || run.Harness != "codex" || len(run.Extras) > 0 {
		return fmt.Errorf("prepare a sandbox in place of session %s's: only an Enhanced Codex session of one repository is replaced", id)
	}
	sc, err := s.readSidecar(id)
	switch {
	case err != nil:
		return fmt.Errorf("prepare a sandbox in place of session %s's: %w", id, err)
	case sc.WorkerLayout == "":
		return fmt.Errorf("prepare a sandbox in place of session %s's: its record keeps no layout of the sandbox it has", id)
	case sc.BridgePath == "" || sc.CoordDir == "":
		return fmt.Errorf("prepare a sandbox in place of session %s's: its record names no coordination assets", id)
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, run.WorkspaceID)
	if err != nil {
		return err
	}
	home, err := s.cfg.Store.GetMember(ctx, run.HomeMember())
	if err != nil {
		return err
	}
	profile, _, err := s.launchProfile(ctx, home.ID, run.AccountMember(), run.Harness)
	if err != nil {
		return err
	}
	plan, err := s.BuildEnvironmentPlan(ctx, run, ws, home, profile, EnvironmentPurposeRun)
	if err != nil {
		return err
	}
	// The assets the session's record names, which its start provisioned:
	// they are read, and no socket is bound again.
	mounts := sessionCoordinationMounts(sc.BridgePath, sc.CoordDir, run, cliMounts(sc.BridgePath), nil, s.sessionVMs())
	if err = checkCoordinationMounts(mounts); err != nil {
		return err
	}
	var native harness.NativeLaunch
	seam := s.coordinationSeam()
	launch, err := newCoordinationLaunch(seam != nil && seam.enabled, s.createdDir(), run, profile, native, "", false)
	if err != nil {
		return err
	}
	argv, err := joinCoordination(plan, nil, mounts, launch.args, launch.env, native, false, false)
	if err != nil {
		return err
	}
	if run.ParentRunID != "" {
		plan.Env[coordtransport.SubsessionEnv] = "1"
	}
	limits, err := s.runLimits(ctx, run)
	if err != nil {
		return err
	}
	spec := s.sandboxSpec(run, home, argv, plan, limits, bootNotice{})
	spec.Env = sessionEnv(spec.Env)
	if err = hand(ctx, spec, sc.WorkerLayout); err != nil {
		return fmt.Errorf("prepare a sandbox in place of session %s's: %w", id, err)
	}
	return nil
}

// elsewhere reports whether r's VM is on another machine. This server's
// runtime and disks say nothing about such a session, so recovery and the
// sweeps leave its row, sidecar and checkout as they are.
func elsewhere(r *domain.Run) bool { return r.Machine != "" }

// heldElsewhere reports whether another machine holds a VM of r. One that
// was released from its machine is elsewhere and held nowhere.
func heldElsewhere(r *domain.Run) bool { return elsewhere(r) && r.Machine != store.WorkersNone }

// WorkerSessions is the sessions whose sandboxes workers make, and never
// this server.
type WorkerSessions interface {
	// Session is the machine run's row names when run is a session on
	// workers. A session that never had a sandbox and is theirs to take
	// is made one first. It is "" for every other session, whose row is
	// left as it is. After an error no sandbox is started anywhere.
	Session(ctx context.Context, run *domain.Run) (machine string, err error)
}

// vmDatabasesDirName holds, in the scheduler's state directory, a directory
// per session for the disk with its own copy of each agent database
// directory. No container can write there: a disk path a guest could plant
// a symlink in would let the VM monitor, which runs as root, open any host
// file.
const vmDatabasesDirName = "vm-databases"

// stateDirsFile, beside a session's state disk, lists the directories the
// disk holds: the directory at index i is the disk's directory named i. An
// entry never moves or goes, so the disk keeps each agent directory's data
// whatever a later profile lists. One with machineStatePrefix is the
// directory named i inside the disk's machineStateDir.
const stateDirsFile = "dirs.json"

func (s *Scheduler) vmDatabasesRoot() string {
	return filepath.Join(s.cfg.StateDir, vmDatabasesDirName)
}

// vmStateDir is the directory of run's state disk: one for its carried
// starts and another for its ordinary starts, so neither start mounts the
// other's.
func (s *Scheduler) vmStateDir(run domain.RunID, carried bool) string {
	name := string(run)
	if carried {
		name += carriedScratchSuffix
	}
	return filepath.Join(s.vmDatabasesRoot(), name)
}

// removeVMDatabases removes both of run's state disks.
func (s *Scheduler) removeVMDatabases(run domain.RunID) error {
	for _, carried := range []bool{false, true} {
		if err := os.RemoveAll(s.vmStateDir(run, carried)); err != nil {
			return fmt.Errorf("scheduler: remove the session's agent database disk: %w", err)
		}
	}
	return nil
}

func readStateDirs(dir string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(dir, stateDirsFile))
	if err != nil {
		return nil, fmt.Errorf("scheduler: read the state disk's directory list: %w", err)
	}
	var dirs []string
	if err = json.Unmarshal(data, &dirs); err != nil {
		return nil, fmt.Errorf("scheduler: read the state disk's directory list in %s: %w", dir, err)
	}
	return dirs, nil
}

func writeStateDirs(dir string, dirs []string) error {
	data, _ := json.Marshal(dirs)
	root, err := os.OpenRoot(dir)
	if err == nil {
		err = writeFileAtomic(root, stateDirsFile, data)
		_ = root.Close()
	}
	if err != nil {
		return fmt.Errorf("scheduler: write the state disk's directory list in %s: %w", dir, err)
	}
	return nil
}

// recordStateDiskDirs writes the list of each session disk an older server
// made, which numbered the directories by their position in the profile. A
// disk whose session is gone is left to the scratch sweep.
func (s *Scheduler) recordStateDiskDirs(ctx context.Context) error {
	disks, err := readRoot(s.vmDatabasesRoot())
	if err != nil {
		return fmt.Errorf("scheduler: list the sessions' state disks: %w", err)
	}
	for _, disk := range disks {
		dir := filepath.Join(s.vmDatabasesRoot(), disk.Name())
		if _, err := os.Lstat(filepath.Join(dir, stateDirsFile)); err == nil || !disk.IsDir() {
			continue
		}
		r, err := s.cfg.Store.GetRun(ctx, domain.RunID(disk.Name()))
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("scheduler: read the session of state disk %s: %w", disk.Name(), err)
		}
		profile, _ := harness.Lookup(r.Harness)
		dirs := []string{}
		for _, state := range profile.VMState {
			dirs = append(dirs, state.Dir)
		}
		if err = writeStateDirs(dir, dirs); err != nil {
			return err
		}
	}
	return nil
}

// vmStateMounts gives a session VM its own copy of each directory where the
// agent keeps the databases its sessions share: a WAL database works only
// among processes of one kernel, and only on a disk of the VM's, not over
// the home's file service. The copies are on a disk of the session's, so
// they outlive its VMs until the session is deleted, and the directory in
// the member's home is the mount point. A variable the workspace or profile
// already sets is left alone.
func (s *Scheduler) vmStateMounts(run domain.RunID, carried bool, member domain.MemberID, profile harness.Profile, home string, env map[string]string) ([]runtime.Mount, error) {
	if len(profile.VMState) == 0 {
		return nil, nil
	}
	dir := s.vmStateDir(run, carried)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("scheduler: create the session's %s database disk: %w", profile.Name, err)
	}
	numbered, err := readStateDirs(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	listed := len(numbered)
	var mounts []runtime.Mount
	for _, state := range profile.VMState {
		if err := s.cfg.Homes.PrepareLoginMountpoint(member, state.Dir, true); err != nil {
			return nil, fmt.Errorf("scheduler: %w", err)
		}
		i, subpath := slices.Index(numbered, state.Dir), ""
		if i < 0 {
			// Its disk was made on a joined machine (bringState).
			if i = slices.Index(numbered, machineStatePrefix+state.Dir); i >= 0 {
				subpath = machineStateDir
			}
		}
		if i < 0 {
			i, numbered = len(numbered), append(numbered, state.Dir)
		}
		target := path.Join(home, state.Dir)
		mounts = append(mounts, runtime.Mount{
			HostPath: dir, Subpath: path.Join(subpath, strconv.Itoa(i)), ContainerPath: target, Kind: runtime.MountState,
		})
		for _, f := range state.Seed {
			mounts = append(mounts, runtime.Mount{HostPath: dir, ContainerPath: path.Join(target, f), Kind: runtime.MountSeed})
		}
		if _, set := env[state.Env]; state.Env != "" && !set {
			env[state.Env] = path.Join(target, state.File)
		}
	}
	if len(numbered) > listed {
		if err := writeStateDirs(dir, numbered); err != nil {
			return nil, err
		}
	}
	return mounts, nil
}

// vmPrograms are the programs a session VM may load from disks of their
// own: the agent's CLI and, when the server drives the agent over ACP, its
// ACP server. They are the member's own, in homePath, unless the session
// borrows the account owner's installation: borrowed are the mounts of that
// (installMounts), and the programs are then the owner's, each where those
// mounts show it.
func vmPrograms(homePath, home string, borrowed []runtime.Mount, profile harness.Profile, acp bool) []runtime.Program {
	from := runtime.Program{Home: homePath, Target: home}
	if len(borrowed) > 0 {
		from.Owner, from.Dirs = borrowed[0].HostPath, map[string]string{}
		for _, m := range borrowed {
			from.Dirs[m.Subpath] = m.ContainerPath
		}
	}
	var names []string
	if len(profile.TUIArgs) > 0 {
		names = append(names, profile.TUIArgs[0])
	}
	if acp && len(profile.ACPArgs) > 0 && !slices.Contains(names, profile.ACPArgs[0]) {
		names = append(names, profile.ACPArgs[0])
	}
	var programs []runtime.Program
	for _, name := range names {
		if !strings.Contains(name, "/") {
			from.Executable = name
			programs = append(programs, from)
		}
	}
	return programs
}
