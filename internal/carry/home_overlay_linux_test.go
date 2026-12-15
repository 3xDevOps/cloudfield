package carry

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// confinedStart hides, as a confined Docker start does, the paths
// HiddenHomePaths finds in home and the overlay, and returns them.
func confinedStart(t *testing.T, home, overlay string) []string {
	t.Helper()
	hidden, err := HiddenHomePaths(home, filepath.Join(overlay, "upper"), nil)
	if err != nil {
		t.Fatal(err)
	}
	m := runtime.Mount{HostPath: home, ContainerPath: "/root", Overlay: overlay, Hidden: strings.Join(hidden, "\n")}
	if err := runtime.WriteHidden(m); err != nil {
		t.Fatal(err)
	}
	return hidden
}

func newOverlay(t *testing.T) string {
	t.Helper()
	overlay := t.TempDir()
	if err := os.Mkdir(filepath.Join(overlay, "upper"), 0o755); err != nil {
		t.Fatal(err)
	}
	return overlay
}

func TestConfinedSecondStartKeepsCredentialGitConfigHidden(t *testing.T) {
	files := map[string]string{
		".gitconfig":       "[user]\n\tname = Made Up\n[credential]\n\thelper = \"!f() { echo password=made-up; }; f\"\n[include]\n\tpath = .config/git/work\n",
		".config/git/work": "[url \"https://made-up:made-up@example.invalid/\"]\n\tinsteadOf = https://example.invalid/\n",
	}
	want := []string{".gitconfig", ".config/git/work"}
	placeholders := func(t *testing.T, overlay string) {
		t.Helper()
		for _, rel := range want {
			data, err := os.ReadFile(filepath.Join(overlay, "upper", rel))
			if err != nil || string(data) != runtime.HiddenPlaceholder {
				t.Errorf("upper %s = %q, %v; want the placeholder", rel, data, err)
			}
		}
	}

	t.Run("placeholder left by the first start", func(t *testing.T) {
		home, overlay := writeHome(t, files), newOverlay(t)
		for start := 1; start <= 2; start++ {
			if hidden := confinedStart(t, home, overlay); !containsAll(hidden, want) {
				t.Fatalf("start %d: hidden = %v; want %v among them", start, hidden, want)
			}
		}
		placeholders(t, overlay)
	})

	t.Run("placeholder the session removed", func(t *testing.T) {
		home, overlay := writeHome(t, files), newOverlay(t)
		confinedStart(t, home, overlay)
		whiteout := filepath.Join(overlay, "upper", ".gitconfig")
		if err := os.Remove(whiteout); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mknod(whiteout, syscall.S_IFCHR, 0); err != nil {
			t.Skipf("make a whiteout: %v", err)
		}
		if hidden := confinedStart(t, home, overlay); !containsAll(hidden, want) {
			t.Fatalf("second start: hidden = %v; want %v among them", hidden, want)
		}
		placeholders(t, overlay)
	})
}

// A key an earlier start wrote to .ssh in the overlay, with no .ssh in the
// home, is hidden.
func TestConfinedMoveHidesUpperOnlySSH(t *testing.T) {
	home := writeHome(t, map[string]string{".gitconfig": "[user]\n\tname = Made Up\n"})
	overlay := newOverlay(t)
	key := filepath.Join(overlay, "upper", ".ssh", "id_ed25519")
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, []byte("made-up key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if hidden := confinedStart(t, home, overlay); !slices.Contains(hidden, ".ssh") {
		t.Fatalf("hidden = %v; want .ssh", hidden)
	}
	if data, err := os.ReadFile(filepath.Join(overlay, "upper", ".ssh")); err != nil || string(data) != runtime.HiddenPlaceholder {
		t.Errorf("upper .ssh = %q, %v; want the placeholder", data, err)
	}
}

// Without reset, as while a sandbox has the overlay mounted, a link the
// session left stays in the overlay and gives home_links.
func TestOverlayLinksStayWithoutReset(t *testing.T) {
	home := writeHome(t, map[string]string{"elsewhere/hosts.yml": "made-up\n"})
	upper := filepath.Join(newOverlay(t), "upper")
	link := filepath.Join(upper, ".git-credentials")
	if err := os.Symlink("elsewhere/hosts.yml", link); err != nil {
		t.Fatal(err)
	}
	got, _, err := HomeReason(home, upper, nil, false)
	if err != nil || got != reason.HomeLinks {
		t.Fatalf("HomeReason = %q, %v; want %q", got, err, reason.HomeLinks)
	}
	if target, err := os.Readlink(link); err != nil || target != "elsewhere/hosts.yml" {
		t.Errorf("upper .git-credentials = %q, %v; want the link kept", target, err)
	}
}

func containsAll(got, want []string) bool {
	for _, w := range want {
		if !slices.Contains(got, w) {
			return false
		}
	}
	return true
}

// Links the session put in the overlay at or on the way to a path a
// confined start hides or reads are removed before the reasons, so they
// give none; the home is untouched.
func TestOverlayLinksAreResetBeforeTheReasons(t *testing.T) {
	home := writeHome(t, map[string]string{".gitconfig": "[user]\n\tname = Made Up\n", "elsewhere/hosts.yml": "made-up\n"})
	overlay := newOverlay(t)
	upper := filepath.Join(overlay, "upper")
	if err := os.Symlink("elsewhere/hosts.yml", filepath.Join(upper, ".git-credentials")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere", filepath.Join(upper, ".config")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(upper, ".gitconfig"), []byte("[user]\n\tname = Made Up\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(upper, ".gitconfig"), filepath.Join(upper, "other-name")); err != nil {
		t.Fatal(err)
	}
	got, _, err := HomeReason(home, upper, nil, true)
	if err != nil || got != "" {
		t.Fatalf("HomeReason = %q, %v; want none", got, err)
	}
	for _, rel := range []string{".git-credentials", ".config", ".gitconfig"} {
		if _, err := os.Lstat(filepath.Join(upper, rel)); !os.IsNotExist(err) {
			t.Errorf("upper %s: %v; want it removed", rel, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(upper, "other-name")); err != nil || len(data) == 0 {
		t.Errorf("upper other-name = %q, %v; want the session's file kept under its other name", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(home, ".gitconfig")); err != nil || string(data) != "[user]\n\tname = Made Up\n" {
		t.Errorf("home .gitconfig = %q, %v; want it untouched", data, err)
	}
}
