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

	"github.com/3xDevOps/cloudfield/internal/hostfreeze"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
)

// hostFreezeGroupCmd is `host freeze-group`, which the freeze timer runs
// when `host serve` stopped answering and the sleep hook runs before a
// suspend.
func hostFreezeGroupCmd(args []string) error {
	fset := flag.NewFlagSet("host freeze-group", flag.ExitOnError)
	dataDir := fset.String("data-dir", server.DefaultDataDir, "this machine's host data directory")
	reason := fset.String("reason", "timer", "timer: retry a freeze it cannot confirm, the VMs fenced meanwhile; sleep: freeze and fence at once, before a suspend")
	if err := fset.Parse(args); err != nil {
		return err
	}
	if fset.NArg() != 0 || (*reason != "timer" && *reason != "sleep") {
		return errors.New("usage: cloudfield-server host freeze-group [--data-dir <dir>] [--reason timer|sleep]")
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
	return f.TimerFreeze(context.Background())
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
	changed, err := serversetup.InstallHostFreezeUnits(dir)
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
	if err := f.LoadHolds(); err != nil {
		return err
	}
	return hostlink.Serve(ctx, dir, 0, hostlink.ServeOptions{Guard: f})
}

// underHostService says whether this process runs in the cgroup systemd
// gives aether-host.service.
func underHostService() bool {
	b, err := os.ReadFile("/proc/self/cgroup")
	return err == nil && strings.Contains(string(b), "/"+serversetup.HostServiceName+".service\n")
}
