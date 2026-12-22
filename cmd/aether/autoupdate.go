package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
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
const rerunEnv = "AETHER_AUTO_UPDATE_RERUN"

const updateLockWait = 2 * time.Minute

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
	if !protocol.IsUpgradeRequired(err) || isRerun || autoUpdateTried || unrepeatable || protocol.Served() || !mayAutoUpdate() {
		return err
	}
	autoUpdateTried = true
	uerr := updateAndRerun()
	var done exitCode
	if errors.As(uerr, &done) {
		return done
	}
	_, _ = fmt.Fprintf(os.Stderr, autoUpdateFailedLine, cli.SelfCommand(), printableLines(uerr.Error()))
	return err
}

// mayAutoUpdate is false for a build that is no release, a CLI an app
// installs, and one with aether-server beside it, whose update is the
// server's.
func mayAutoUpdate() bool {
	if !selfupdate.ValidTag(version.Version) || envname.Getenv(selfupdate.PackagedEnv) != "" || cli.AutoUpdateOffEnv() != "" {
		return false
	}
	cfg, err := cli.Saved()
	if err != nil || !cfg.AutoUpdates() {
		return false
	}
	self, err := executablePath()
	return err == nil && !selfupdate.ServerBeside(self)
}

// updateAndRerun replaces this binary with the linked server's release and
// runs this process's command line on it. It returns an exitCode when the
// person must run the command again, and any other error when no new client
// took over.
func updateAndRerun() error {
	self, err := executablePath()
	if err != nil {
		return err
	}
	if err = selfupdate.CheckWritable(filepath.Dir(self)); err != nil {
		return err
	}
	if err = selfupdate.CheckSoleOwner(self); err != nil {
		return err
	}
	unlock, err := selfupdate.Lock(self, updateLockWait)
	if err != nil {
		return err
	}
	unlock = sync.OnceFunc(unlock)
	defer unlock()
	installed, restore, err := installServerRelease(self)
	if err != nil {
		return err
	}
	if stdinRead.Load() {
		selfupdate.RemoveKept(self)
		_, _ = fmt.Fprintf(os.Stderr, autoUpdateAgainLine, cli.SelfCommand(), installed)
		return exitCode(1)
	}
	_, _ = fmt.Fprintf(os.Stderr, autoUpdatedLine, cli.SelfCommand(), version.Version, installed)
	err = rerun(self, unlock)
	if restore == nil {
		return err
	}
	if rerr := restore(); rerr != nil {
		return fmt.Errorf("%w; putting %s back failed: %w", err, version.Version, rerr)
	}
	return fmt.Errorf("%w; %s was put back", err, version.Version)
}

// installServerRelease replaces the binary at self with the linked server's
// release and returns that version, with the way back. When another process
// already installed one as new, it replaces nothing and restore is nil.
func installServerRelease(self string) (installed string, restore func() error, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	server := probeLinkedServer(ctx)
	if !server.reachable {
		return "", nil, errors.New("the linked server did not say which release it runs")
	}
	tag := matchServer(server)
	if tag == "" {
		return "", nil, fmt.Errorf("the linked server runs %s, which is not a release newer than %s", server.version, version.Version)
	}
	installed, behind, err := selfupdate.InstalledBehind(ctx, releaseBase, self, tag)
	if err != nil {
		return "", nil, err
	}
	if installed != version.Version && !behind {
		return installed, nil, nil
	}
	if restore, err = selfupdate.UpdateStarted(ctx, releaseBase, tag); err != nil {
		return "", nil, err
	}
	_ = linkBinaries([]string{self})
	return tag, restore, nil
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
