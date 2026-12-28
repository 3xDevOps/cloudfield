package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"time"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// What an automatic update prints to stderr, each after the command's name.
const (
	autoUpdatedLine      = "%s: updated %s to %s\n"
	autoUpdateFailedLine = "%s: automatic update failed: %s\n"
	autoUpdateAgainLine  = "%s: updated to %s; run the command again\n"
)

// rerunEnv marks the process an automatic update started, which never
// updates again. It holds the id of the process that updated: exec keeps
// that id, and on Windows it is the parent's. A value from anywhere else,
// such as a workspace variable, does not count.
const rerunEnv = "CLOUDFIELD_AUTO_UPDATE_RERUN"

var (
	isRerun         bool
	autoUpdateTried bool
	// unrepeatable is set by a command that did something a second run
	// cannot do again.
	unrepeatable bool

	releaseBase = "https://github.com/" + selfupdate.Repo
)

// takeRerunMark reads the mark and clears it, so no process this one starts
// inherits it.
func takeRerunMark() bool {
	updated := os.Getpid()
	if runtime.GOOS == "windows" {
		updated = os.Getppid()
	}
	marked := envname.Getenv(rerunEnv) == strconv.Itoa(updated)
	for _, name := range envname.Names(rerunEnv) {
		_ = os.Unsetenv(name)
	}
	return marked
}

// autoUpdate acts on err when it is the server's refusal of this client as
// too old: it installs the server's release and runs the same command line
// again, which on success does not return. Otherwise it returns err, after
// printing why an update it tried failed.
func autoUpdate(err error) error {
	if !protocol.IsUpgradeRequired(err) || isRerun || autoUpdateTried || unrepeatable || protocol.Served() {
		return err
	}
	self, uerr := cli.AutoUpdateAllowed()
	if errors.Is(uerr, cli.ErrAutoUpdateOff) {
		return err
	}
	autoUpdateTried = true
	if uerr == nil {
		uerr = updateAndRerun(self)
	}
	var done exitCode
	if errors.As(uerr, &done) {
		return done
	}
	_, _ = fmt.Fprintf(os.Stderr, autoUpdateFailedLine, cli.SelfCommand(), printableLines(uerr.Error()))
	return err
}

// updateAndRerun replaces the binary at self with the linked server's
// release and runs this process's command line on it. It returns an exitCode
// when the person must run the command again, and any other error when no
// new client took over.
func updateAndRerun(self string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	server := probeLinkedServer(ctx)
	if !server.reachable {
		return errors.New("the linked server did not say which release it runs")
	}
	tag := matchServer(server)
	if tag == "" {
		return fmt.Errorf("the linked server runs %s, which is not a release newer than %s", server.version, version.Version)
	}
	got, err := selfupdate.InstallAutomatic(ctx, releaseBase, self, tag)
	if err != nil {
		return err
	}
	defer got.Unlock()
	if stdinRead.Load() {
		selfupdate.RemoveKept(self)
		_, _ = fmt.Fprintf(os.Stderr, autoUpdateAgainLine, cli.SelfCommand(), got.Version)
		return exitCode(1)
	}
	_, _ = fmt.Fprintf(os.Stderr, autoUpdatedLine, cli.SelfCommand(), version.Version, got.Version)
	err = rerun(self, got.Unlock)
	if got.Restore == nil {
		return err
	}
	if rerr := got.Restore(); rerr != nil {
		return fmt.Errorf("%w; putting %s back failed: %w", err, version.Version, rerr)
	}
	return fmt.Errorf("%w; %s was put back", err, version.Version)
}

// rerun runs this process's command line on the binary at self, and calls
// started once a child has. It returns only when that could not start.
func rerun(self string, started func()) error {
	env := append(os.Environ(), rerunEnv+"="+strconv.Itoa(os.Getpid()))
	if runtime.GOOS != "windows" {
		return fmt.Errorf("start %s: %w", self, execProcess(self, os.Args, env))
	}
	cmd := exec.Command(self, os.Args[1:]...)
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = env, os.Stdin, os.Stdout, os.Stderr
	// Ctrl-C reaches both processes; the child decides what it does.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", self, err)
	}
	started()
	_ = cmd.Wait()
	os.Exit(cmd.ProcessState.ExitCode())
	return nil
}

func setAutoUpdate(value string) error {
	if value != "on" && value != "off" {
		return fmt.Errorf("--auto must be on or off, not %q", value)
	}
	cfg, err := cli.Load()
	if err != nil {
		return err
	}
	cfg.AutoUpdate = value
	if err = cli.Save(cfg); err != nil {
		return err
	}
	printAutoUpdate()
	return nil
}

func printAutoUpdate() {
	cfg, err := cli.Saved()
	switch name := cli.AutoUpdateOffEnv(); {
	case name != "":
		fmt.Printf("automatic updates are off: %s is set\n", name)
	case err != nil:
		fmt.Printf("automatic updates are off: %v\n", err)
	case cfg.AutoUpdates():
		fmt.Println("automatic updates are on")
	default:
		fmt.Println("automatic updates are off")
	}
}
