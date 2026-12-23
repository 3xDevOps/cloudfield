package codexapp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	// sqliteDir is where a session VM mounts Codex's own database disk
	// (harness.Profile.VMState).
	sqliteDir = ".codex/vm-sqlite"
	// prepareWait is most of the minute a start has: on a busy host the time
	// goes to loading Codex, which the start that follows finds loaded.
	prepareWait = 40 * time.Second
	// ReadsSaved is what a Codex that does not answer may be doing.
	ReadsSaved = "a Codex whose database is new reads every conversation saved in ~/.codex/sessions before it answers"
)

// PrepareCommand is argv, a Codex ACP adapter's command, after server, the
// staged server binary's path, prepares Codex's databases. The adapter starts
// even when that fails, as it does in a sandbox whose binary has no
// codex-prepare and prints its usage; one with a state database is not asked.
func PrepareCommand(server string, argv []string) []string {
	return append([]string{"/bin/sh", "-c", `ls "$CODEX_SQLITE_HOME"/state_*.sqlite >/dev/null 2>&1 || "$1" codex-prepare; shift; exec "$@"`, "sh", server}, argv...)
}

// Prepare is the codex-prepare command: it prepares the databases of the
// Codex that codex-acp starts.
func Prepare(ctx context.Context) error {
	exe := os.Getenv("CODEX_PATH")
	if exe == "" {
		exe = "codex"
	}
	return prepare(ctx, exe)
}

// prepare fills the empty database directory of a new session VM. A Codex
// without a state database reads every conversation in ~/.codex/sessions
// before it answers its first request, which takes minutes in a home with
// many. It keeps the database of an empty home as complete, and finds a
// conversation missing from it by its file when one is resumed. So exe runs
// once against an empty home, without a login.
func prepare(ctx context.Context, exe string) error {
	dir := os.Getenv("CODEX_SQLITE_HOME")
	// A directory the workspace chose may be shared with other sessions.
	if dir == "" || dir != filepath.Join(os.Getenv("HOME"), sqliteDir) {
		return nil
	}
	if state, err := filepath.Glob(filepath.Join(dir, "state_*.sqlite")); err != nil || len(state) > 0 {
		return err
	}
	work := filepath.Join(dir, ".prepare")
	if err := os.RemoveAll(work); err != nil {
		return fmt.Errorf("prepare Codex's databases: %w", err)
	}
	defer func() { _ = os.RemoveAll(work) }()
	made := filepath.Join(work, "sqlite")
	for _, d := range []string{made, filepath.Join(work, ".codex")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("prepare Codex's databases: %w", err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, prepareWait)
	defer cancel()
	if err := initializeOnce(ctx, exe, work, made); err != nil {
		return fmt.Errorf("prepare Codex's databases: %w", err)
	}
	return keepDatabases(made, dir)
}

// initializeOnce runs exe's app-server in home until it answers initialize.
func initializeOnce(ctx context.Context, exe, home, sqlite string) error {
	cmd := exec.CommandContext(ctx, exe, "app-server")
	cmd.Dir = home
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CODEX_HOME=" + filepath.Join(home, ".codex"), "CODEX_SQLITE_HOME=" + sqlite}
	cmd.SysProcAttr = serverAttr()
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	// Its parent-death signal fires when the thread that started it ends.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	_, werr := io.WriteString(stdin, `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"cloudfield","version":"1"}}}`+"\n")
	_, rerr := bufio.NewReader(stdout).ReadString('\n')
	_ = stdin.Close()
	_, _ = io.Copy(io.Discard, stdout)
	err = cmd.Wait()
	if ctx.Err() != nil {
		return fmt.Errorf("the app-server did not finish within %s: %w", prepareWait, ctx.Err())
	}
	if err = errors.Join(werr, rerr, err); err != nil {
		return fmt.Errorf("%w: %s", err, tail([]byte(stderr.String())))
	}
	return nil
}

// keepDatabases moves the databases in from to dir, the state database last:
// it is the one that marks dir as prepared.
func keepDatabases(from, dir string) error {
	files, err := filepath.Glob(filepath.Join(from, "*.sqlite*"))
	if err != nil {
		return err
	}
	var state string
	for _, f := range files {
		name := filepath.Base(f)
		if strings.HasPrefix(name, "state_") && strings.HasSuffix(name, ".sqlite") {
			state = name
			continue
		}
		if err = os.Rename(f, filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("keep Codex's databases: %w", err)
		}
	}
	if state == "" {
		return errors.New("keep Codex's databases: the app-server made no state database")
	}
	if err = os.Rename(filepath.Join(from, state), filepath.Join(dir, state)); err != nil {
		return fmt.Errorf("keep Codex's databases: %w", err)
	}
	return nil
}
