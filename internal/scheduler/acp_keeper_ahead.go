package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/codexapp"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// agentCommand is what starts a run's agent: adapter is its ACP server
// and command what runs that in the session.
type agentCommand struct {
	run              *domain.Run
	profile          harness.Profile
	adapter, command []string
	managed          runtime.ManagedExecRuntime
}

func (d *acpDriver) agentCommand(ctx context.Context, id domain.RunID) (*agentCommand, error) {
	run, err := d.s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load session: %w", err)
	}
	profile, argv, err := d.s.launchProfile(ctx, run.HomeMember(), run.AccountMember(), run.Harness)
	if err != nil {
		return nil, err
	}
	return d.commandFor(run, profile, argv)
}

func (d *acpDriver) commandFor(run *domain.Run, profile harness.Profile, argv map[domain.LaunchMode][]string) (*agentCommand, error) {
	adapter := argv[domain.LaunchACP]
	if len(adapter) == 0 {
		return nil, fmt.Errorf("agent %q has no ACP command", run.Harness)
	}
	if profile.ACPEffortArgs {
		adapter = append(slices.Clone(adapter), profile.EffortLaunchArgs(run.Effort)...)
	}
	var cli, version string
	if tui := argv[domain.LaunchTUI]; len(tui) > 0 {
		cli = tui[0]
	}
	if i := profile.ACPInstall; i != nil && i.CLIEnv != "" && cli != "" && !strings.Contains(cli, "/") && d.s.cfg.Homes != nil {
		var readErr error
		if version, readErr = d.s.cfg.Homes.InstalledVersion(run.HomeMember(), cli); readErr != nil {
			slog.Warn("scheduler: read the version of the agent's CLI; the session asks the CLI instead", "run", run.ID, "error", readErr)
		}
	}
	managed, ok := d.s.cfg.Runtime.(runtime.ManagedExecRuntime)
	if !ok {
		return nil, fmt.Errorf("%w: the runtime cannot run a managed exec", runtime.ErrExecUnavailable)
	}
	command := profile.ACPCommand(adapter, cli, version)
	if run.Harness == "codex" && d.s.sessionVMs() {
		// Inside ACPCommand's script, which picks the Codex to prepare for.
		at := len(command) - len(adapter)
		command = append(slices.Clone(command[:at]), codexapp.PrepareCommand(coordtransport.BinaryPath, adapter)...)
	}
	return &agentCommand{run: run, profile: profile, adapter: adapter, command: command, managed: managed}, nil
}

// keeperAhead is the keeper of a launch's agent, started beside the rest of
// the launch once the session's container runs. The launch's first open
// takes it in place of starting one, so the agent's programs load while the
// launch attaches and the open prepares.
type keeperAhead struct {
	// ctx times the start's parts.
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	// Shutdown waits for this start before detaching agents. Cancel it
	// if the sandbox is still frozen when shutdown begins.
	stopOnClose func() bool
	// err is what an open returns for; startErr is startKept's, after which
	// an open runs the adapter without a keeper.
	err, startErr error
	command, env  []string
	exec, bridge  runtime.ManagedExec
	keeper        *acpkeeper.Client
}

// startKeeperAhead starts the keeper of entry's agent in container cid for
// the open that follows to take. A run that records an agent from before
// gets none: its open stops that one first.
func (d *acpDriver) startKeeperAhead(ctx context.Context, entry *supervised, cid runtime.ID) {
	d.s.mu.Lock()
	if entry.agentExec != nil || d.s.superCtx.Err() != nil {
		d.s.mu.Unlock()
		return
	}
	d.s.wg.Add(1)
	d.s.mu.Unlock()
	ctx, cancel := context.WithTimeout(runtime.WithPartsBeside(context.WithoutCancel(ctx)), acpConnectTimeout)
	k := &keeperAhead{ctx: ctx, cancel: cancel, done: make(chan struct{})}
	d.mu.Lock()
	d.ahead[entry.runID] = k
	d.mu.Unlock()
	go func() {
		defer d.s.wg.Done()
		defer close(k.done)
		a, err := d.agentCommand(ctx, entry.runID)
		if err == nil {
			err = d.restoreHome(ctx, entry)
		}
		if err != nil {
			k.err = err
			return
		}
		env, err := d.adapterLaunch(ctx, entry, cid, a, false)
		if err != nil {
			k.err = err
			return
		}
		k.exec, k.keeper, k.bridge, k.startErr = d.startKept(ctx, entry, a.managed, cid, a.adapter[0], a.command, env)
		if k.startErr != nil {
			k.command, k.env = a.command, env
		}
	}()
}

func (d *acpDriver) takeKeeperAhead(run domain.RunID) *keeperAhead {
	d.mu.Lock()
	defer d.mu.Unlock()
	k := d.ahead[run]
	delete(d.ahead, run)
	if k != nil && k.stopOnClose != nil {
		k.stopOnClose()
	}
	return k
}

// dropKeeperAhead ends a keeper start no open used, nil for none, and
// detaches from its keeper. The keeper stays the run's recorded one: the
// next open stops it, and a launch that failed takes it down with the
// container.
func (d *acpDriver) dropKeeperAhead(run domain.RunID, k *keeperAhead) {
	if k == nil {
		return
	}
	k.cancel()
	<-k.done
	if k.keeper != nil {
		_ = k.keeper.Close()
		d.stopBridge(run, k.bridge)
	}
}
