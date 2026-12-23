package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	goruntime "runtime"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Machines are the machines joined to this server, as a launch picks one.
type Machines interface {
	// Pick is the machine a new session goes to: one of need.Among, or ""
	// for this server. With a pin its error says why that machine takes no
	// session.
	Pick(ctx context.Context, need MachineNeed) (machine string, err error)
}

// MachineNeed is what a new session asks of the machine it goes to:
// localfleet.Need.
type MachineNeed struct {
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
func (s *Scheduler) chooseMachine(ctx context.Context, ws *domain.Workspace, member *domain.Member, account domain.MemberID, opts domain.LaunchOptions) (domain.HostID, error) {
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
	if why := notOnMachines(ws, member, opts, limits); why != "" {
		if pin != "" {
			return "", machineRefusal("machine %s cannot run this session: %s", hosts[0].Name, why)
		}
		return "", nil
	}
	machine, err := s.cfg.Machines.Pick(ctx, MachineNeed{
		CPUMillis: int64(math.Ceil(limits.CPUs * 1000)), MemoryBytes: limits.MemoryBytes, Pin: pin, Among: among,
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
func notOnMachines(ws *domain.Workspace, member *domain.Member, opts domain.LaunchOptions, limits domain.RunLimits) string {
	switch {
	case len(opts.ExtraWorkspaces) > 0:
		return "it has more than one repository"
	case ws.Environment.Egress.On || opts.Permission == domain.PermissionIsolated:
		return "its network access is limited"
	case member.Image != "":
		return "it starts from your saved environment, which only the main server has"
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
