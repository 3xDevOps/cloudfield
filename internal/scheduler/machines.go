package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	goruntime "runtime"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Machines are the machines joined to this server, as a launch picks one.
type Machines interface {
	// Pick is the machine a new session goes to: one of need.Among, or ""
	// for this server. With a pin its error says why that machine takes no
	// session.
	Pick(ctx context.Context, need MachineNeed) (machine string, err error)
	// Unpick gives back what Pick set aside for a session that does not go
	// to its machine after all. It does nothing for any other session.
	Unpick(session string)
}

// Environments is the copies of saved environments on joined machines.
type Environments interface {
	// Holding is those of machines that hold the saved environment image.
	Holding(image string, machines []string) []string
}

// IsSavedEnvironment reports whether image is a member's saved environment,
// which no registry has.
func IsSavedEnvironment(image string) bool { return strings.HasPrefix(image, "cloudfield/member-") }

// EnvironmentInUse is the saved environment new sessions of member start
// from: the newest one no launch has found unable to start, and "" for the
// standard image.
func (s *Scheduler) EnvironmentInUse(ctx context.Context, member domain.MemberID) (string, error) {
	m, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return "", err
	}
	image, _, err := s.sessionImage(ctx, m)
	return image, err
}

// MachineNeed is what a new session asks of the machine it goes to:
// localfleet.Need.
type MachineNeed struct {
	// Session is the ID the session will have.
	Session                string
	CPUMillis, MemoryBytes int64
	Pin                    string
	Among                  []string
}

// MachineLoad is how full this server is, beside the machines joined to it.
type MachineLoad struct {
	CPUMillis, MemoryBytes         int64
	UsedCPUMillis, UsedMemoryBytes int64
	// Full is why this server takes no new session now, and "" when it
	// does.
	Full string
}

// StartsOnMachines reports whether a launch can use a joined machine
// when the main server has no room.
func (s *Scheduler) StartsOnMachines() bool { return s.cfg.Machines != nil }

// ownSandboxes reports whether this server makes sandboxes itself: always,
// unless workers that are not its joined machines make every one.
func (s *Scheduler) ownSandboxes() bool {
	return s.cfg.WorkerSessions == nil || s.cfg.Machines != nil
}

// leftElsewhere reports whether an ended session's sandbox is not this
// server's to remove. One on a joined machine is: its end goes on after a
// restart until the machine confirms that the sandbox is gone.
func (s *Scheduler) leftElsewhere(r *domain.Run) bool {
	return elsewhere(r) && s.cfg.Machines == nil
}

// machineAccount is nil while the machine run was given to, if any, may
// hold the home of account's member. A member keeps their home off a
// machine at any time; it applies from the session's next account or VM.
func (s *Scheduler) machineAccount(ctx context.Context, run *domain.Run, account domain.MemberID) error {
	if run.ChosenMachine == "" {
		return nil
	}
	for _, id := range []domain.MemberID{run.HomeMember(), account} {
		// The workspace's own switch is for new sessions.
		takes, err := s.cfg.Store.MachineTakes(ctx, run.ChosenMachine, "", id)
		if err != nil {
			return err
		}
		if takes {
			continue
		}
		name := string(id)
		if m, readErr := s.cfg.Store.GetMember(ctx, id); readErr == nil {
			name = m.DisplayName
		}
		return fmt.Errorf("%w: %s keeps their sessions and logins off machine %s, where this session runs", permissions.ErrDenied, name, s.machineName(ctx, run.ChosenMachine))
	}
	return nil
}

func (s *Scheduler) placedMachine(ctx context.Context, run domain.RunID) (domain.HostID, error) {
	r, err := s.cfg.Store.GetRun(context.WithoutCancel(ctx), run)
	if err != nil {
		return "", err
	}
	return r.ChosenMachine, nil
}

// machineName is what people call machine.
func (s *Scheduler) machineName(ctx context.Context, machine domain.HostID) string {
	if h, err := s.cfg.Store.GetHost(ctx, machine); err == nil && h.Name != "" {
		return h.Name
	}
	return string(machine)
}

func machineRefusal(format string, args ...any) error {
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf(format, args...)}
}

// chooseMachine is the joined machine a new session of member goes to, and
// "" for this server. It is asked once, before the session's row is
// stored with the answer. What no machine can run yet stays here, or is
// refused where a person named the machine.
func (s *Scheduler) chooseMachine(ctx context.Context, ws *domain.Workspace, member *domain.Member, account domain.MemberID, session domain.RunID, opts domain.LaunchOptions) (domain.HostID, error) {
	pin := opts.Machine
	if pin == protocol.RunMachineServer {
		return "", nil
	}
	if s.cfg.Machines == nil {
		if pin != "" {
			return "", machineRefusal("this server runs its sessions itself: it has no joined machine %s", pin)
		}
		return "", nil
	}
	hosts, err := s.cfg.Store.ListHosts(ctx)
	if err != nil {
		return "", err
	}
	if pin != "" {
		hosts = slices.DeleteFunc(hosts, func(h *domain.Host) bool { return string(h.ID) != pin })
		if len(hosts) == 0 {
			return "", machineRefusal("no machine %s is joined to this server", pin)
		}
	}
	var among []string
	for _, h := range hosts {
		if h.LostAt != nil || h.Mode != domain.HostOn && (pin == "" || h.Mode != domain.HostNamed) {
			if pin != "" {
				return "", machineRefusal("machine %s takes no new session: it is turned off", h.Name)
			}
			continue
		}
		takes, takesErr := s.cfg.Store.MachineTakes(ctx, h.ID, ws.ID, member.ID, account)
		switch {
		case takesErr != nil:
			return "", takesErr
		case takes:
			among = append(among, string(h.ID))
		case pin != "":
			return "", machineRefusal("machine %s takes no session of this workspace or member", h.Name)
		}
	}
	if len(among) == 0 {
		return "", nil
	}
	limits, err := s.runLimits(ctx, &domain.Run{Limits: opts.Limits})
	if err != nil {
		return "", err
	}
	if why := notOnMachines(ws, opts, limits); why != "" {
		if pin != "" {
			return "", machineRefusal("machine %s cannot run this session: %s", hosts[0].Name, why)
		}
		return "", nil
	}
	image, _, err := s.sessionImage(ctx, member)
	if err != nil {
		return "", err
	}
	if image != "" {
		if s.cfg.Environments == nil {
			among = nil
		} else {
			among = s.cfg.Environments.Holding(image, among)
		}
		if len(among) == 0 {
			if pin != "" {
				return "", machineRefusal("machine %s has no copy of your saved environment yet. The server copies it in the background: try again in a few minutes, or launch without naming a machine", hosts[0].Name)
			}
			return "", nil
		}
	}
	machine, err := s.cfg.Machines.Pick(ctx, MachineNeed{
		Session: string(session), CPUMillis: int64(math.Ceil(limits.CPUs * 1000)), MemoryBytes: limits.MemoryBytes, Pin: pin, Among: among,
	})
	switch {
	case err != nil && pin != "":
		return "", machineRefusal("%v", err)
	case err != nil:
		slog.Warn("scheduler: no joined machine was picked for a launch; it runs on this server", "error", err)
		return "", nil
	case machine != "" && !slices.Contains(among, machine):
		return "", fmt.Errorf("scheduler: machine %q was picked for a launch it may not take", machine)
	}
	return domain.HostID(machine), nil
}

// notOnMachines is why no joined machine can run the session yet, and ""
// when one can. Each is something its create would refuse once the session
// was stored as the machine's. A carried session is told only as its row
// is stored (store.ErrCarriedOnMachine).
func notOnMachines(ws *domain.Workspace, opts domain.LaunchOptions, limits domain.RunLimits) string {
	switch {
	case opts.Base != nil && opts.Base.WorkingBranch != "":
		return "it continues an existing branch"
	case !domain.MachineOriginAllowed(ws.Origin):
		return "the workspace origin may contain credentials"
	case len(opts.ExtraWorkspaces) > 0:
		return "it has more than one repository"
	case ws.Environment.Egress.On || opts.Permission == domain.PermissionIsolated:
		return "its network access is limited"
	case limits.CPUs <= 0 || limits.MemoryBytes <= 0:
		return "it has no CPU or memory limit"
	}
	return ""
}

// Here is how full this server is for a new session of its own, as its
// next launch would find it.
func (s *Scheduler) Here(ctx context.Context) (MachineLoad, error) {
	total, available, err := s.hostMemoryTotal()
	if err != nil {
		return MachineLoad{}, fmt.Errorf("scheduler: measure this server: %w", err)
	}
	load := MachineLoad{
		CPUMillis: int64(goruntime.NumCPU()) * 1000, MemoryBytes: int64(total),
		UsedMemoryBytes: int64(total - available + memoryFloor(total)),
	}
	release, err := s.tryReserveCapacity(ctx, &memoryClaim{bytes: startupMemoryBytes, op: opLaunch})
	if err != nil {
		load.Full = err.Error()
	} else {
		release()
		settings, readErr := s.AwakeSettings(ctx)
		if readErr != nil {
			return MachineLoad{}, readErr
		}
		if !s.cfg.ControllerOnly && settings.CPUFloor > 0 {
			refusal := s.awakeRefusal(settings)
			if refusal.lacksCores(s.AwakeSessions()) {
				load.Full = refusal.Error()
			}
		}
	}
	s.capacityGate <- struct{}{}
	for _, claim := range s.memoryClaims {
		load.UsedMemoryBytes += int64(claim.bytes)
	}
	<-s.capacityGate
	var awake []domain.RunID
	s.mu.Lock()
	for id, e := range s.runs {
		if e.helper == nil && e.asleepSince.IsZero() {
			awake = append(awake, id)
		}
	}
	s.mu.Unlock()
	for _, id := range awake {
		r, readErr := s.cfg.Store.GetRun(ctx, id)
		if errors.Is(readErr, store.ErrNotFound) {
			continue
		}
		if readErr != nil {
			return MachineLoad{}, fmt.Errorf("scheduler: read the limits of session %s: %w", id, readErr)
		}
		if elsewhere(r) {
			continue
		}
		limits, limitErr := s.runLimits(ctx, r)
		if limitErr != nil {
			return MachineLoad{}, limitErr
		}
		load.UsedCPUMillis += int64(math.Ceil(limits.CPUs * 1000))
	}
	return load, nil
}

// MachineReturns is a WorkerSessions that can make a session of a joined
// machine this server's own.
type MachineReturns interface {
	// BackToServer is an error unless nothing was made of run on a machine
	// and nothing can still be.
	BackToServer(ctx context.Context, run domain.RunID) error
}

// roomRetry is how long a launch that came back from a machine waits
// between tries for room on this server, and roomWait how long in all.
const (
	roomRetry = 5 * time.Second
	roomWait  = 10 * time.Minute
)

// unpick gives back the place of a launch whose machine makes nothing for
// it. What the machine may still make is counted there by its create, and is
// not given back.
func (s *Scheduler) unpick(run *domain.Run) {
	if s.cfg.Machines != nil && run.ChosenMachine != "" {
		s.cfg.Machines.Unpick(string(run.ID))
	}
}

// backFromMachine has a launch whose machine could not take it start on
// this server instead, once it has the room, and returns what gives that
// room back. It answers false for any other launch, which failed for cause:
// one that named its machine, one that was stopped, and one of which the
// machine made something or may have.
func (s *Scheduler) backFromMachine(ctx context.Context, entry *supervised, run *domain.Run, cause error) (release func(), back bool) {
	returns, ok := s.cfg.WorkerSessions.(MachineReturns)
	s.mu.Lock()
	stays := entry.destroyPending || entry.containerID != "" || entry.killStandsLocked()
	s.mu.Unlock()
	if !ok || run.ChosenMachine == "" || run.PinnedMachine || stays {
		return nil, false
	}
	if err := returns.BackToServer(ctx, run.ID); err != nil {
		slog.Warn("scheduler: a launch stays with the machine that did not take it", "run", run.ID, "machine", run.ChosenMachine, "error", err)
		return nil, false
	}
	slog.Info("scheduler: a launch goes on on this server; its machine did not take it", "run", run.ID, "machine", run.ChosenMachine, "reason", cause)
	s.unpick(run)
	run.ChosenMachine, run.Machine, run.VMGeneration = "", "", 0
	for until := time.Now().Add(roomWait); ; {
		room, err := s.reserveLaunch(ctx, run.ID, true, nil)
		if err == nil {
			if err = s.takeLocalCores(ctx, entry, awakeHold{}); err == nil {
				return room, true
			}
			room()
		}
		s.mu.Lock()
		killed := entry.killStandsLocked()
		s.mu.Unlock()
		if killed || !time.Now().Before(until) {
			slog.Warn("scheduler: no room on this server for a launch that came back from a machine", "run", run.ID, "error", err)
			return nil, false
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-s.superCtx.Done():
			return nil, false
		case <-time.After(roomRetry):
		}
	}
}

// removeInBackground hands the sandbox of a launch that failed on a joined
// machine to the ends that wait: removing it stores its disks here first,
// which may take minutes, and is tried again until the machine confirms it.
func (s *Scheduler) removeInBackground(entry *supervised) {
	s.goMove(func() {
		// A session whose launch has not returned is no end's yet.
		if s.waitPending(s.superCtx, entry.runID) != nil {
			return
		}
		s.mu.Lock()
		if s.runs[entry.runID] == entry {
			if entry.userReservation != nil {
				delete(s.credentialUsers, entry.userReservation)
				entry.userReservation = nil
			}
			delete(s.runs, entry.runID)
			s.syncRunUserReservationsLocked()
		}
		s.mu.Unlock()
		s.closeDone(entry)
		if err := s.adoptTerminalSidecar(s.superCtx, entry.runID); err != nil {
			slog.Warn("scheduler: the sandbox of a failed launch waits for the next server start to be removed", "run", entry.runID, "error", err)
			return
		}
		s.drainOne(s.superCtx)
	})
}
