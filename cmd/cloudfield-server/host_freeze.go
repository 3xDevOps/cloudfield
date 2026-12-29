package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/hostfreeze"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
)

// hostFreezeGroupCmd is `host freeze-group`, which the freeze service runs
// when `host serve` stopped and the sleep hook runs before a suspend.
func hostFreezeGroupCmd(args []string) error {
	fset := flag.NewFlagSet("host freeze-group", flag.ExitOnError)
	dataDir := fset.String("data-dir", server.DefaultDataDir, "this machine's host data directory")
	reason := fset.String("reason", "stopped", "stopped: retry a freeze it cannot confirm, the VMs fenced meanwhile; sleep: freeze and fence at once, before a suspend")
	if err := fset.Parse(args); err != nil {
		return err
	}
	if fset.NArg() != 0 || (*reason != "stopped" && *reason != "sleep") {
		return errors.New(named("usage: cloudfield-server host freeze-group [--data-dir <dir>] [--reason stopped|sleep]"))
	}
	dir, err := filepath.Abs(*dataDir)
	if err != nil {
		return err
	}
	f, err := hostfreeze.New(dir)
	if err != nil {
		return err
	}
	if *reason == "sleep" {
		return f.SleepFreeze(context.Background())
	}
	return f.StoppedFreeze(context.Background())
}

// hostServe keeps the link and runs the sessions of the server this machine
// joined, or, on a machine that joined with --bare-vms, its bare VMs, with
// the VMs frozen until the primary thaws them. Only cloudfield-host.service runs VMs; run any
// other way, as the integration tests run it beside a server, it only
// links and freezes nothing.
func hostServe(ctx context.Context, dir string) error {
	if !underHostService() {
		slog.Warn("host serve: not run by " + serversetup.HostServiceName + ".service, so this machine runs no session VMs and freezes none")
		return hostlink.Serve(ctx, dir, 0, hostlink.ServeOptions{})
	}
	f, err := hostfreeze.New(dir)
	if err != nil {
		return err
	}
	changed, err := serversetup.InstallHostUnits(dir, func() error {
		_, stopErr := runSystemctl(ctx, "stop", serversetup.RetiredHostFreezeTimer)
		return stopErr
	})
	if err != nil {
		return err
	}
	if err = reloadUnits(ctx, changed, runSystemctl); err != nil {
		return err
	}
	if err = f.Start(ctx); err != nil {
		return err
	}
	// systemd gives the watchdog to a process it starts, so one started
	// under an earlier release's unit exits, frozen, and Restart= starts
	// it again under the unit just written.
	if os.Getenv("WATCHDOG_USEC") == "" {
		return fmt.Errorf("%s.service runs host serve without its watchdog; exiting so systemd starts it again under %s", serversetup.HostServiceName, serversetup.HostUnitPath)
	}
	if err = checkServiceWatchdogs(ctx, runSystemctl); err != nil {
		return err
	}
	if err = f.LoadHolds(); err != nil {
		return err
	}
	go f.FeedWhileFrozen(ctx)
	link, err := hostlink.ReadLink(dir)
	if err != nil {
		return err
	}
	if !link.BareVMs {
		return hostOwnServe(ctx, dir, f)
	}
	opts, closeCalls, startErr := hostEngine(ctx, dir, f)
	if startErr != nil {
		return startErr
	}
	return errors.Join(hostlink.Serve(ctx, dir, 0, opts), closeCalls())
}

// systemctlFunc runs systemctl and returns what it printed; tests
// replace runSystemctl.
type systemctlFunc func(ctx context.Context, args ...string) (string, error)

func runSystemctl(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "systemctl", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// reloadUnits reloads systemd when this start changed the host's unit
// files or systemd says it has not loaded them: asked of systemd, so a
// start that wrote them and died before the reload is reloaded by the
// next.
func reloadUnits(ctx context.Context, changed bool, systemctl systemctlFunc) error {
	if !changed {
		out, err := systemctl(ctx, "show", "--property=NeedDaemonReload", "--value", serversetup.HostServiceName+".service", serversetup.HostFreezeService)
		if err != nil {
			return err
		}
		changed = strings.Contains(out, "yes")
	}
	if !changed {
		return nil
	}
	_, err := systemctl(ctx, "daemon-reload")
	return err
}

// checkServiceWatchdogs refuses a machine whose systemd ignores service
// watchdogs (`systemctl service-watchdogs no`, or
// systemd.service_watchdogs=0 on the kernel command line): it still gives
// WATCHDOG_USEC, but nothing freezes the VMs when the link is lost.
func checkServiceWatchdogs(ctx context.Context, systemctl systemctlFunc) error {
	out, err := systemctl(ctx, "service-watchdogs")
	if err != nil {
		return err
	}
	if state := strings.TrimSpace(out); state != "yes" {
		return fmt.Errorf("systemd's service watchdogs are off (systemctl service-watchdogs: %s), so nothing would freeze the session VMs when this host loses its primary; turn them on with: sudo systemctl service-watchdogs yes", state)
	}
	return nil
}

// underHostService says whether this process runs in the cgroup systemd
// gives cloudfield-host.service.
func underHostService() bool {
	b, err := os.ReadFile("/proc/self/cgroup")
	return err == nil && strings.Contains(string(b), "/"+serversetup.HostServiceName+".service\n")
}
