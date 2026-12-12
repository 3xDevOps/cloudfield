package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type codexLoginRuntime struct {
	*githubOAuthTestRuntime
	home, saved string
	code        int
	input       chan string
}

type codexLoginExec struct {
	*githubOAuthTestExec
	in *io.PipeWriter
}

func (e *codexLoginExec) Attachment() runtime.Attachment { return e }
func (e *codexLoginExec) Stdin() io.WriteCloser          { return e.in }

func (r *codexLoginRuntime) StartExecPipe(ctx context.Context, id runtime.ID, spec runtime.ExecSpec) (runtime.ManagedExec, error) {
	if len(spec.Env) == 0 {
		c, err := r.get(id)
		if err != nil {
			return nil, err
		}
		var helper bool
		for _, m := range c.spec.Mounts {
			switch m.ContainerPath {
			case coordtransport.CLIPath:
				data, err := os.ReadFile(m.HostPath)
				helper = m.ReadOnly && err == nil && string(data) == "fake devexec helper"
			case coordtransport.MountDir, coordtransport.CloudfieldMountDir, coordtransport.AssistantMountDir:
				return nil, errors.New("sign-in received a coordination socket")
			}
		}
		if !helper {
			return nil, errors.New("missing read-only devexec helper")
		}
	}
	command, err := r.githubOAuthTestRuntime.StartExecPipe(ctx, id, spec)
	if err != nil {
		return nil, err
	}
	in, w := io.Pipe()
	e := &codexLoginExec{command.(*githubOAuthTestExec), w}
	go func() {
		defer func() { _ = in.Close() }()
		b, _ := io.ReadAll(in)
		r.input <- string(b)
		_, _ = e.stdoutWriter.Write(b)
		_, _ = e.stderrWriter.Write(b)
		if len(spec.Env) == 0 {
			c, err := r.get(id)
			if err != nil {
				e.finish(1)
				return
			}
			for _, m := range c.spec.Mounts {
				if m.Subpath == ".codex" && m.ContainerPath == c.spec.Env["CODEX_HOME"] {
					data, _ := json.Marshal(map[string]string{"OPENAI_API_KEY": string(b)})
					if os.WriteFile(filepath.Join(m.HostPath, m.Subpath, "auth.json"), data, 0600) != nil {
						e.finish(1)
						return
					}
				}
			}
		} else if r.saved != "" {
			dir := filepath.Base(strings.TrimPrefix(spec.Env[0], "CODEX_HOME="))
			if _, err := os.Stat(filepath.Join(r.home, dir, "config.toml")); err != nil {
				e.finish(1)
				return
			}
			if err := os.WriteFile(filepath.Join(r.home, dir, "auth.json"), []byte(r.saved), 0o600); err != nil {
				e.finish(1)
				return
			}
		}
		if r.code >= 0 {
			e.finish(r.code)
		}
	}()
	return e, nil
}

func TestCodexKeyVendorPipe(t *testing.T) {
	const key = "fabricated-input"
	const saved = `{"auth_mode":"apikey","OPENAI_API_KEY":"fabricated-input","extra":true}`
	for _, tc := range []struct {
		name, saved string
		code        int
		want        string
	}{
		{"saved", saved, 0, ""},
		{"wrong", `{"OPENAI_API_KEY":"different"}`, 0, "without saving"},
		{"mode", `{"auth_mode":"chatgpt","OPENAI_API_KEY":"fabricated-input"}`, 0, "without saving"},
		{"non-string mode", `{"auth_mode":true,"OPENAI_API_KEY":"fabricated-input"}`, 0, "without saving"},
		{"non-string key", `{"auth_mode":"apikey","OPENAI_API_KEY":true}`, 0, "without saving"},
		{"other provider", `{"bedrock_api_key":{},"OPENAI_API_KEY":"fabricated-input"}`, 0, "without saving"},
		{"missing", "", 0, "without saving"},
		{"exit", saved, 9, "exited 9"},
		{"timeout", "", -1, "did not finish"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &codexLoginRuntime{saved: tc.saved, code: tc.code, input: make(chan string, 1)}
			e := newTestEnv(t, func(c *Config) {
				rt.githubOAuthTestRuntime = &githubOAuthTestRuntime{fakeRuntime: c.Runtime.(*fakeRuntime), started: make(chan *githubOAuthTestExec, 1)}
				c.Runtime = rt
			})
			var err error
			rt.home, err = e.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			writeHomeFile(t, rt.home, ".codex/auth.json", "old")
			writeHomeFile(t, rt.home, ".codex/config.toml", "forced_login_method = 'api'")
			if !e.sched.SupportsCodexAPIKey() {
				t.Fatal("shipped Codex should support a key")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if tc.code < 0 {
				go func() {
					select {
					case <-rt.input:
						cancel()
					case <-ctx.Done():
					}
				}()
			}
			data, err := e.sched.StageCodexAPIKey(ctx, e.member.ID, key)
			if tc.want == "" {
				if err != nil || string(data) != saved {
					t.Fatalf("vendor file missing or altered, error %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "fabricated") || data != nil {
				t.Fatal("unsafe or missing vendor failure")
			}
			exec := nextGitHubOAuthExec(t, rt.githubOAuthTestRuntime)
			if !slices.Equal(exec.spec.Argv, []string{"codex", "login", "--with-api-key"}) || len(exec.spec.Env) != 1 || strings.Contains(exec.spec.Env[0], key) || exec.identity.ContainerID != e.sched.lookupLiveTerminal(e.member.ID).containerID {
				t.Fatal("unexpected command or environment")
			}
			if tc.code >= 0 && <-rt.input != key {
				t.Fatal("wrong stdin")
			}
			if old, err := os.ReadFile(filepath.Join(rt.home, ".codex/auth.json")); err != nil || string(old) != "old" {
				t.Fatal("staging changed existing login")
			}
			if _, statErr := os.Stat(filepath.Join(rt.home, filepath.Base(exec.spec.Env[0]))); !os.IsNotExist(statErr) {
				t.Fatal("login staging left behind")
			}
			e.sched.harnesses["codex"] = HarnessSpec{Executable: "other"}
			if e.sched.SupportsCodexAPIKey() {
				t.Fatal("override should disable key sign-in")
			}
		})
	}
}

func TestCodexKeyStartErrorIsPrivate(t *testing.T) {
	e := newTestEnv(t, func(c *Config) {
		c.Runtime = &githubOAuthTestRuntime{fakeRuntime: c.Runtime.(*fakeRuntime), startErr: errors.New("fabricated-output")}
	})
	_, err := e.sched.StageCodexAPIKey(t.Context(), e.member.ID, "fabricated-input")
	if err == nil || strings.Contains(err.Error(), "fabricated") {
		t.Fatal("command error leaked")
	}
}

func TestCodexLoginInUseByMountedHome(t *testing.T) {
	e := newShareEnv(t, nil)
	ctx := t.Context()
	startScheduler(t, e.sched)
	<-e.sched.RecoveryReady()
	e.sched.cleanupTerminalSidecars(ctx)
	run := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.owner.ID,
		Harness: "codex", Task: "fixture", Mode: domain.LaunchTUI, Status: domain.RunRunning,
	}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := e.db.TransferRun(ctx, run.ID, e.owner.ID); err != nil {
		t.Fatal(err)
	}
	check := func(phase string, want bool) {
		t.Helper()
		for _, member := range []domain.MemberID{e.member.ID, e.owner.ID} {
			using, err := e.sched.LoginInUse(ctx, domain.AccountOf(member), "codex")
			if err != nil {
				t.Fatal(err)
			}
			if (using[run.ID] == e.owner.ID) != want {
				t.Errorf("%s: wrong login use for mounted home=%t", phase, member == e.member.ID)
			}
		}
	}
	check("active", true)
	if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	e.sched.runs[run.ID] = &supervised{runID: run.ID, containerID: "kept", done: make(chan struct{})}
	e.sched.mu.Unlock()
	check("kept", true)
	e.sched.mu.Lock()
	delete(e.sched.runs, run.ID)
	e.sched.mu.Unlock()
	check("released", false)
}

func TestCodexMountWaitsForHomeLoginPublication(t *testing.T) {
	e := newShareEnv(t, nil)
	profile, _ := harness.Lookup("codex")
	writeHomeFile(t, e.ownerHome, ".codex/auth.json", `{"auth_mode":"chatgpt"}`)
	unlock := e.sched.LockLogins(e.member.ID)
	done := make(chan error, 1)
	go func() {
		_, err := e.sched.loginMounts(t.Context(), e.member.ID, e.owner.ID, profile, "/root")
		done <- err
	}()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("prepared a mount during login publication: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCodexBackgroundExecBilling(t *testing.T) {
	t.Setenv("CODEX_API_KEY", "")
	e := newTestEnv(t, nil)
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, home, ".codex/auth.json", `{"auth_mode":"apikey","OPENAI_API_KEY":"saved-marker"}`)
	fake := filepath.Join(t.TempDir(), "codex")
	if err = os.WriteFile(fake, []byte(`#!/bin/sh
[ "$1" = exec ] || exit 1
grep -q saved-marker "$HOME/.codex/auth.json" || exit 2
case "$CODEX_API_KEY" in
  workspace-marker) echo workspace ;;
  "") echo saved ;;
  *) exit 3 ;;
esac
`), 0o700); err != nil {
		t.Fatal(err)
	}
	profile, _ := harness.Lookup("codex")
	for value, want := range map[string]string{"workspace-marker": "workspace", "": "saved"} {
		e.ws.Environment.Variables["CODEX_API_KEY"] = value
		env, envErr := explicitEnvironment(profile, e.ws, nil)
		if envErr != nil {
			t.Fatal(envErr)
		}
		cmd := exec.CommandContext(t.Context(), fake, profile.HeadlessArgs[1:]...)
		cmd.Env = []string{"HOME=" + home, "CODEX_API_KEY=" + env["CODEX_API_KEY"]}
		out, runErr := cmd.Output()
		if runErr != nil || strings.TrimSpace(string(out)) != want || signsIn(env, "codex", domain.LaunchHeadless) != (want == "workspace") {
			t.Errorf("wrong Background exec payer, want %s", want)
		}
	}
}
