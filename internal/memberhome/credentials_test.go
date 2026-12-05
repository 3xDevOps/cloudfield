package memberhome

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadCredentialIsRootConfinedAndBounded(t *testing.T) {
	manager, err := New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	home, err := manager.Path("member-1")
	if err != nil {
		t.Fatal(err)
	}
	if mkdirErr := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); mkdirErr != nil {
		t.Fatal(mkdirErr)
	}
	want := []byte(`{"claudeAiOauth":{"accessToken":"secret"}}`)
	if writeErr := os.WriteFile(filepath.Join(home, claudeCredentialPath), want, 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	got, err := manager.ReadCredential("member-1", claudeCredentialPath, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("credential = %q, want %q", got, want)
	}
	if _, err := manager.ReadCredential("member-1", claudeCredentialPath, 8); err == nil {
		t.Fatal("oversized credential was accepted")
	}

	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, claudeCredentialPath)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, claudeCredentialPath)); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ReadCredential("member-1", claudeCredentialPath, 1024); err == nil {
		t.Fatal("symlink credential was accepted")
	}
}

func TestReadCredentialMissingAndUnsupported(t *testing.T) {
	manager, err := New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := manager.ReadCredential("member-1", codexCredentialPath, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("missing credential = %q, want nil", got)
	}
	if _, err := manager.ReadCredential("member-1", ".ssh/id_rsa", 1024); err == nil {
		t.Fatal("unsupported credential path accepted")
	}
}

func TestReadGitHubCredentialIsRootConfinedAndBounded(t *testing.T) {
	for _, attack := range []string{"regular", "oversized", "file symlink", "parent symlink", "hardlink"} {
		t.Run(attack, func(t *testing.T) {
			manager, err := New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
			if err != nil {
				t.Fatal(err)
			}
			home, err := manager.Path("member-1")
			if err != nil {
				t.Fatal(err)
			}
			got, err := manager.ReadCredential("member-1", githubCredentialPath, 1024)
			if err != nil || got != nil {
				t.Fatalf("missing GitHub credential: %q, %v", got, err)
			}
			dir := filepath.Join(home, ".config", "gh")
			if err = os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			outsideDir := t.TempDir()
			outside := filepath.Join(outsideDir, "hosts.yml")
			want := []byte("github.com:\n  user: octocat\n  oauth_token: test-only\n")
			if err = os.WriteFile(outside, want, 0o600); err != nil {
				t.Fatal(err)
			}
			credential := filepath.Join(home, githubCredentialPath)
			limit := int64(1024)
			switch attack {
			case "file symlink":
				err = os.Symlink(outside, credential)
			case "parent symlink":
				if err = os.Remove(dir); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(outsideDir, dir)
			case "hardlink":
				err = os.Link(outside, credential)
			default:
				err = os.WriteFile(credential, want, 0o600)
				if attack == "oversized" {
					limit = 8
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err = manager.ReadCredential("member-1", githubCredentialPath, limit)
			if attack == "regular" {
				if err != nil || string(got) != string(want) {
					t.Fatalf("GitHub credential: %q, %v", got, err)
				}
			} else if err == nil {
				t.Fatalf("%s credential accepted", attack)
			}
		})
	}
}

// A login file is written into the file already there, so whatever
// mounted it, as a container mounts a login file, reads the new content
// through the same inode. An absent one is created mode 0600 with its
// parents; a symlink or a hard link is refused and its target untouched.
func TestWriteCredentialWritesInPlace(t *testing.T) {
	manager, err := New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	err = manager.WriteCredential("member-0", claudeCredentialPath, 1024, func([]byte) ([]byte, error) { return []byte("{}"), nil })
	if has, _ := manager.HasHome("member-0"); !errors.Is(err, fs.ErrNotExist) || has {
		t.Fatalf("a write for a member with no home = %v, home made %v; want refused, none made", err, has)
	}
	home, err := manager.Path("member-1")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, claudeCredentialPath)
	if err = os.WriteFile(file, []byte(`{"claudeAiOauth":{"refreshToken":"made-up-old-and-longer"}}`), 0o640); err != nil {
		t.Fatal(err)
	}
	mounted, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mounted.Close() }()
	before, err := mounted.Stat()
	if err != nil {
		t.Fatal(err)
	}
	want := `{"claudeAiOauth":{"refreshToken":"made-up-new"}}`
	if err = manager.WriteCredential("member-1", claudeCredentialPath, 1024, func(current []byte) ([]byte, error) {
		if !strings.Contains(string(current), "made-up-old") {
			t.Errorf("write was given %q, want the file's content", current)
		}
		return []byte(want), nil
	}); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	seen, err := io.ReadAll(io.NewSectionReader(mounted, 0, 1024))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || string(seen) != want || after.Mode().Perm() != 0o640 {
		t.Fatalf("after the write the file is the same inode %v, mode %v, and what mounted it reads %q; want the same inode, its mode and %q",
			os.SameFile(before, after), after.Mode().Perm(), seen, want)
	}

	if err = manager.WriteCredential("member-1", codexCredentialPath, 1024, func(current []byte) ([]byte, error) {
		if current != nil {
			t.Errorf("write was given %q for an absent file", current)
		}
		return []byte(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	if info, statErr := os.Stat(filepath.Join(home, codexCredentialPath)); statErr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("a new login file: %v, %v; want mode 0600", info, statErr)
	}

	outside := filepath.Join(t.TempDir(), "outside")
	if err = os.WriteFile(outside, []byte("outside-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	gh := filepath.Join(home, githubCredentialPath)
	if err = os.MkdirAll(filepath.Dir(gh), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, plant := range map[string]func() error{
		"symlink":   func() error { return os.Symlink(outside, gh) },
		"hard link": func() error { return os.Link(outside, gh) },
	} {
		_ = os.Remove(gh)
		if err = plant(); err != nil {
			t.Fatal(err)
		}
		if err = manager.WriteCredential("member-1", githubCredentialPath, 1024, func([]byte) ([]byte, error) { return []byte("made-up"), nil }); err == nil {
			t.Fatalf("a %s was written through", name)
		}
		if data, _ := os.ReadFile(outside); string(data) != "outside-secret" {
			t.Fatalf("a %s let the write reach %q", name, data)
		}
	}
}
