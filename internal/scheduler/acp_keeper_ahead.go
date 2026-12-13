package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acpkeeper"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// agentCommand is what starts a run's agent: adapter is its ACP server,
// command what runs that in the session, and protect the environment its
// keeper gets.
type agentCommand struct {
	run                       *domain.Run
	profile                   harness.Profile
	adapter, command, protect []string
	managed                   runtime.ManagedExecRuntime
}

func (d *acpDriver) agentCommand(ctx context.Context, id domain.RunID, cid runtime.ID) (*agentCommand, error) {
	run, err := d.s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load session: %w", err)
	}
	profile, argv, err := d.s.launchProfile(ctx, run.MemberID, run.AccountMember(), run.Harness)
	if err != nil {
		return nil, err
	}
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
			slog.Warn("scheduler: read the version of the agent's CLI; the session asks the CLI instead", "run", id, "error", readErr)
		}
	}
	managed, ok := d.s.cfg.Runtime.(runtime.ManagedExecRuntime)
	if !ok {
		return nil, fmt.Errorf("%w: the runtime cannot run a managed exec", runtime.ErrExecUnavailable)
	}
	var protect []string
	if profile.ShellPrefixEnv != "" {
		protect = []string{acpkeeper.CommandPrefixEnv + "=" + profile.ShellPrefixEnv}
	}
	command := profile.ACPCommand(adapter, cli, version)
	if after := d.s.cfg.VMSleepAfter; after > 0 && run.Harness == "omp" && run.Mode != domain.LaunchHeadless && !d.s.AgentOverridden("omp") {
		if _, vm := d.s.saver(cid); vm {
			// omp counts a pong buffered across sleep as fresh traffic. Let its
			// Codex socket age from the last response instead, and shorten its
			// 30s reuse window when the VM sleeps sooner. Zero disables expiry.
			idle := max(1, min(30*time.Second, after/2).Milliseconds())
			const script = `export PI_CODEX_WEBSOCKET_PING_INTERVAL_MS="${PI_CODEX_WEBSOCKET_PING_INTERVAL_MS:-0}"
export PI_CODEX_WEBSOCKET_MAX_IDLE_REUSE_MS="${PI_CODEX_WEBSOCKET_MAX_IDLE_REUSE_MS:-$1}"
shift
exec "$@"`
			command = append([]string{"/bin/sh", "-c", script, "sh", strconv.FormatInt(idle, 10)}, command...)
		}
	}
	return &agentCommand{run: run, profile: profile, adapter: adapter, command: command, protect: protect, managed: managed}, nil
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
	// err is what an open returns for; startErr is startKept's, after which
	// an open runs the adapter without a keeper.
	err, startErr error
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
		a, err := d.agentCommand(ctx, entry.runID, cid)
		if err == nil {
			err = d.restoreHome(ctx, entry)
		}
		if err != nil {
			k.err = err
			return
		}
		k.exec, k.keeper, k.bridge, k.startErr = d.startKept(ctx, entry, a.managed, cid, a.adapter[0], a.command, a.protect)
	}()
}

func (d *acpDriver) takeKeeperAhead(run domain.RunID) *keeperAhead {
	d.mu.Lock()
	defer d.mu.Unlock()
	k := d.ahead[run]
	delete(d.ahead, run)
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
