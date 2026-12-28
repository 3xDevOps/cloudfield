//go:build linux

package runtime

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

func TestNamedCodexHomeProbe(t *testing.T) {
	dir := t.TempDir()
	if err := (&Docker{}).checkCodexHome(t.Context(), "missing", dir, "/root/.codex", nil); err == nil {
		t.Fatal("missing mount accepted")
	}
	flock, err := exec.LookPath("flock")
	if err != nil {
		t.Skip("requires util-linux flock")
	}
	noRename := t.TempDir()
	if err = os.Symlink(flock, filepath.Join(noRename, "flock")); err != nil {
		t.Fatal(err)
	}
	badRename := t.TempDir()
	if err = os.Symlink(flock, filepath.Join(badRename, "flock")); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("/bin/false", filepath.Join(badRename, "mv")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, target, home, tools string
		extraEnv                  []string
		want                      string
	}{
		{"rename and lock", dir, dir, "/usr/bin:/bin", nil, ""},
		{"conflicting runtime variable", dir, dir, "/usr/bin:/bin", []string{"OPENAI_API_KEY=conflict"}, "environment"},
		{"wrong environment", dir, t.TempDir(), "/usr/bin:/bin", nil, "environment"},
		{"missing mount", t.TempDir(), "", "/usr/bin:/bin", nil, "probe lock"},
		{"missing target", filepath.Join(dir, "missing"), "", "/usr/bin:/bin", nil, "cannot enter"},
		{"no flock", dir, dir, t.TempDir(), nil, "requires flock and mv"},
		{"no rename", dir, dir, noRename, nil, "requires flock and mv"},
		{"cannot write", dir, dir, "/usr/bin:/bin", nil, "not writable"},
		{"cannot lock", dir, dir, "/usr/bin:/bin", nil, "locking"},
		{"cannot rename", dir, dir, badRename, nil, "rename"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.home == "" {
				tc.home = tc.target
			}
			err := probeCodexHome(dir, tc.target, func(argv []string) error {
				switch tc.name {
				case "cannot write":
					argv[5] = "missing/source"
				case "cannot lock":
					argv[7] = "."
				}
				cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
				cmd.Dir = dir
				cmd.Env = append([]string{"PATH=" + tc.tools, "CODEX_HOME=" + tc.home}, tc.extraEnv...)
				if err := cmd.Run(); err != nil {
					if cmd.ProcessState == nil {
						return err
					}
					return codexProbeError(cmd.ProcessState.ExitCode())
				}
				return nil
			})
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("probe error = %v", err)
			}
			if names, err := filepath.Glob(filepath.Join(dir, ".probe-*")); err != nil || len(names) > 0 {
				t.Fatal("probe left files")
			}
		})
	}
}

// Serve only the engine calls Start and CheckCodexHome make. Run the real
// probe against the temporary directory and observe the final gate release.
func codexTestDocker(t *testing.T, base string, kind MountKind, fault string) (*Docker, *atomic.Bool) {
	t.Helper()
	target := filepath.Join(base, ".codex")
	spec := Spec{
		Name: "test", Image: "fake", Command: []string{"marker"},
		Env:    map[string]string{"HOME": base, "CODEX_HOME": target},
		Mounts: []Mount{{HostPath: base, Subpath: ".codex", ContainerPath: target, Kind: kind}},
	}
	cfg, host := (&Docker{}).containerConfig(spec, "")
	ino, err := subpathInode(base, ".codex")
	if err != nil {
		t.Fatal(err)
	}
	var released atomic.Bool
	var mu sync.Mutex
	var output string
	var code int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/_ping":
			w.Header().Set("Api-Version", "1.45")
			_, _ = io.WriteString(w, "OK")
		case strings.HasSuffix(r.URL.Path, "/containers/test/json"):
			_ = json.NewEncoder(w).Encode(container.InspectResponse{Config: cfg, HostConfig: host})
		case strings.HasSuffix(r.URL.Path, "/containers/test/start"), strings.HasSuffix(r.URL.Path, "/containers/test/kill"):
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/containers/test/exec"):
			var req struct{ Cmd []string }
			if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Cmd) < 3 {
				t.Error("invalid exec")
				http.Error(w, "invalid exec", 400)
				return
			}
			code, output = 0, ""
			switch req.Cmd[2] {
			case mountCheckScript:
				output = fmt.Sprintf("%d %s\nmounted\n", ino, target)
				if fault == "no ls" {
					code, output = 1, "ls unavailable"
				}
				if fault == "bad inode" {
					output = "private-test-output\nmounted\n"
				}
				if fault == "output" {
					output = "private-test-output"
					code = 11
				}
			case codexProbe:
				if fault == "missing lock" {
					req.Cmd[7] = ".missing"
				}
				cmd := exec.CommandContext(t.Context(), "/bin/sh", req.Cmd[1:]...)
				cmd.Dir = target
				cmd.Env = []string{"PATH=/usr/bin:/bin", "CODEX_HOME=" + target}
				if runErr := cmd.Run(); runErr != nil {
					code = cmd.ProcessState.ExitCode()
				}
				if fault == "unexpected" {
					code = 2
				}
				output = "private-test-output"
			default:
				if strings.HasSuffix(req.Cmd[2], "/dev/shm/"+filepath.Base(cfg.Labels[labelSetupSentinel])) {
					released.Store(true)
				} else if !strings.HasSuffix(req.Cmd[2], cfg.Labels[labelSetupSentinel]) {
					t.Error("unexpected command")
				}
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"Id":"check"}`)
		case strings.HasSuffix(r.URL.Path, "/exec/check/start"):
			if _, drainErr := io.Copy(io.Discard, r.Body); drainErr != nil {
				t.Error(drainErr)
				return
			}
			conn, _, hijackErr := w.(http.Hijacker).Hijack()
			if hijackErr != nil {
				t.Error(hijackErr)
				return
			}
			defer func() { _ = conn.Close() }()
			_, _ = io.WriteString(conn, "HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			_ = writeExecFrame(conn, stdcopy.Stdout, []byte(output))
		case strings.HasSuffix(r.URL.Path, "/exec/check/json"):
			_, _ = fmt.Fprintf(w, `{"ExitCode":%d}`, code)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	cli, err := client.New(client.WithHost("tcp://" + api.Listener.Addr().String()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return &Docker{cli: cli}, &released
}

func TestNamedCodexStartAndReuse(t *testing.T) {
	logins, err := memberhome.NewLogins(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base, err := logins.Add("member", "codex", "lgn-test")
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(base, ".codex")
	ctx := t.Context()
	d, released := codexTestDocker(t, base, MountCodexLogin, "")
	refuse := func(reason, expected string) {
		t.Helper()
		released.Store(false)
		if startErr := d.Start(ctx, "test"); startErr == nil || released.Load() || !strings.Contains(startErr.Error(), expected) {
			t.Errorf("start allowed %s", reason)
		}
		if reuseErr := d.CheckCodexHome(ctx, "test", base, target); reuseErr == nil || !strings.Contains(reuseErr.Error(), expected) {
			t.Errorf("reuse allowed %s", reason)
		}
	}
	refuse("missing identity", "recorded identity")
	stage, ready := codexTestDocker(t, base, MountCodexSignIn, "")
	if err = stage.Start(ctx, "test"); err != nil || !ready.Load() {
		t.Fatalf("provision a new login: %v", err)
	}
	save := func(name, data string) {
		t.Helper()
		if writeErr := os.WriteFile(filepath.Join(target, name), []byte(data), 0600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	save("auth.json", `{"OPENAI_API_KEY":"first"}`)
	identity, err := logins.Inspect("member", "codex", "lgn-test")
	if err != nil {
		t.Fatal(err)
	}
	if err = logins.Settle("member", "codex", "lgn-test", identity); err != nil {
		t.Fatal(err)
	}
	if stage.CheckCodexHome(ctx, "test", base, target) == nil {
		t.Fatal("sign-in container accepted for session reuse")
	}
	if err = d.Start(ctx, "test"); err != nil || !released.Load() {
		t.Fatalf("valid start: %v", err)
	}
	if err = d.CheckCodexHome(ctx, "test", base, target); err != nil {
		t.Fatal(err)
	}
	save("auth.json", `{"OPENAI_API_KEY":"second"}`)
	refuse("changed key", "recorded identity")
	save("auth.json", `{"OPENAI_API_KEY":"first"}`)
	save("config.toml", "cli_auth_credentials_store = 'keyring'")
	refuse("conflicting config", "credentials_store")
}

func TestNamedCodexProbeErrors(t *testing.T) {
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	ordinary, _ := codexTestDocker(t, base, "", "no ls")
	if err := ordinary.Start(t.Context(), "test"); err == nil || !strings.Contains(err.Error(), "exit 1: ls unavailable") {
		t.Error("ordinary mount lost its diagnostic")
	}
	for _, tc := range []struct{ fault, want string }{
		{"no ls", "cannot inspect the mount"},
		{"missing lock", "probe lock"},
		{"output", "exit 11"},
		{"unexpected", "exited 2"},
		{"bad inode", "invalid mount inode"},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			d, released := codexTestDocker(t, base, MountCodexSignIn, tc.fault)
			err := d.Start(t.Context(), "test")
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "environment") || strings.Contains(err.Error(), "private-test-output") || released.Load() {
				t.Error("wrong diagnostic or raw command output")
			}
		})
	}
}
