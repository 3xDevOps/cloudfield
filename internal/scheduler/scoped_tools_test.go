package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

func TestScopedToolsStayInTheirSandbox(t *testing.T) {
	t.Parallel()
	s, member, home := scopedScheduler(t, ".local/bin/agent", ".local/lib/node_modules/agent/index.js")
	ws := &domain.Workspace{ID: "ws", Environment: domain.WorkspaceEnvironment{Variables: map[string]string{"PATH": "/workspace/bin"}}}
	var tools []string
	for _, id := range []domain.RunID{"run-1", "run-2"} {
		run := &domain.Run{ID: id, MemberID: member.ID}
		plan, err := s.BuildEnvironmentPlan(t.Context(), run, ws, member, harness.Profile{Name: "agent"}, EnvironmentPurposeRun)
		if err != nil {
			t.Fatal(err)
		}
		exports := fromHome(t, plan, s.cfg.Homes.Root())
		if !exports[".local/bin"] || !exports[".local/lib"] {
			t.Fatalf("member's agent installs must stay read-only: %v", exports)
		}
		prefix := plan.Home + "/.cloudfield-tools"
		if plan.Env["NPM_CONFIG_PREFIX"] != prefix || plan.Env["CARGO_INSTALL_ROOT"] != prefix {
			t.Fatalf("want both install prefixes under %s", prefix)
		}
		if got := plan.Env["PATH"]; got != plan.Home+"/.local/bin:/workspace/bin:"+prefix+"/bin" {
			t.Fatal("session tools should follow the existing PATH")
		}
		layer := plan.Mounts[0]
		if layer.ReadOnly || layer.HostPath != filepath.Join(s.scratchRoot(), string(id), "home") {
			t.Fatalf("expected a writable private home for %s, got %+v", id, layer)
		}
		if info, statErr := os.Lstat(filepath.Join(layer.HostPath, ".cloudfield-tools", "lib")); statErr != nil || !info.IsDir() {
			t.Fatal("npm needs an empty library for the first global listing")
		}
		tool := filepath.Join(layer.HostPath, ".cloudfield-tools", "bin", "tool")
		if err = os.MkdirAll(filepath.Dir(tool), 0o700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(tool, []byte(id), 0o700); err != nil {
			t.Fatal(err)
		}
		tools = append(tools, tool)
	}
	s.removeSandboxFiles("run-1")
	if _, err := os.Stat(tools[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("released sandbox's tool: %v, want removed", err)
	}
	if data, err := os.ReadFile(tools[1]); err != nil || string(data) != "run-2" {
		t.Fatalf("other sandbox's tool: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".cloudfield-tools")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session tools in the member home: %v, want absent", err)
	}
	terminal, err := s.BuildEnvironmentPlan(t.Context(), nil, nil, member, harness.Profile{}, EnvironmentPurposeTerminal)
	if err != nil {
		t.Fatal(err)
	}
	local := terminal.Home + "/.local"
	if terminal.Mounts[0].HostPath != home || terminal.Env["NPM_CONFIG_PREFIX"] != local || terminal.Env["CARGO_INSTALL_ROOT"] != local || strings.Contains(terminal.Env["PATH"], ".cloudfield-tools") {
		t.Fatal("the Environment terminal should still install into the member's ~/.local")
	}
}

func TestScopedToolsAvoidAgentPaths(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t, ".cloudfield-tools/bin/")
	profile := harness.Profile{Name: "agent", CredentialPaths: []string{"/root/.cloudfield-tools/bin"}}
	run := &domain.Run{ID: "run-1", MemberID: member.ID}
	plan, err := s.BuildEnvironmentPlan(t.Context(), run, &domain.Workspace{ID: "ws"}, member, profile, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	prefix := plan.Home + "/.cloudfield-tools-1"
	if plan.Env["NPM_CONFIG_PREFIX"] != prefix || plan.Env["CARGO_INSTALL_ROOT"] != prefix || !strings.HasSuffix(plan.Env["PATH"], ":"+prefix+"/bin") {
		t.Fatal("the agent's directory must stay separate from the session tools")
	}
}

func TestScopedToolsKeepExplicitPrefixes(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t)
	image := &cacheImageRuntime{}
	s.cfg.Runtime = struct {
		vmRuntime
		imageCacheEnvironmentResolver
	}{vmRuntime{}, image}
	run := &domain.Run{ID: "run-1", MemberID: member.ID}
	workspace := map[string]string{"PATH": "/workspace/bin", "npm_config_prefix": "/workspace/npm"}
	ws := &domain.Workspace{ID: "ws", Environment: domain.WorkspaceEnvironment{Variables: workspace}}
	profile := harness.Profile{Name: "agent"}
	plan, err := s.BuildEnvironmentPlan(t.Context(), run, ws, member, profile, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	if _, added := plan.Env["NPM_CONFIG_PREFIX"]; added || plan.Env["npm_config_prefix"] != "/workspace/npm" || plan.Env["CARGO_INSTALL_ROOT"] != plan.Home+"/.cloudfield-tools" {
		t.Fatal("the workspace sets npm and Cargo should get the private prefix")
	}
	delete(workspace, "npm_config_prefix")
	image.env = map[string]string{"NPM_CONFIG_PREFIX": "/image/npm", "CARGO_INSTALL_ROOT": "/image/cargo"}
	workspace["CARGO_INSTALL_ROOT"] = "/workspace/cargo"
	plan, err = s.BuildEnvironmentPlan(t.Context(), run, ws, member, profile, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Env["NPM_CONFIG_PREFIX"] != "/image/npm" || plan.Env["CARGO_INSTALL_ROOT"] != "/workspace/cargo" || plan.Env["PATH"] != plan.Home+"/.local/bin:/workspace/bin" {
		t.Fatal("an explicit workspace prefix should win over the image, with other image settings kept")
	}
}

func TestScopedToolsExistingLayout(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t)
	run := &domain.Run{ID: "run-1", MemberID: member.ID}
	ws := &domain.Workspace{ID: "ws"}
	plan, err := s.BuildEnvironmentPlan(t.Context(), run, ws, member, harness.Profile{Name: "agent"}, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.BuildEnvironmentPlan(t.Context(), run, ws, member, harness.Profile{Name: "agent"}, EnvironmentPurposeRun); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(plan.Mounts[0].HostPath, ".cloudfield-tools")
	if err = os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{dir, filepath.Join(dir, "lib")} {
		target := t.TempDir()
		if err = os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
		if _, err = s.BuildEnvironmentPlan(t.Context(), run, ws, member, harness.Profile{Name: "agent"}, EnvironmentPurposeRun); err != nil {
			t.Fatal(err)
		}
		if entries, readErr := os.ReadDir(target); readErr != nil || len(entries) != 0 {
			t.Fatalf("unexpected install preparation in the existing layout: %v, %v", entries, readErr)
		}
		if name == dir {
			if err = os.Remove(dir); err != nil {
				t.Fatal(err)
			}
			if err = os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
}
