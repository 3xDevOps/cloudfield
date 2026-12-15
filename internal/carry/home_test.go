package carry

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry/credscan"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// madeUpGitHubToken has the shape of a GitHub token and was never issued.
func madeUpGitHubToken() string {
	return "ghp_" + fmt.Sprintf("%x", sha256.Sum256([]byte("made-up")))[:36]
}

func writeHome(t *testing.T, files map[string]string) string {
	t.Helper()
	home := t.TempDir()
	for name, data := range files {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestHomeViewGateWalk(t *testing.T) {
	ws := &domain.Workspace{ID: "ws-carried", Origin: "https://github.com/example/project.git"}
	files := map[string]string{
		".config/gh/hosts.yml": "github.com:\n    user: made-up\n",
		".git-credentials":     "https://made-up:made-up@example.invalid\n",
		".ssh/id_ed25519":      "made-up key\n",
		".ssh/id_ed25519.pub":  "ssh-ed25519 made-up\n",
		".ssh/known_hosts":     "example.invalid ssh-ed25519 made-up\n",
		".claude/.credentials": "{}\n",
		".gitconfig":           "[user]\n\tname = Made Up\n[credential]\n\thelper = store\n[includeIf \"gitdir:~/work/\"]\n\tpath = .config/git/work\n[submodule \"lib\"]\n\tpath = /elsewhere\n",
		".config/git/work":     "[url \"https://made-up:made-up@example.invalid/\"]\n\tinsteadOf = https://example.invalid/\n",
	}
	workspaceEnv := func() map[string]string {
		return map[string]string{
			"GITHUB_TOKEN": "made-up", "GH_HOST": "github.example.invalid", "NPM_TOKEN": madeUpGitHubToken(),
			"PLAIN": "kept", "XDG_CONFIG_HOME": "/root/elsewhere", "GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "core.pager", "GIT_CONFIG_VALUE_0": "cat",
		}
	}

	t.Run("confined", func(t *testing.T) {
		home := writeHome(t, files)
		env := workspaceEnv()
		v, err := HomeView(home, "", env, true, []string{".claude/.credentials"})
		if err != nil {
			t.Fatal(err)
		}
		if !v.Overlay {
			t.Error("a confined home is not an overlay")
		}
		wantHidden := []string{
			".config/gh/hosts.yml", ".git-credentials", ".config/git/credentials",
			".git-credential-cache/socket", ".cache/git/credential/socket",
			".netrc", "_netrc", ".copilot/config.json",
			".ssh", ".config/git/work",
		}
		if !slices.Equal(v.Hidden, wantHidden) {
			t.Errorf("hidden = %v, want %v", v.Hidden, wantHidden)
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
		home := writeHome(t, files)
		env := workspaceEnv()
		v, err := HomeView(home, "", env, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if v.Overlay || v.Hidden != nil || v.Emptied != nil {
			t.Errorf("view = %+v, want none", v)
		}
		if !maps.Equal(env, workspaceEnv()) {
			t.Errorf("env = %v, want it unchanged", env)
		}
		if got := Origin(ws, false); got != ws.Origin {
			t.Errorf("origin = %q, want the workspace's", got)
		}
	})

	t.Run("credential an earlier start left in the overlay", func(t *testing.T) {
		home := writeHome(t, map[string]string{".gitconfig": "[user]\n\tname = Made Up\n"})
		upper := writeHome(t, map[string]string{".gitconfig": "[credential]\n\thelper = \"!f() { echo password=made-up; }; f\"\n"})
		v, err := HomeView(home, upper, workspaceEnv(), true, nil)
		if err != nil || !slices.Contains(v.Hidden, ".gitconfig") {
			t.Errorf("hidden = %v, %v; want the overlay's .gitconfig", v.Hidden, err)
		}
		if v, err = HomeView(home, filepath.Join(t.TempDir(), "none"), workspaceEnv(), true, nil); err != nil || slices.Contains(v.Hidden, ".gitconfig") {
			t.Errorf("no overlay yet: hidden = %v, %v", v.Hidden, err)
		}
	})

	t.Run("no home", func(t *testing.T) {
		env := workspaceEnv()
		v, err := HomeView("", "", env, true, nil)
		if err != nil || v.Hidden != nil || env["GITHUB_TOKEN"] != "" {
			t.Errorf("view = %+v, %v; env = %v", v, err, env)
		}
	})

	for name, setup := range map[string]func(t *testing.T, home string){
		"symlinked .ssh": func(t *testing.T, home string) {
			other := t.TempDir()
			if err := os.WriteFile(filepath.Join(other, "id_rsa"), []byte("made-up key\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(other, filepath.Join(home, ".ssh")); err != nil {
				t.Fatal(err)
			}
		},
		"symlinked .config": func(t *testing.T, home string) {
			if err := os.Symlink(t.TempDir(), filepath.Join(home, ".config")); err != nil {
				t.Fatal(err)
			}
		},
		"symlinked hosts.yml": func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, ".config", "gh"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../../notes", filepath.Join(home, ".config", "gh", "hosts.yml")); err != nil {
				t.Fatal(err)
			}
		},
		"git configuration including a file outside the home": func(t *testing.T, home string) {
			if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[include]\n\tpath = /etc/made-up\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"git configuration includes past the bound": func(t *testing.T, home string) {
			for i := range credscan.MaxGitConfigs {
				name := filepath.Join(home, fmt.Sprintf("inc%d", i))
				if i == 0 {
					name = filepath.Join(home, ".gitconfig")
				}
				if err := os.WriteFile(name, fmt.Appendf(nil, "[include]\n\tpath = ~/inc%d\n", i+1), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		},
		"git configuration too large to read whole": func(t *testing.T, home string) {
			big := strings.Repeat("# made-up\n", credscan.MaxGitConfigSize/10+1)
			if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(big), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"SSH key with a second name in the home": func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, ".ssh", "keys"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, ".ssh", "keys", "deploy"), []byte("made-up key\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(filepath.Join(home, ".ssh", "keys", "deploy"), filepath.Join(home, "backup")); err != nil {
				t.Fatal(err)
			}
		},
		"hard-linked .git-credentials": func(t *testing.T, home string) {
			if err := os.WriteFile(filepath.Join(home, "notes"), []byte("made-up\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(filepath.Join(home, "notes"), filepath.Join(home, ".git-credentials")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name+" starts unconfined", func(t *testing.T) {
			home := t.TempDir()
			setup(t, home)
			logins := []string{".claude/.credentials"}
			if got, _, err := HomeReason(home, "", logins, true); got != reason.HomeLinks || err != nil {
				t.Errorf("reason = %q, %v; want %q", got, err, reason.HomeLinks)
			}
			// A link made after the decision fails the confined start.
			_, err := HomeView(home, "", workspaceEnv(), true, logins)
			var hide *HideError
			if !errors.As(err, &hide) || !strings.HasPrefix(err.Error(), "hide ") || !strings.Contains(err.Error(), " from the carried session: ") {
				t.Fatalf("err = %v, want a hide error", err)
			}
		})
	}

	t.Run("plain home starts confined", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, h := range []string{"", home} {
			if got, _, err := HomeReason(h, "", nil, true); got != "" || err != nil {
				t.Errorf("home %q: reason = %q, %v; want none", h, got, err)
			}
		}
	})
}

// The Cloudfield client's own login directories are hidden whole, and one
// reached through a symlink keeps the sandbox unconfined.
func TestHomeViewHidesTheCloudfieldClientLogin(t *testing.T) {
	home := writeHome(t, map[string]string{
		".config/cloudfield/device-key":        "made-up key\n",
		".config/aether/config.json":           "{}\n",
		".gnupg/private-keys-v1.d/made-up.key": "made-up key\n",
	})
	hidden, err := HiddenHomePaths(home, "", nil)
	if err != nil || !slices.Contains(hidden, ".config/cloudfield") || !slices.Contains(hidden, ".config/aether") || !slices.Contains(hidden, ".gnupg") {
		t.Fatalf("hidden = %v, %v; want both client directories and .gnupg", hidden, err)
	}
	linked := writeHome(t, map[string]string{"elsewhere/device-key": "made-up key\n"})
	if err := os.MkdirAll(filepath.Join(linked, ".config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../elsewhere", filepath.Join(linked, ".config", "cloudfield")); err != nil {
		t.Fatal(err)
	}
	if got, _, err := HomeReason(linked, "", nil, true); err != nil || got != reason.HomeLinks {
		t.Errorf("HomeReason = %q, %v; want %q", got, err, reason.HomeLinks)
	}
}

// A forge token variable set, or a forge token held, in a home file read
// for tokens keeps the sandbox unconfined; nothing is hidden for it.
func TestHomeReasonForATokenInAKnownFile(t *testing.T) {
	mcp := "{\"mcpServers\": {\"github\": {\"env\": {\"GITHUB_PERSONAL_ACCESS_TOKEN\": \"" + madeUpGitHubToken() + "\"}}}}\n"
	for name, tc := range map[string]struct {
		files map[string]string
		upper map[string]string
		want  reason.Reason
	}{
		"bash export":            {files: map[string]string{".bashrc": "export GH_TOKEN=made-up\n"}, want: reason.HomeToken},
		"zsh quoted":             {files: map[string]string{".zshrc": "GITHUB_TOKEN=\"made-up\"\n"}, want: reason.HomeToken},
		"fish set":               {files: map[string]string{".config/fish/config.fish": "set -gx GH_TOKEN made-up\n"}, want: reason.HomeToken},
		"MCP server token":       {files: map[string]string{".claude.json": mcp}, want: reason.HomeToken},
		"written in the overlay": {upper: map[string]string{".profile": "export GITHUB_TOKEN=made-up\n"}, want: reason.HomeToken},
		"emptied or only read":   {files: map[string]string{".bashrc": "export GH_TOKEN=\nexport GITHUB_TOKEN=\"\"\necho ${GH_TOKEN:-none}\nexport MY_GH_TOKEN=made-up\n"}},
		"ssh-agent socket":       {files: map[string]string{".bashrc": "export SSH_AUTH_SOCK=\"$XDG_RUNTIME_DIR/ssh-agent.socket\"\n"}},
		"npm registry token":     {files: map[string]string{".npmrc": "//registry.npmjs.org/:_authToken=made-up-npm\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			home := writeHome(t, tc.files)
			upper := ""
			if tc.upper != nil {
				upper = filepath.Join(writeHome(t, map[string]string{"upper/.keep": ""}), "upper")
				for rel, data := range tc.upper {
					if err := os.WriteFile(filepath.Join(upper, rel), []byte(data), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			got, _, err := HomeReason(home, upper, nil, true)
			if err != nil || got != tc.want {
				t.Fatalf("HomeReason = %q, %v; want %q", got, err, tc.want)
			}
			if hidden, err := HiddenHomePaths(home, upper, nil); err != nil || slices.ContainsFunc(hidden, func(rel string) bool { return slices.Contains(tokenFiles, rel) }) {
				t.Errorf("hidden = %v, %v; want no token file hidden", hidden, err)
			}
		})
	}
	t.Run("symlinked startup file", func(t *testing.T) {
		home := writeHome(t, map[string]string{"elsewhere": "export GH_TOKEN=made-up\n"})
		if err := os.Symlink("elsewhere", filepath.Join(home, ".bashrc")); err != nil {
			t.Fatal(err)
		}
		if got, _, err := HomeReason(home, "", nil, true); err != nil || got != reason.HomeLinks {
			t.Errorf("HomeReason = %q, %v; want %q", got, err, reason.HomeLinks)
		}
	})
}

// A refusal for a home names the home file that gave its reason, on a line
// of its own after the sentence.
func TestHomeRefusalNamesTheFile(t *testing.T) {
	tokened := writeHome(t, map[string]string{".bashrc": "export PATH=/usr/bin\nexport GH_TOKEN=" + madeUpGitHubToken() + "\n"})
	why, file, err := HomeReason(tokened, "", nil, true)
	if err != nil || why != reason.HomeToken || file != ".bashrc" {
		t.Fatalf("HomeReason = %q, %q, %v; want %q in .bashrc", why, file, err, reason.HomeToken)
	}
	linked := writeHome(t, map[string]string{"elsewhere/credentials": "made-up\n"})
	if err = os.Symlink("elsewhere/credentials", filepath.Join(linked, ".git-credentials")); err != nil {
		t.Fatal(err)
	}
	if why, file, err = HomeReason(linked, "", nil, true); err != nil || why != reason.HomeLinks || file != ".git-credentials" {
		t.Fatalf("HomeReason = %q, %q, %v; want %q at .git-credentials", why, file, err, reason.HomeLinks)
	}

	sentence := domain.CarriedOnlyReasonPrefix + " It cannot right now: " + reason.HomeToken.Words() + ". Fix that, or start a new session."
	if got := (&HeldError{Reason: reason.HomeToken, File: ".bashrc"}).Error(); got != sentence+"\nFile: ~/.bashrc" {
		t.Errorf("refusal = %q, want the sentence, then the file on its own line", got)
	}
	if got := (&HeldError{Reason: reason.CIWrite}).Error(); strings.Contains(got, "\n") {
		t.Errorf("refusal with no file = %q, want one line", got)
	}
}
