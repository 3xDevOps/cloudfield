package helper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

const (
	// ignoredAside, on a checkout's disk beside the checkout, holds the
	// ignored files it was kept for while the setup script runs
	// (engineering/vm-guest.md#files-kept-from-setup). The session sees no
	// path to it.
	ignoredAside = "ignored-aside"
	// returnIgnoredArg runs the helper's binary to put them back: PID 1
	// reaps every child, so it cannot wait for the git that asks.
	returnIgnoredArg = "return-ignored"
)

// returnIgnored prints what came back under another name.
func returnIgnored() error {
	cmdline, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return err
	}
	cfg, err := guest.ParseCmdline(string(cmdline))
	if err != nil {
		return err
	}
	var errs []error
	for _, m := range cfg.Checkouts {
		moved, err := returnIgnoredTo(context.Background(), filepath.Join(disksDir, m.Key), m.Target)
		for _, line := range moved {
			fmt.Println(line)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("checkout %s: %w", m.Key, err))
		}
	}
	return errors.Join(errs...)
}

// setIgnoredAside moves the paths ignored out of the checkout on disk,
// which the session sees at target. It first puts back what an earlier boot
// left aside.
func setIgnoredAside(ctx context.Context, disk, target string, ignored []string) error {
	aside := filepath.Join(disk, ignoredAside)
	if _, err := returnIgnoredTo(ctx, disk, target); err != nil {
		return err
	}
	if len(ignored) == 0 {
		// The session has run since the last boot that named some.
		return gitengine.ForgetPlaces(aside)
	}
	return gitengine.SetIgnoredAside(filepath.Join(disk, gitengine.PreparedDir), aside, ignored, trackedAt(ctx, target))
}

// returnIgnoredTo moves within disk, as no rename crosses two mounts of
// it; git runs at target, which the checkout's owner can reach.
func returnIgnoredTo(ctx context.Context, disk, target string) (moved []string, err error) {
	return gitengine.ReturnIgnored(filepath.Join(disk, gitengine.PreparedDir), filepath.Join(disk, ignoredAside), trackedAt(ctx, target))
}

func trackedAt(ctx context.Context, target string) gitengine.TrackedFiles {
	return func(names ...string) (string, error) {
		return ownerGitOutput(ctx, target, nil, gitengine.TrackedArgs(names...)...)
	}
}

// runReturnIgnored answers with what returnIgnored printed: a line for each
// path that came back under another name, quoted.
func runReturnIgnored(procs *processes, checkouts []guest.CheckoutMount) (moved []string, err error) {
	if !slices.ContainsFunc(checkouts, func(m guest.CheckoutMount) bool {
		_, statErr := os.Lstat(filepath.Join(disksDir, m.Key, ignoredAside))
		return statErr == nil
	}) {
		return nil, nil
	}
	p, err := procs.spawn(spawnSpec{ProcessSpec: guest.ProcessSpec{
		ID: returnIgnoredArg, Argv: []string{"/proc/self/exe", "guest", returnIgnoredArg}, Env: []string{"PATH=" + defaultPath},
	}})
	if err != nil {
		return nil, fmt.Errorf("put the kept ignored files back: %w", err)
	}
	<-p.done
	p.stdout.waitClosed()
	p.stderr.waitClosed()
	lines, _ := p.stdout.last(guest.SetupOutputLimit)
	moved = slices.DeleteFunc(strings.Split(string(lines), "\n"), func(line string) bool { return line == "" })
	if p.code != 0 {
		out, _ := p.stderr.last(guest.SetupOutputLimit)
		return moved, fmt.Errorf("put the kept ignored files back: exit %d: %s", p.code, strings.TrimSpace(string(out)))
	}
	return moved, nil
}
