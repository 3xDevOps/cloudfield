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
// updates again.
const rerunEnv = "AETHER_AUTO_UPDATE_RERUN"

const updateLockWait = 2 * time.Minute

var (
	isRerun         bool
	autoUpdateTried bool
	// stdinRead is set by a command that reads standard input before its
	// first call to the server: a re-run would find it empty.
	stdinRead bool
	// unrepeatable is set by a command that did something a second run
	// cannot do again.
	unrepeatable bool

	releaseBase = "https://github.com/" + selfupdate.Repo
)

// autoUpdate acts on err when it is the server's refusal of this client as
// too old: it installs the server's release and runs the same command line
// again, which on success does not return. Otherwise it returns err, after
// printing why an update it tried failed.
func autoUpdate(err error) error {
	if !protocol.IsUpgradeRequired(err) || isRerun || autoUpdateTried || unrepeatable || protocol.Served() || !mayAutoUpdate() {
		return err
	}
	autoUpdateTried = true
	self, installed, uerr := installServerRelease()
	if uerr == nil {
		if stdinRead {
			_, _ = fmt.Fprintf(os.Stderr, autoUpdateAgainLine, cli.SelfCommand(), installed)
			return exitCode(1)
		}
		_, _ = fmt.Fprintf(os.Stderr, autoUpdatedLine, cli.SelfCommand(), version.Version, installed)
		uerr = rerun(self)
	}
	_, _ = fmt.Fprintf(os.Stderr, autoUpdateFailedLine, cli.SelfCommand(), printableLines(uerr.Error()))
	return err
}

// mayAutoUpdate is false for a build that is no release, a CLI an app
// installs, and one with aether-server beside it, whose update is the
// server's.
func mayAutoUpdate() bool {
	if !selfupdate.ValidTag(version.Version) || envname.Getenv(selfupdate.PackagedEnv) != "" || autoUpdateOffEnv() != "" {
		return false
	}
	cfg, err := cli.Saved()
	if err != nil || !cfg.AutoUpdates() {
		return false
	}
	self, err := executablePath()
	if err != nil {
		return false
	}
	_, server := selfupdate.Beside(self, "aether-server")
	return !server
}

// autoUpdateOffEnv is the set variable that turns automatic updates off,
// empty when there is none.
func autoUpdateOffEnv() string {
	for _, name := range []string{cli.NoAutoUpdateEnv, selfupdate.OptOutEnv} {
		if envname.Getenv(name) != "" {
			return envname.SetName(os.Getenv, name)
		}
	}
	return ""
}

// installServerRelease replaces this binary with the linked server's
// release, unless another process just did, and returns the binary's path
// and the version now there.
func installServerRelease() (self, installed string, err error) {
	if self, err = executablePath(); err != nil {
		return "", "", err
	}
	if err = selfupdate.CheckWritable(filepath.Dir(self)); err != nil {
		return "", "", err
	}
	if err = selfupdate.CheckSoleOwner(self); err != nil {
		return "", "", err
	}
	unlock, err := selfupdate.Lock(updateLockWait)
	if err != nil {
		return "", "", err
	}
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	server := probeLinkedServer(ctx)
	if !server.reachable {
		return "", "", errors.New("the linked server did not say which release it runs")
	}
	tag := matchServer(server)
	if tag == "" {
		return "", "", fmt.Errorf("the linked server runs %s, which is not a release newer than %s", server.version, version.Version)
	}
	if got, verr := selfupdate.ReportedVersion(self); verr == nil && got != version.Version && !selfupdate.Behind(got, tag) {
		return self, got, nil
	}
	if err = selfupdate.RefuseDowngrade(ctx, releaseBase, tag); err != nil {
		return "", "", err
	}
	replaced, err := selfupdate.UpdateStarted(ctx, releaseBase, tag)
	if err != nil {
		return "", "", err
	}
	_ = linkBinaries(replaced)
	return self, tag, nil
}

// rerun runs this process's command line on the binary at self. It returns
// only when that could not start.
func rerun(self string) error {
	env := append(os.Environ(), rerunEnv+"=1")
	if runtime.GOOS != "windows" {
		return fmt.Errorf("start %s: %w", self, execProcess(self, os.Args, env))
	}
	// Ctrl-C reaches both processes; the child decides what it does.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	cmd := exec.Command(self, os.Args[1:]...)
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = env, os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	if cmd.ProcessState == nil {
		return fmt.Errorf("start %s: %w", self, err)
	}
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
	switch name := autoUpdateOffEnv(); {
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
