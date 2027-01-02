package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// ErrAgentInstallRunning refuses a second install for a member while one
// runs: two npm installs into one ~/.local race each other.
var ErrAgentInstallRunning = errors.New("agent install: another install is running in this environment; wait for it to finish")

// execKillGrace is how long past its time limit an exec may take to answer
// once the container has killed the command.
const execKillGrace = 30 * time.Second

// installPrepare bounds what comes before the command. It outlasts the hour
// the VM store gives an image build.
const installPrepare = 65 * time.Minute

// installScript runs $1 on the exec's terminal, so installers print their
// progress; npm names each package it fetches only at that log level. setsid leaves the command no controlling terminal and its input
// is empty, so nothing it starts can ask a question. Docker reports no exit
// code for an attached terminal, so the script ends with one, in a control
// string that a terminal does not draw; $2 tells it from the installer's own
// output. A terminal opened without a size has none under Docker.
const installScript = `stty cols 80 rows 24 2>/dev/null
export TERM="${TERM:-xterm-256color}" npm_config_loglevel="${npm_config_loglevel:-http}"
command -v setsid >/dev/null 2>&1 && own=setsid || own=
$own timeout -s KILL %d sh -c "$1" </dev/null
printf '\033]%%s;%%d\007' "$2" $?`

// InstallAgent runs an agent's install command in the member's environment
// terminal, starting it if needed. The terminal lock is not held across the
// exec, so opening a tab never waits on an installer. An install of omp
// starts the server's own download for its auth broker beside it. A caller
// that leaves does not stop the install; AgentInstallOutput follows it.
func (s *Scheduler) InstallAgent(ctx context.Context, member domain.MemberID, profile harness.Profile, command string) (tail string, code int, err error) {
	if profile.LoginBroker && s.ompFront != nil {
		s.cfg.OMPBrokers.Prefetch()
	}
	homePath, err := s.cfg.Homes.Path(member)
	if err != nil {
		return "", 0, fmt.Errorf("agent install: resolve the member home: %w", err)
	}
	if err = s.claimHomeForInstall(member, homePath); err != nil {
		return "", 0, err
	}
	log := &installLog{name: profile.Name, command: command, phase: protocol.AgentInstallWaiting, started: s.cfg.Now()}
	s.mu.Lock()
	if s.installLogs == nil {
		s.installLogs = make(map[domain.MemberID]*installLog)
	}
	s.installLogs[member] = log
	s.mu.Unlock()
	defer func() {
		log.finish(s.cfg.Now(), code, err)
		s.releaseHome(member)
	}()

	ctx = context.WithoutCancel(ctx)
	startCtx, cancelStart := context.WithTimeout(ctx, installPrepare)
	defer cancelStart()
	if err = s.awaitHarnessUpdate(startCtx, homePath); err != nil {
		return "", 0, err
	}
	log.enter(protocol.AgentInstallStarting)
	if _, err = s.EnsureTerminal(startCtx, member); err != nil {
		return "", 0, err
	}
	s.mu.Lock()
	sup := s.terminals[member]
	if sup == nil || sup.cleanupPending {
		s.mu.Unlock()
		return "", 0, ErrTerminalNotRunning
	}
	containerID, home := sup.containerID, sup.home
	s.mu.Unlock()

	// The container kills the install at AgentInstallTimeout, so the guard is
	// never released while an installer still writes into the home.
	ctx, cancel := context.WithTimeout(ctx, protocol.AgentInstallTimeout+execKillGrace)
	defer cancel()
	log.enter(protocol.AgentInstallInstalling)
	start := time.Now()
	token := "cloudfield-install-" + rand.Text()
	att, err := s.cfg.Runtime.ExecTTY(ctx, containerID,
		[]string{"/bin/sh", "-c", fmt.Sprintf(installScript, int(protocol.AgentInstallTimeout.Seconds())), "sh", command, token}, home, 0, 0)
	if err != nil {
		return "", 0, fmt.Errorf("agent install: run in the environment terminal: %w", err)
	}
	go s.countReceived(ctx, log, containerID)
	code, err = log.follow(ctx, att, token)
	tail = log.tail()
	if err != nil {
		return "", 0, fmt.Errorf("agent install: the environment terminal closed before the install ended: %w; the end of its output:\n%s", err, tail)
	}
	if code != 0 && time.Since(start) >= protocol.AgentInstallTimeout {
		return "", 0, fmt.Errorf("agent install: did not finish within %s; the end of its output:\n%s", protocol.AgentInstallTimeout, tail)
	}
	return tail, code, nil
}

// RemoveAgent deletes the ~/.local/bin links named by executables from the
// member's home and returns those that existed. It claims the home like an
// install, so neither an install nor a launch's harness update restores a
// link meanwhile. HomeRemove deletes a symlink itself, not its target.
func (s *Scheduler) RemoveAgent(ctx context.Context, member domain.MemberID, executables []string) ([]string, error) {
	homePath, err := s.cfg.Homes.Path(member)
	if err != nil {
		return nil, fmt.Errorf("agent remove: resolve the member home: %w", err)
	}
	if err = s.claimHomeForInstall(member, homePath); err != nil {
		return nil, err
	}
	defer s.releaseHome(member)
	if err = s.awaitHarnessUpdate(ctx, homePath); err != nil {
		return nil, err
	}
	var removed []string
	for _, executable := range executables {
		err = s.cfg.Homes.HomeRemove(member, ".local/bin/"+executable)
		if errors.Is(err, memberhome.ErrConfigNotFound) {
			continue
		}
		if err != nil {
			return removed, fmt.Errorf("agent remove: delete ~/.local/bin/%s: %w", executable, err)
		}
		removed = append(removed, "~/.local/bin/"+executable)
	}
	return removed, nil
}

// claimHomeForInstall claims homePath: updateHarness starts no update into a
// claimed home.
func (s *Scheduler) claimHomeForInstall(member domain.MemberID, homePath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, running := s.agentInstalls[member]; running {
		return ErrAgentInstallRunning
	}
	if s.agentInstalls == nil {
		s.agentInstalls = make(map[domain.MemberID]string)
	}
	s.agentInstalls[member] = homePath
	return nil
}

func (s *Scheduler) releaseHome(member domain.MemberID) {
	s.mu.Lock()
	delete(s.agentInstalls, member)
	s.mu.Unlock()
}

// awaitHarnessUpdate waits for the harness updates that were already running
// in homePath when it was claimed.
func (s *Scheduler) awaitHarnessUpdate(ctx context.Context, homePath string) error {
	for {
		s.mu.Lock()
		var update *harnessUpdateRun
		for key, state := range s.harnessUpdates {
			if key.home == homePath && state.running != nil {
				update = state.running
				break
			}
		}
		s.mu.Unlock()
		if update == nil {
			return nil
		}
		select {
		case <-update.done:
		case <-ctx.Done():
			return fmt.Errorf("agent install: wait for the harness update in this environment: %w", ctx.Err())
		}
	}
}
