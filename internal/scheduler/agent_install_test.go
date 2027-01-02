package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// installTerminal is the terminal an install command runs on; run writes its
// output and returns its exit code.
type installTerminal struct {
	*io.PipeReader
	input io.WriteCloser
}

func (a installTerminal) Stdin() io.WriteCloser                  { return a.input }
func (a installTerminal) Stdout() io.Reader                      { return a.PipeReader }
func (installTerminal) Stderr() io.Reader                        { return strings.NewReader("") }
func (installTerminal) Resize(context.Context, uint, uint) error { return nil }

func runInstalls(run func(command string, out io.Writer) int) func(context.Context, runtime.ID, []string, string, uint, uint) (runtime.Attachment, error) {
	return func(_ context.Context, _ runtime.ID, argv []string, _ string, _, _ uint) (runtime.Attachment, error) {
		r, w := io.Pipe()
		go func() {
			code := run(argv[len(argv)-2], w)
			_, _ = fmt.Fprintf(w, "\x1b]%s;%d\a", argv[len(argv)-1], code)
			_ = w.Close()
		}()
		return installTerminal{PipeReader: r}, nil
	}
}

func TestInstallAgentHoldsTheGuardPastADroppedRequest(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	started, release := make(chan struct{}), make(chan struct{})
	e.rt.execTTYHook = runInstalls(func(command string, out io.Writer) int {
		if command == "install-it" {
			close(started)
			<-release
		}
		_, _ = io.WriteString(out, "installed\n")
		return 0
	})
	request, drop := context.WithCancel(t.Context())
	type result struct {
		tail string
		err  error
	}
	first := make(chan result, 1)
	go func() {
		tail, _, err := e.sched.InstallAgent(request, e.member.ID, harness.Profile{}, "install-it")
		first <- result{tail, err}
	}()
	<-started
	drop()

	if _, _, err := e.sched.InstallAgent(t.Context(), e.member.ID, harness.Profile{}, "install-again"); !errors.Is(err, ErrAgentInstallRunning) {
		t.Fatalf("second install while the first sessions: error = %v, want %v", err, ErrAgentInstallRunning)
	}
	close(release)
	got := <-first
	if got.err != nil || got.tail != "installed" {
		t.Fatalf("first install = (%q, %v), want its output after the request dropped", got.tail, got.err)
	}
	if _, _, err := e.sched.InstallAgent(t.Context(), e.member.ID, harness.Profile{}, "install-again"); err != nil {
		t.Fatalf("install after the first finished: %v", err)
	}
}

func installHomeEnv(t *testing.T) (e *testEnv, rt *updateRuntime, installStarted, releaseInstall chan struct{}) {
	t.Helper()
	e, rt, _ = newUpdateEnv(t, nil)
	installInHome(t, e, "claude")
	installStarted, releaseInstall = make(chan struct{}, 1), make(chan struct{})
	rt.execTTYHook = runInstalls(func(_ string, out io.Writer) int {
		installStarted <- struct{}{}
		<-releaseInstall
		_, _ = io.WriteString(out, "installed\n")
		return 0
	})
	update := rt.execHandler
	rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		switch {
		case len(argv) == 3 && argv[0] == "/bin/sh", len(argv) == 2 && argv[1] == "--version":
			return update(id, argv)
		}
		return 0, "", nil
	}
	return e, rt, installStarted, releaseInstall
}

func TestInstallAgentWaitsForTheHarnessUpdateInItsHome(t *testing.T) {
	t.Parallel()
	e, rt, installStarted, releaseInstall := installHomeEnv(t)
	close(releaseInstall)
	rt.release = make(chan struct{})
	launch := launchAsync(t.Context(), e)
	<-rt.started

	installed := make(chan error, 1)
	go func() {
		_, _, err := e.sched.InstallAgent(t.Context(), e.member.ID, harness.Profile{}, "install-it")
		installed <- err
	}()
	select {
	case <-installStarted:
		t.Fatal("agent install ran while the harness update wrote into the same home")
	case <-time.After(200 * time.Millisecond):
	}
	rt.releaseUpdate()
	if err := <-installed; err != nil {
		t.Fatalf("install after the update finished: %v", err)
	}
	if got := awaitLaunch(t, launch); got.err != nil {
		t.Fatalf("Launch: %v", got.err)
	}
}

func TestHarnessUpdateSkipsAHomeAnAgentInstallHolds(t *testing.T) {
	t.Parallel()
	e, rt, installStarted, releaseInstall := installHomeEnv(t)
	installed := make(chan error, 1)
	go func() {
		_, _, err := e.sched.InstallAgent(t.Context(), e.member.ID, harness.Profile{}, "install-it")
		installed <- err
	}()
	<-installStarted

	launchNotes(t, e, "claude", domain.LaunchTUI)
	if n := len(rt.updates()); n != 0 {
		t.Fatalf("update containers while an agent install held the home = %d, want 0", n)
	}
	close(releaseInstall)
	if err := <-installed; err != nil {
		t.Fatalf("install: %v", err)
	}
	launchNotes(t, e, "claude", domain.LaunchTUI)
	if n := len(rt.updates()); n != 1 {
		t.Fatalf("update containers after the install finished = %d, want 1", n)
	}
}

func TestRemoveAgentDeletesTheLinkNotItsTarget(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, ".local", "share", "claude", "versions", "1.0")
	bin := filepath.Join(home, ".local", "bin")
	for _, dir := range []string{filepath.Dir(target), bin} {
		if err = os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(target, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(target, filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}

	removed, err := e.sched.RemoveAgent(t.Context(), e.member.ID, []string{"claude", "claude-agent-acp"})
	if err != nil || !slices.Equal(removed, []string{"~/.local/bin/claude"}) {
		t.Fatalf("RemoveAgent = %v, %v; want only the link that existed", removed, err)
	}
	if _, err = os.Lstat(filepath.Join(bin, "claude")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("link after removal: %v, want it gone", err)
	}
	if _, err = os.Stat(target); err != nil {
		t.Fatalf("link target after removal: %v, want it kept", err)
	}
	if removed, err = e.sched.RemoveAgent(t.Context(), e.member.ID, []string{"claude"}); err != nil || len(removed) != 0 {
		t.Fatalf("second RemoveAgent = %v, %v; want nothing removed", removed, err)
	}
}

func TestRemoveAgentIsRefusedWhileAnInstallRuns(t *testing.T) {
	t.Parallel()
	e, _, installStarted, releaseInstall := installHomeEnv(t)
	installed := make(chan error, 1)
	go func() {
		_, _, err := e.sched.InstallAgent(t.Context(), e.member.ID, harness.Profile{}, "install-it")
		installed <- err
	}()
	<-installStarted

	if _, err := e.sched.RemoveAgent(t.Context(), e.member.ID, []string{"claude"}); !errors.Is(err, ErrAgentInstallRunning) {
		t.Fatalf("RemoveAgent during an install: error = %v, want %v", err, ErrAgentInstallRunning)
	}
	close(releaseInstall)
	if err := <-installed; err != nil {
		t.Fatalf("install: %v", err)
	}
	if removed, err := e.sched.RemoveAgent(t.Context(), e.member.ID, []string{"claude"}); err != nil || len(removed) != 1 {
		t.Fatalf("RemoveAgent after the install: %v, %v; want the claude link removed and the guard released", removed, err)
	}
}

func TestAgentInstallOutputFollowsTheInstall(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	if got := e.sched.AgentInstallOutput(e.member.ID, 0, ""); got != (protocol.AgentInstallOutputResult{}) {
		t.Fatalf("output before any install = %+v, want none", got)
	}
	step := make(chan struct{})
	e.rt.execTTYHook = runInstalls(func(_ string, out io.Writer) int {
		_, _ = io.WriteString(out, "fetching \xe2\x96")
		step <- struct{}{}
		<-step
		_, _ = io.WriteString(out, "\x88\r\x1b[Kfailed\n")
		return 7
	})
	type result struct {
		tail string
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		tail, code, err := e.sched.InstallAgent(t.Context(), e.member.ID, harness.Profile{Name: "codex"}, "install-it")
		done <- result{tail, code, err}
	}()
	<-step
	running := e.sched.AgentInstallOutput(e.member.ID, 0, "")
	for running.Offset == 0 {
		time.Sleep(time.Millisecond)
		running = e.sched.AgentInstallOutput(e.member.ID, 0, "")
	}
	if !running.Running || running.Name != "codex" || running.Command != "install-it" || running.Phase != protocol.AgentInstallInstalling ||
		running.StartedAt == "" || running.Output != "fetching " {
		t.Fatalf("output of the running install = %+v, want it without the cut character", running)
	}
	if other := e.sched.AgentInstallOutput("someone-else", 0, ""); other.Name != "" {
		t.Fatalf("another member reads %+v", other)
	}
	step <- struct{}{}
	if got := <-done; got.err != nil || got.code != 7 || got.tail != "failed" {
		t.Fatalf("InstallAgent = %+v, want the line as a terminal leaves it and exit 7", got)
	}
	ended := e.sched.AgentInstallOutput(e.member.ID, running.Offset, running.StartedAt)
	if ended.Running || ended.EndedAt == "" || ended.Error != "the install command exited 7" || ended.Start != running.Offset || ended.Output != "█\r\x1b[Kfailed\n" {
		t.Fatalf("output of the ended install = %+v", ended)
	}
	if past := e.sched.AgentInstallOutput(e.member.ID, ended.Offset+1, ""); past.Start != 0 || past.Output != "fetching █\r\x1b[Kfailed\n" {
		t.Fatalf("output past the end = %+v, want it from the start", past)
	}
	if newer := e.sched.AgentInstallOutput(e.member.ID, 3, "2026-01-01T00:00:00Z"); newer.Start != 0 {
		t.Fatalf("output from an offset into another install = %+v, want it from the start", newer)
	}
}

func TestAgentInstallCountsWhatTheEnvironmentReceives(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	var reads atomic.Int64
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if !slices.Equal(argv, []string{"cat", "/proc/net/dev"}) {
			return 0, "", nil
		}
		return 0, fmt.Sprintf("Inter-|   Receive |  Transmit\n face |bytes    packets|bytes\n    lo: 999999 1 0 0 0 0 0 0 999999 1 0 0 0 0 0 0\n  eth0:%d 1 0 0 0 0 0 0 7 1 0 0 0 0 0 0\n", 1000*reads.Add(1)), nil
	}
	e.rt.execTTYHook = runInstalls(func(string, io.Writer) int {
		for e.sched.AgentInstallOutput(e.member.ID, 0, "").Received == 0 {
			time.Sleep(time.Millisecond)
		}
		return 0
	})
	if _, _, err := e.sched.InstallAgent(t.Context(), e.member.ID, harness.Profile{}, "install-it"); err != nil {
		t.Fatal(err)
	}
	if got := e.sched.AgentInstallOutput(e.member.ID, 0, "").Received; got < 1000 || got%1000 != 0 {
		t.Fatalf("received = %d, want what came after the install started, without loopback", got)
	}
}

func TestInstallLogKeepsTheEndOfALongOutput(t *testing.T) {
	t.Parallel()
	log := &installLog{}
	line := strings.Repeat("x", 98) + "\r\n"
	const lines = 3 * 2 * maxInstallOutput / 100
	for range lines {
		log.write([]byte(line), []byte("mark"))
	}
	if len(log.output) > 2*maxInstallOutput+len(line) {
		t.Fatalf("kept %d bytes", len(log.output))
	}
	first := log.read(time.Time{}, 0, "")
	if first.Start != log.dropped || first.Start == 0 || !first.More || !strings.HasPrefix(first.Output, line) {
		t.Fatalf("read of dropped output starts at %d of %d, more %v, %.20q", first.Start, log.dropped, first.More, first.Output)
	}
	last := first
	for last.More {
		last = log.read(time.Time{}, last.Offset, "")
	}
	if last.Offset != int64(lines*len(line)) {
		t.Fatalf("reads end at %d, want %d", last.Offset, lines*len(line))
	}
	if tail := log.tail(); len(tail) > maxInstallTail || !strings.HasPrefix(tail, "x") || strings.Count(strings.SplitN(tail, "\n", 2)[0], "x") != 98 {
		t.Fatalf("tail = %d bytes starting %.20q, want whole lines", len(tail), tail)
	}
}

// The script runs without a terminal here; the container tests run it on one.
func TestInstallScript(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, command string
		seconds, code int
		output        string
	}{
		{"its exit code and both streams", "echo out; echo err >&2; exit 3", 60, 3, "out\nerr\n"},
		{"no input to read", "read answer || echo none", 60, 0, "none\n"},
		{"no terminal to ask on", "(: </dev/tty) 2>/dev/null || echo none", 60, 0, "none\n"},
		{"killed with what it started", "sleep 61 & echo $!; sleep 62", 1, 0, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			r, w := io.Pipe()
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", fmt.Sprintf(installScript, test.seconds), "sh", test.command, "token")
			cmd.Stdout, cmd.Stderr = w, w
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waited := make(chan error, 1)
			go func() {
				waited <- cmd.Wait()
				_ = w.Close()
			}()
			log := &installLog{}
			code, err := log.follow(t.Context(), installTerminal{PipeReader: r}, "token")
			// The code of a killed command depends on the image's timeout.
			if killed := test.seconds == 1 && code != 0; err != nil || code != test.code && !killed {
				t.Fatalf("exit = %d, %v; want %d; output %q", code, err, test.code, log.output)
			}
			if err = <-waited; err != nil {
				t.Fatal(err)
			}
			if test.seconds == 1 {
				pid, err := strconv.Atoi(strings.Fields(string(log.output))[0]) // a shell may print Killed after it
				if err != nil {
					t.Fatal(err)
				}
				for deadline := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("process %d outlived the time limit", pid)
					}
				}
				return
			}
			if got := string(log.output); got != test.output {
				t.Fatalf("output = %q, want %q", got, test.output)
			}
		})
	}
}

type startDeadlineRuntime struct {
	*fakeRuntime
	left *time.Duration
}

func (r startDeadlineRuntime) Create(ctx context.Context, spec runtime.Spec) (runtime.ID, error) {
	deadline, _ := ctx.Deadline()
	*r.left = time.Until(deadline)
	return r.fakeRuntime.Create(ctx, spec)
}

// A new server builds its image, for up to an hour, before the first
// environment starts.
func TestInstallAgentOutwaitsAnImageBuild(t *testing.T) {
	t.Parallel()
	var left time.Duration
	e := newTestEnv(t, func(cfg *Config) { cfg.Runtime = startDeadlineRuntime{cfg.Runtime.(*fakeRuntime), &left} })
	e.rt.execTTYHook = runInstalls(func(string, io.Writer) int { return 0 })
	if _, _, err := e.sched.InstallAgent(t.Context(), e.member.ID, harness.Profile{}, "install-it"); err != nil {
		t.Fatal(err)
	}
	if left < time.Hour {
		t.Fatalf("the environment had %s to start, want more than the hour of an image build", left)
	}
}
