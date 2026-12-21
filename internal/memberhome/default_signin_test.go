package memberhome

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const (
	signedInClaude = `{"claudeAiOauth":{"accessToken":"fixture-access","refreshToken":"fixture-refresh","subscriptionType":"max"}}`
	signedInCodex  = `{"auth_mode":"chatgpt","tokens":{"access_token":"fixture-access","refresh_token":"fixture-refresh","account_id":"fixture-account"}}`
)

var signInAccountKeys = []string{"oauthAccount", "userID"}

func readHomeFile(t *testing.T, home, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A sign-in of the default login runs in a home of its own. What it saved
// there replaces the login file in the member's home and the account keys
// of Claude Code's configuration file, and nothing else of that file.
func TestADefaultSignInReplacesTheLoginInTheHome(t *testing.T) {
	manager, home, _ := newLoginHomes(t)
	writeHomeFile(t, home, ".claude.json", `{"numStartups":4,"oauthAccount":{"emailAddress":"old@example.test"},"userID":"old"}`)
	layer := t.TempDir()
	writeHomeFile(t, layer, ".claude/.credentials.json", signedInClaude)
	writeHomeFile(t, layer, ".claude.json", `{"firstStartTime":"sign-in","oauthAccount":{"emailAddress":"ada@example.test"}}`)

	in, err := ReadDefaultSignIn(layer, "claude", signInAccountKeys)
	if err != nil || in.Identity.Kind != LoginSubscription || in.Identity.Email != "ada@example.test" {
		t.Fatalf("the sign-in read as %+v, %v; want Ada's subscription", in.Identity, err)
	}
	if err = manager.SaveDefaultSignIn("owner", "claude", []byte("{}"), in, signInAccountKeys); err != nil {
		t.Fatal(err)
	}
	if got := readHomeFile(t, home, ".claude/.credentials.json"); got != signedInClaude {
		t.Fatalf("the home's login file = %s; want the sign-in's", got)
	}
	var config map[string]json.RawMessage
	if err = json.Unmarshal([]byte(readHomeFile(t, home, ".claude.json")), &config); err != nil {
		t.Fatal(err)
	}
	if string(config["numStartups"]) != "4" || string(config["oauthAccount"]) != `{"emailAddress":"ada@example.test"}` {
		t.Fatalf("the home's configuration file = %v; want its own settings and the sign-in's account", config)
	}
	for _, gone := range []string{"userID", "firstStartTime"} {
		if _, ok := config[gone]; ok {
			t.Fatalf("the home's configuration file holds %s: an account key the sign-in left out goes, and no other key of the sign-in's arrives", gone)
		}
	}
}

func TestADefaultSignInOfCodexMakesTheLoginFile(t *testing.T) {
	manager, home, _ := newLoginHomes(t)
	layer := t.TempDir()
	if in, err := ReadDefaultSignIn(layer, "codex", nil); err != nil || in.Identity.Kind != "" {
		t.Fatalf("a sign-in that saved nothing read as %+v, %v; want no login", in.Identity, err)
	}
	writeHomeFile(t, layer, ".codex/auth.json", signedInCodex)
	in, err := ReadDefaultSignIn(layer, "codex", nil)
	if err != nil || in.Identity.Kind != LoginSubscription {
		t.Fatalf("the sign-in read as %+v, %v; want a ChatGPT login", in.Identity, err)
	}
	if err = manager.SaveDefaultSignIn("owner", "codex", nil, in, nil); err != nil {
		t.Fatal(err)
	}
	if got := readHomeFile(t, home, ".codex/auth.json"); got != signedInCodex {
		t.Fatalf("the home's login file = %s; want the sign-in's", got)
	}
}

// The login file the home held when the sign-in was reserved is what the
// sign-in replaces: one that changed since, is a symlink or has a second
// name stays as it is.
func TestADefaultSignInLeavesALoginItDidNotExpect(t *testing.T) {
	layer := t.TempDir()
	writeHomeFile(t, layer, ".claude/.credentials.json", signedInClaude)
	in, err := ReadDefaultSignIn(layer, "claude", signInAccountKeys)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("changed", func(t *testing.T) {
		manager, home, _ := newLoginHomes(t)
		if err := manager.SaveDefaultSignIn("owner", "claude", []byte(`{"earlier":true}`), in, signInAccountKeys); !errors.Is(err, ErrConfigConflict) {
			t.Fatalf("replacing a login that changed = %v; want ErrConfigConflict", err)
		}
		if got := readHomeFile(t, home, ".claude/.credentials.json"); got != "{}" {
			t.Fatalf("the home's login file = %s; want it unchanged", got)
		}
	})
	t.Run("symlink", func(t *testing.T) {
		manager, home, _ := newLoginHomes(t)
		outside := filepath.Join(t.TempDir(), "outside.json")
		if err := os.WriteFile(outside, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(home, ".claude", ".credentials.json")
		if err := errors.Join(os.Remove(link), os.Symlink(outside, link)); err != nil {
			t.Fatal(err)
		}
		if err := manager.SaveDefaultSignIn("owner", "claude", []byte("{}"), in, signInAccountKeys); err == nil {
			t.Fatal("a login file that is a symlink was written through")
		}
		if got := readHomeFile(t, filepath.Dir(outside), "outside.json"); got != "{}" {
			t.Fatalf("the file outside the home = %s; want it unchanged", got)
		}
	})
	t.Run("second name", func(t *testing.T) {
		manager, home, _ := newLoginHomes(t)
		if err := os.Link(filepath.Join(home, ".claude", ".credentials.json"), filepath.Join(home, "kept")); err != nil {
			t.Fatal(err)
		}
		if err := manager.SaveDefaultSignIn("owner", "claude", []byte("{}"), in, signInAccountKeys); err == nil {
			t.Fatal("a login file with a second name was written")
		}
		if got := readHomeFile(t, home, "kept"); got != "{}" {
			t.Fatalf("the file under its second name = %s; want it unchanged", got)
		}
	})
	t.Run("sign-in symlink", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "outside.json")
		if err := os.WriteFile(outside, []byte(signedInClaude), 0o600); err != nil {
			t.Fatal(err)
		}
		planted := t.TempDir()
		if err := errors.Join(os.Mkdir(filepath.Join(planted, ".claude"), 0o700), os.Symlink(outside, filepath.Join(planted, ".claude", ".credentials.json"))); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadDefaultSignIn(planted, "claude", signInAccountKeys); err == nil {
			t.Fatalf("a sign-in whose login file is a symlink read as %+v; want it refused", got.Identity)
		}
	})
}
