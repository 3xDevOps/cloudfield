package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// AssistantCwd is where the assistant container mounts its instructions
// directory read-only; the adapter runs there.
const AssistantCwd = "/assistant"

// AssistantInstallPath holds each agent's install at <agent>: read-only in the
// assistant container, writable only in the container that installs it.
const AssistantInstallPath = "/opt/cloudfield-assistant"

// assistantPolicyPaths are where Claude Code and Codex read system-wide
// managed settings, each with the files the server writes there. The
// assistant container mounts a server directory over each, read-only, so
// neither the image nor the agent supplies one.
var assistantPolicyPaths = map[string]map[string][]byte{
	claudeSettingsPath: {"managed-settings.json": assistantClaudeSettings},
	codexPolicyPath:    {},
}

// AssistantDeniedTools are the Claude Code tools the assistant may not use:
// their timers would run in the agent process, outside any turn.
var AssistantDeniedTools = []string{"ScheduleWakeup", "CronCreate"}

// assistantClaudeSettings is the managed-settings.json Claude Code reads in
// /etc/claude-code.
var assistantClaudeSettings = func() []byte {
	b, err := json.Marshal(map[string]any{"cleanupPeriodDays": claudeCleanupPeriodDays, "permissions": map[string]any{"deny": AssistantDeniedTools}})
	if err != nil {
		panic(err)
	}
	return b
}()

// assistantIdle keeps the container up for execs and exits on SIGTERM.
var assistantIdle = []string{"/bin/sh", "-c", "trap 'exit 0' TERM; while :; do sleep 3600 & wait $!; done"}

// AssistantSocketDir is the host directory mounted read-only at
// coordtransport.AssistantMountDir in the member's assistant container. It
// is not the "sock" directory earlier releases mounted into the member's
// terminal, which a terminal kept running across an upgrade still mounts.
func AssistantSocketDir(root string, member domain.MemberID) string {
	return filepath.Join(root, string(member), "tools")
}

// AssistantHomeDir is the host directory the member's assistant container
// uses as its home. No run or terminal mounts it.
func AssistantHomeDir(root string, member domain.MemberID) string {
	return filepath.Join(root, string(member), "home")
}

// AssistantInstructionsDir is the host directory mounted read-only at
// AssistantCwd.
func AssistantInstructionsDir(root string, member domain.MemberID) string {
	return filepath.Join(root, string(member), "instructions")
}

// AssistantInstallDir is agent's install under the host directory mounted at
// AssistantInstallPath. Each agent has its own, so switching agents keeps
// both installs.
func AssistantInstallDir(root string, member domain.MemberID, agent string) string {
	return filepath.Join(root, string(member), "install", agent)
}

// assistantVMStateDir holds the disk the member's assistant VM created under
// key keeps its agents' databases on. Each VM starts with an empty one.
func assistantVMStateDir(root string, member domain.MemberID, key string) string {
	return filepath.Join(root, string(member), vmDatabasesDirName, strings.Replace(key, ":", "-", 1))
}

// assistantVMState is where the assistant's agents keep their SQLite
// databases in a VM, which must be on a disk of the VM's own.
var assistantVMState = func() []harness.VMState {
	var states []harness.VMState
	for _, agent := range assistantAgents {
		profile, _ := harness.Lookup(agent)
		states = append(states, profile.VMState...)
	}
	return states
}()

func assistantPolicyDir(root string, member domain.MemberID, containerPath string) string {
	return filepath.Join(root, string(member), "policy", path.Base(containerPath))
}

// writeAssistantPolicy writes files into dir. A running container mounts
// dir, so a file is replaced only when it changed, and by a rename.
// The container's user is not the server's, and MkdirAll and WriteFile apply
// the process umask, so the modes are set explicitly.
func writeAssistantPolicy(dir string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("scheduler: create the managed settings in %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return fmt.Errorf("scheduler: open the managed settings in %s to the container's user: %w", dir, err)
	}
	for name, b := range files {
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && info.Mode().Perm() == 0o644 {
			if got, err := os.ReadFile(p); err == nil && bytes.Equal(got, b) {
				continue
			}
		}
		if err := os.WriteFile(p+".tmp", b, 0o644); err != nil {
			return fmt.Errorf("scheduler: write the managed settings %s: %w", p, err)
		}
		if err := os.Chmod(p+".tmp", 0o644); err != nil {
			return fmt.Errorf("scheduler: open the managed settings %s to the container's user: %w", p, err)
		}
		if err := os.Rename(p+".tmp", p); err != nil {
			return fmt.Errorf("scheduler: write the managed settings %s: %w", p, err)
		}
	}
	return nil
}

// assistantInstalled records the adapter in AssistantInstallDir once its
// install succeeded. Only the server writes it; the assistant container
// reads it in the read-only install root.
func assistantInstalled(root string, member domain.MemberID, agent string) string {
	return filepath.Join(root, string(member), "install", agent+".installed")
}

func assistantCreationKey(member domain.MemberID) string {
	return "assistant:" + string(member)
}

func assistantInstallCreationKey(member domain.MemberID) string {
	return "assistant-install:" + string(member)
}

const assistantPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// assistantAgents are the agents the assistant runs, each with its own bin
// directory in the assistant container's PATH.
var assistantAgents = []string{"claude", "codex"}

// The sign-in endpoints and client ids the assistant's pinned CLIs, each
// adapter's CLIVersion, refresh with. They move with those pins;
// TestIntegrationAssistantIssuerMatchesTheBundledCLIs holds them equal.
const (
	claudeTokenURL   = "https://platform.claude.com/v1/oauth/token"
	claudeProfileURL = "https://api.anthropic.com/api/oauth/profile"
	claudeClientID   = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
	codexTokenURL    = "https://auth.openai.com/oauth/token"
	codexClientID    = "app_EMoamEEZ73f0CkXaXp7hrann"
)

func (s *Scheduler) assistantLock(member domain.MemberID) *sync.Mutex {
	return s.memberLock(&s.assistantLocks, member)
}

// assistantLoginLock orders starting a sign-in against removing the
// transcript of one that exited, so the removal never ends a new sign-in.
func (s *Scheduler) assistantLoginLock(member domain.MemberID) *sync.Mutex {
	return s.memberLock(&s.assistantLoginLocks, member)
}

func (s *Scheduler) memberLock(locks *map[domain.MemberID]*sync.Mutex, member domain.MemberID) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if *locks == nil {
		*locks = make(map[domain.MemberID]*sync.Mutex)
	}
	lock := (*locks)[member]
	if lock == nil {
		lock = &sync.Mutex{}
		(*locks)[member] = lock
	}
	return lock
}

// assistantContainerPlan is the member's assistant container: the standard
// image, the assistant home, and read-only the instructions, every agent's
// install and the managed settings the server writes. It mounts nothing from
// the member's home, which their runs write.
func (s *Scheduler) assistantContainerPlan(ctx context.Context, member domain.MemberID, key string) (runtime.Spec, error) {
	if s.cfg.AssistantDir == "" {
		return runtime.Spec{}, errors.New("scheduler: the assistant needs the server's data directory")
	}
	c := s.coordinationSeam()
	if c == nil {
		return runtime.Spec{}, errors.New("scheduler: the assistant needs the staged server binary")
	}
	image := s.cfg.StandardImage
	if image == "" {
		return runtime.Spec{}, errors.New("scheduler: standard image is required")
	}
	user, err := s.resolveContainerUser(ctx, image)
	if err != nil {
		return runtime.Spec{}, fmt.Errorf("scheduler: resolve the assistant's user: %w", err)
	}
	home := harness.HomeDir(user)
	hostHome := AssistantHomeDir(s.cfg.AssistantDir, member)
	instructions := AssistantInstructionsDir(s.cfg.AssistantDir, member)
	sock := AssistantSocketDir(s.cfg.AssistantDir, member)
	install := filepath.Join(s.cfg.AssistantDir, string(member), "install")
	for _, dir := range []string{hostHome, instructions, sock, install} {
		if err = os.MkdirAll(dir, 0o755); err != nil {
			return runtime.Spec{}, fmt.Errorf("scheduler: create the assistant's directories: %w", err)
		}
	}
	if err = placeAssistantSockets(sock); err != nil {
		return runtime.Spec{}, err
	}
	mounts := []runtime.Mount{
		{HostPath: hostHome, ContainerPath: home},
		{HostPath: instructions, ContainerPath: AssistantCwd, ReadOnly: true},
		{HostPath: install, ContainerPath: AssistantInstallPath, ReadOnly: true},
	}
	for _, p := range slices.Sorted(maps.Keys(assistantPolicyPaths)) {
		policy := assistantPolicyDir(s.cfg.AssistantDir, member, p)
		if err = writeAssistantPolicy(policy, assistantPolicyPaths[p]); err != nil {
			return runtime.Spec{}, err
		}
		mounts = append(mounts, runtime.Mount{HostPath: policy, ContainerPath: p, ReadOnly: true})
	}
	bins := make([]string, 0, len(assistantAgents)+1)
	for _, agent := range assistantAgents {
		bins = append(bins, path.Join(AssistantInstallPath, agent, "node_modules", ".bin"))
	}
	env := map[string]string{"HOME": home, "PATH": strings.Join(append(bins, assistantPath), ":")}
	policy := runtime.MountPolicy{OwnedRoots: []string{s.cfg.AssistantDir}, AllowedNestings: map[string]string{}}
	if s.workerAssistants() != nil {
		// Each Assistant has a fresh guest. SQLite needs a local filesystem.
		env["CODEX_SQLITE_HOME"] = "/tmp"
	} else if s.sessionVMs() {
		state, stateErr := assistantVMStateMounts(hostHome, home, assistantVMStateDir(s.cfg.AssistantDir, member, key), env)
		if stateErr != nil {
			return runtime.Spec{}, stateErr
		}
		for _, m := range state {
			policy.AllowedNestings[m.ContainerPath] = home
		}
		mounts = append(mounts, state...)
	}
	if err = runtime.ValidateMounts(mounts, policy); err != nil {
		return runtime.Spec{}, err
	}
	// The current digest is never collected, and a container mounting an
	// older one no longer matches its fingerprint.
	_, bin, err := c.stage()
	if err != nil {
		return runtime.Spec{}, fmt.Errorf("scheduler: stage the assistant's server binary: %w", err)
	}
	coord := append(cliMounts(bin),
		runtime.Mount{HostPath: bin, ContainerPath: coordtransport.BinaryPath, ReadOnly: true},
		runtime.Mount{HostPath: sock, ContainerPath: coordtransport.AssistantMountDir, ReadOnly: true})
	if err := checkCoordinationMounts(coord); err != nil {
		return runtime.Spec{}, err
	}
	mounts = append(mounts, coord...)
	if err := s.applyRunOwnership(nil, &domain.Run{}, member, mounts[:1], user); err != nil {
		return runtime.Spec{}, fmt.Errorf("scheduler: hand the assistant home to its user: %w", err)
	}
	spec := runtime.Spec{
		Name:             strings.Replace(key, ":", "-", 1),
		Image:            image,
		Env:              env,
		WorkingDir:       AssistantCwd,
		Command:          assistantIdle,
		Mounts:           mounts,
		User:             user,
		CreationKey:      key,
		CPULimit:         s.cfg.RunCPULimit,
		MemoryLimitBytes: s.cfg.RunMemoryBytes,
		PidsLimit:        s.cfg.RunPidsLimit,
	}
	if s.cfg.AssistantSandbox {
		sandboxAssistantSpec(&spec)
	}
	return spec, nil
}

// assistantVMStateMounts mounts a directory of the disk in dir over each
// assistantVMState directory of the home and points its agent there. The
// mount point is made in hostHome first, so the guest gives the directory
// on the disk its owner.
func assistantVMStateMounts(hostHome, home, dir string, env map[string]string) ([]runtime.Mount, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("scheduler: create the assistant's database disk: %w", err)
	}
	root, err := os.OpenRoot(hostHome)
	if err != nil {
		return nil, fmt.Errorf("scheduler: open the assistant home: %w", err)
	}
	defer func() { _ = root.Close() }()
	mounts := make([]runtime.Mount, 0, len(assistantVMState))
	for i, state := range assistantVMState {
		if err := root.MkdirAll(state.Dir, 0o755); err != nil {
			return nil, fmt.Errorf("scheduler: create the assistant's %s: %w", state.Dir, err)
		}
		target := path.Join(home, state.Dir)
		mounts = append(mounts, runtime.Mount{HostPath: dir, Subpath: strconv.Itoa(i), ContainerPath: target, Kind: runtime.MountState})
		if state.Env != "" {
			env[state.Env] = path.Join(target, state.File)
		}
	}
	return mounts, nil
}

// WorkerAssistants places a single isolated Assistant for each member.
// The scheduler holds the member's Assistant lock during start and removal.
type WorkerAssistants interface {
	WorkerAssistantsEnabled() bool
	StartWorkerAssistant(context.Context, domain.MemberID, runtime.Spec) (runtime.ID, error)
	RemoveWorkerAssistant(context.Context, domain.MemberID, runtime.ID) error
}

func (s *Scheduler) workerAssistants() WorkerAssistants {
	workers, _ := s.cfg.WorkerSessions.(WorkerAssistants)
	if !s.cfg.AssistantSandbox || workers == nil || !workers.WorkerAssistantsEnabled() {
		return nil
	}
	return workers
}

// createAssistantContainer creates and starts a container for the member's
// assistant under key, on an empty database disk. Callers hold
// assistantLock and removed any container under key.
func (s *Scheduler) createAssistantContainer(ctx context.Context, member domain.MemberID, key string) (runtime.ID, runtime.Spec, error) {
	if err := s.cfg.RemoveAll(ctx, assistantVMStateDir(s.cfg.AssistantDir, member, key)); err != nil {
		return "", runtime.Spec{}, fmt.Errorf("scheduler: clear the assistant's database disk: %w", err)
	}
	spec, err := s.assistantContainerPlan(ctx, member, key)
	if err != nil {
		return "", runtime.Spec{}, err
	}
	if workers := s.workerAssistants(); workers != nil {
		cid, startErr := workers.StartWorkerAssistant(ctx, member, spec)
		return cid, spec, startErr
	}
	cid, err := s.createContainer(ctx, spec)
	if err != nil {
		return "", runtime.Spec{}, fmt.Errorf("scheduler: create the assistant container: %w", err)
	}
	if err := s.cfg.Runtime.Start(ctx, cid); err != nil {
		return "", runtime.Spec{}, errors.Join(fmt.Errorf("scheduler: start the assistant container: %w", err), s.destroyTerminalContainer(ctx, cid))
	}
	return cid, spec, nil
}

// removeAssistantContainer destroys the member's assistant container, under
// either key, but not the ready one, and then the start record: the
// container it names was under one of those keys, as no ready container is
// created under a key that has one.
func (s *Scheduler) removeAssistantContainer(ctx context.Context, member domain.MemberID) error {
	ready := s.readyAssistant(member)
	errs := []error{s.closeAssistantNetwork(member)}
	if workers := s.workerAssistants(); workers != nil {
		errs = append(errs, workers.RemoveWorkerAssistant(ctx, member, ""))
	}
	for _, key := range assistantKeys(member) {
		if ready == nil || ready.key != key {
			errs = append(errs, s.removeByCreationKey(ctx, key))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return removeRecord(assistantStartRecord(s.cfg.AssistantDir, member))
}

func (s *Scheduler) removeByCreationKey(ctx context.Context, key string) error {
	cid, err := s.cfg.Runtime.FindByCreationKey(ctx, key)
	if errors.Is(err, runtime.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scheduler: find container %s: %w", key, err)
	}
	if err := s.destroyTerminalContainer(ctx, cid); err != nil {
		return fmt.Errorf("scheduler: destroy container %s: %w", key, err)
	}
	return nil
}

// DiscardAssistantState destroys the member's assistant container and
// deletes everything in its home but the assistant's sign-ins: sessions,
// transcripts, history, todos, file history, shell snapshots and logs.
func (s *Scheduler) DiscardAssistantState(ctx context.Context, member domain.MemberID) error {
	lock := s.assistantLock(member)
	lock.Lock()
	defer lock.Unlock()
	if err := s.removeAssistantContainer(ctx, member); err != nil {
		return err
	}
	return s.sweepAssistantHome(ctx, AssistantHomeDir(s.cfg.AssistantDir, member), false)
}

// RemoveAssistant destroys the member's assistant, ready and install
// containers and deletes their whole assistant directory.
func (s *Scheduler) RemoveAssistant(ctx context.Context, member domain.MemberID) error {
	lock := s.assistantLock(member)
	lock.Lock()
	defer lock.Unlock()
	errs := []error{s.releaseReadyAssistant(ctx, member), s.removeAssistantContainer(ctx, member), s.removeByCreationKey(ctx, assistantInstallCreationKey(member))}
	for _, agent := range assistantAgents {
		errs = append(errs, s.cfg.PTY.RemoveSessionTranscript(ctx, ptyhost.AssistantLoginSession(member, agent)))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if err := s.cfg.RemoveAll(ctx, filepath.Join(s.cfg.AssistantDir, string(member))); err != nil {
		return fmt.Errorf("scheduler: remove the member's assistant files: %w", err)
	}
	s.mu.Lock()
	delete(s.assistantDisks, member)
	s.mu.Unlock()
	return nil
}

// installAssistant installs profile's pinned adapter, with assistantDeps, into
// the member's AssistantInstallDir unless that package.json is installed
// there, calling installing, when set, first. The install runs in a container of its
// own, the only one that mounts the directory writable, and starts from an
// empty directory. Callers hold assistantLock.
func (s *Scheduler) installAssistant(ctx context.Context, member domain.MemberID, profile harness.Profile, installing func()) error {
	manifest, err := json.Marshal(map[string]any{"private": true, "dependencies": assistantDeps(profile.ACPInstall)})
	if err != nil {
		return fmt.Errorf("scheduler: encode the assistant's package.json: %w", err)
	}
	stamp := assistantInstalled(s.cfg.AssistantDir, member, profile.Name)
	got, err := os.ReadFile(stamp)
	if err == nil && bytes.Equal(got, manifest) {
		return nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("scheduler: read the assistant's install record: %w", err)
	}
	if installing != nil {
		installing()
	}
	// An install a crashed server left running would write into the
	// directory while it is cleared.
	key := assistantInstallCreationKey(member)
	if err = s.removeByCreationKey(ctx, key); err != nil {
		return fmt.Errorf("scheduler: remove an earlier assistant install: %w", err)
	}
	if err = os.Remove(stamp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("scheduler: clear the assistant's install record: %w", err)
	}
	dir := AssistantInstallDir(s.cfg.AssistantDir, member, profile.Name)
	if err = s.cfg.RemoveAll(ctx, dir); err != nil {
		return fmt.Errorf("scheduler: clear the assistant's install: %w", err)
	}
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("scheduler: create the assistant's install: %w", err)
	}
	if err = os.WriteFile(filepath.Join(dir, "package.json"), manifest, 0o644); err != nil {
		return fmt.Errorf("scheduler: write the assistant's package.json: %w", err)
	}
	user, err := s.resolveContainerUser(ctx, s.cfg.StandardImage)
	if err != nil {
		return fmt.Errorf("scheduler: resolve the assistant's user: %w", err)
	}
	target := path.Join(AssistantInstallPath, profile.Name)
	mounts := []runtime.Mount{{HostPath: dir, ContainerPath: target}}
	if err = s.applyRunOwnership(nil, &domain.Run{}, member, mounts, user); err != nil {
		return fmt.Errorf("scheduler: hand the assistant's install to its user: %w", err)
	}
	cid, err := s.createContainer(ctx, runtime.Spec{
		Name:             "assistant-install-" + string(member),
		Image:            s.cfg.StandardImage,
		Env:              map[string]string{"HOME": "/tmp", "PATH": assistantPath},
		Command:          assistantIdle,
		Mounts:           mounts,
		User:             user,
		CreationKey:      key,
		CPULimit:         s.cfg.RunCPULimit,
		MemoryLimitBytes: s.cfg.RunMemoryBytes,
		PidsLimit:        s.cfg.RunPidsLimit,
	})
	if err != nil {
		return fmt.Errorf("scheduler: create the assistant's install container: %w", err)
	}
	var code int
	var stdout, stderr string
	if err = s.cfg.Runtime.Start(ctx, cid); err == nil {
		code, stdout, stderr, err = s.cfg.Runtime.Exec(ctx, cid, []string{"npm", "install", "--no-audit", "--no-fund", "--prefix", target}, "/tmp")
	}
	// Destroying the container also stops an install a cancelled Exec left
	// running.
	err = errors.Join(err, s.destroyTerminalContainer(ctx, cid))
	if err != nil {
		return fmt.Errorf("scheduler: install %s for the assistant: %w", profile.Label(), err)
	}
	if code != 0 {
		out := strings.TrimSpace(stderr)
		if out == "" {
			out = strings.TrimSpace(stdout)
		}
		if len(out) > 2048 {
			out = out[len(out)-2048:]
		}
		return fmt.Errorf("scheduler: install %s for the assistant exited %d: %s", profile.Label(), code, out)
	}
	if err = os.WriteFile(stamp, manifest, 0o644); err != nil {
		return fmt.Errorf("scheduler: record the assistant's install: %w", err)
	}
	return nil
}

// assistantDeps is the assistant install's package.json dependencies: the
// pinned adapter and, for an adapter that depends on its CLI by range, that
// CLI at CLIVersion.
func assistantDeps(i *harness.ACPInstall) map[string]string {
	deps := map[string]string{i.Package: i.Version}
	if i.CLIPackage != "" {
		deps[i.CLIPackage] = i.CLIVersion
	}
	return deps
}
