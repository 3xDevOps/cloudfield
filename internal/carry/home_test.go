package carry

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// madeUpGitHubToken has the shape of a GitHub token and was never issued.
func madeUpGitHubToken() string {
	return "ghp_" + fmt.Sprintf("%x", sha256.Sum256([]byte("made-up")))[:36]
}

func TestHomeViewEnvironment(t *testing.T) {
	ws := &domain.Workspace{ID: "ws-carried", Origin: "https://github.com/example/project.git"}
	workspaceEnv := func() map[string]string {
		return map[string]string{
			"GITHUB_TOKEN": "made-up", "GH_HOST": "github.example.invalid", "NPM_TOKEN": madeUpGitHubToken(),
			"PLAIN": "kept", "XDG_CONFIG_HOME": "/root/elsewhere", "GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "core.pager", "GIT_CONFIG_VALUE_0": "cat",
		}
	}

	t.Run("confined", func(t *testing.T) {
		env := workspaceEnv()
		v, err := HomeView(env, true)
		if err != nil {
			t.Fatal(err)
		}
		if !v.Overlay {
			t.Error("a confined home is not an overlay")
		}
		if want := []string{"GH_HOST", "GITHUB_TOKEN", "NPM_TOKEN", "XDG_CONFIG_HOME"}; !slices.Equal(v.Emptied, want) {
			t.Errorf("emptied = %v, want %v", v.Emptied, want)
		}
		for _, name := range ForgeTokenVariables {
			if value, set := env[name]; !set || value != "" {
				t.Errorf("%s = %q, set %v; want set empty", name, value, set)
			}
		}
		if env["NPM_TOKEN"] != "" || env["PLAIN"] != "kept" {
			t.Errorf("NPM_TOKEN = %q, PLAIN = %q", env["NPM_TOKEN"], env["PLAIN"])
		}
		if env["GIT_CONFIG_COUNT"] != "3" || env["GIT_CONFIG_KEY_0"] != "core.pager" ||
			env["GIT_CONFIG_KEY_1"] != "credential.helper" || env["GIT_CONFIG_VALUE_1"] != "" ||
			env["GIT_CONFIG_KEY_2"] != "url.http://git.cloudfield.internal/github.com/.insteadOf" || env["GIT_CONFIG_VALUE_2"] != "https://github.com/" {
			t.Errorf("git configuration = %v", env)
		}
		if got := Origin(ws, true); got != "http://git.cloudfield.internal/ws-carried.git" {
			t.Errorf("origin = %q", got)
		}
		note := EmptiedNote(v.Emptied)
		if note != "Carried: this session started without your GitHub login. Emptied: GH_HOST, GITHUB_TOKEN, NPM_TOKEN, XDG_CONFIG_HOME." || strings.Contains(note, madeUpGitHubToken()) {
			t.Errorf("note = %q", note)
		}
	})

	t.Run("unconfined", func(t *testing.T) {
		env := workspaceEnv()
		v, err := HomeView(env, false)
		if err != nil {
			t.Fatal(err)
		}
		if v.Overlay || v.Emptied != nil {
			t.Errorf("view = %+v, want none", v)
		}
		if !maps.Equal(env, workspaceEnv()) {
			t.Errorf("env = %v, want it unchanged", env)
		}
		if got := Origin(ws, false); got != ws.Origin {
			t.Errorf("origin = %q, want the workspace's", got)
		}
	})
}

// A login written through by its path must be a regular file reached
// through directories alone.
func TestLoginReason(t *testing.T) {
	login := ".claude/.credentials.json"
	for name, tc := range map[string]struct {
		setup func(t *testing.T, home string)
		want  reason.Reason
	}{
		"plain login": {setup: func(t *testing.T, home string) {
			writeIn(t, home, login, "{}\n")
		}},
		"no login yet": {setup: func(*testing.T, string) {}},
		"symlinked login": {setup: func(t *testing.T, home string) {
			writeIn(t, home, ".ssh/id_ed25519", "made-up key\n")
			mkdirIn(t, home, ".claude")
			if err := os.Symlink("../.ssh/id_ed25519", filepath.Join(home, login)); err != nil {
				t.Fatal(err)
			}
		}, want: reason.HomeLinks},
		"login under a symlinked directory": {setup: func(t *testing.T, home string) {
			writeIn(t, home, "elsewhere/.credentials.json", "{}\n")
			if err := os.Symlink("elsewhere", filepath.Join(home, ".claude")); err != nil {
				t.Fatal(err)
			}
		}, want: reason.HomeLinks},
		"login that is a directory": {setup: func(t *testing.T, home string) {
			mkdirIn(t, home, login)
		}, want: reason.AccountDirLogin},
		"login with a second name": {setup: func(t *testing.T, home string) {
			writeIn(t, home, "elsewhere", "{}\n")
			mkdirIn(t, home, ".claude")
			if err := os.Link(filepath.Join(home, "elsewhere"), filepath.Join(home, login)); err != nil {
				t.Fatal(err)
			}
		}, want: reason.HomeLinks},
		"login holding a forge token": {setup: func(t *testing.T, home string) {
			writeIn(t, home, login, `{"token":"`+madeUpGitHubToken()+`"}`)
		}, want: reason.AgentForgeLogin},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			tc.setup(t, home)
			got, detail := LoginReason(home, []string{login})
			if got != tc.want {
				t.Errorf("LoginReason = %q; want %q", got, tc.want)
			}
			if want := map[bool]string{true: "File: ~/" + login}[tc.want != ""]; detail != want {
				t.Errorf("detail = %q, want %q", detail, want)
			}
		})
	}
	if got, _ := LoginReason("", []string{login}); got != "" {
		t.Errorf("no home: LoginReason = %q", got)
	}
	home := t.TempDir()
	writeIn(t, home, login, strings.Repeat("x", maxLoginBytes+1))
	if got, detail := LoginReason(home, []string{login}); got != reason.HomeLinks || !strings.HasPrefix(detail, "Detail: read ~/"+login+": ") {
		t.Errorf("a login larger than the cap: LoginReason = %q, %q; want %q with the error", got, detail, reason.HomeLinks)
	}
}

func writeIn(t *testing.T, home, rel, data string) {
	t.Helper()
	mkdirIn(t, home, filepath.Dir(rel))
	if err := os.WriteFile(filepath.Join(home, rel), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mkdirIn(t *testing.T, home, rel string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, rel), 0o755); err != nil {
		t.Fatal(err)
	}
}
