package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/hostfreeze"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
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
		return errors.New("usage: cloudfield-server host freeze-group [--data-dir <dir>] [--reason stopped|sleep]")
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

// hostServe keeps the link with the session VMs frozen until the
// primary thaws them on it. Only aether-host.service runs VMs; run any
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
	if err = stopRetiredFreezeTimer(ctx); err != nil {
		return err
	}
	changed, err := serversetup.InstallHostUnits(dir)
	if err != nil {
		return err
	}
	if changed {
		if out, err := exec.CommandContext(ctx, "systemctl", "daemon-reload").CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl daemon-reload: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	if err := f.Start(ctx); err != nil {
		return err
	}
	// systemd gives the watchdog to a process it starts, so one started
	// under an earlier release's unit exits, frozen, and Restart= starts
	// it again under the unit just written.
	if os.Getenv("WATCHDOG_USEC") == "" {
		return fmt.Errorf("%s.service runs host serve without its watchdog; exiting so systemd starts it again under %s", serversetup.HostServiceName, serversetup.HostUnitPath)
	}
	if err := f.LoadHolds(); err != nil {
		return err
	}
	go f.FeedWhileFrozen(ctx)
	return hostlink.Serve(ctx, dir, 0, hostlink.ServeOptions{Guard: f})
}

// stopRetiredFreezeTimer stops an earlier release's freeze timer while its
// file is there: once the file is gone, systemd no longer loads it.
func stopRetiredFreezeTimer(ctx context.Context) error {
	path := filepath.Join(filepath.Dir(serversetup.HostUnitPath), serversetup.RetiredHostFreezeTimer)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, "systemctl", "stop", serversetup.RetiredHostFreezeTimer).CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl stop %s: %w: %s", serversetup.RetiredHostFreezeTimer, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// underHostService says whether this process runs in the cgroup systemd
// gives aether-host.service.
func underHostService() bool {
	b, err := os.ReadFile("/proc/self/cgroup")
	return err == nil && strings.Contains(string(b), "/"+serversetup.HostServiceName+".service\n")
}
