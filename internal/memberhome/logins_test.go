package memberhome

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func newTestLogins(t *testing.T) *Logins {
	t.Helper()
	l, err := NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func writeLoginFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

const (
	subscriptionLogin = `{"claudeAiOauth":{"accessToken":"test-access-one","refreshToken":"test-refresh-one","expiresAt":4102444800000,"subscriptionType":"max"}}`
	cachedAccount     = `{"oauthAccount":{"emailAddress":"ada@example.test","organizationUuid":"org-test-one","organizationName":"Ada's Org"}}`
)

// A login's directory is owner-only, holds its own files, and two logins of
// one member never share one.
func TestLoginDirectoriesAreOwnerOnlyAndSeparate(t *testing.T) {
	l := newTestLogins(t)
	one, err := l.Add("mem-ada", "claude", "lgn-one0000000")
	if err != nil {
		t.Fatal(err)
	}
	two, err := l.Add("mem-ada", "claude", "lgn-two0000000")
	if err != nil {
		t.Fatal(err)
	}
	if one == two || filepath.Dir(one) != filepath.Dir(two) {
		t.Fatalf("login directories %s and %s; want two beside each other", one, two)
	}
	for _, check := range []struct {
		path string
		mode fs.FileMode
	}{
		{one, 0o700}, {filepath.Join(one, LoginAnthropic), 0o700}, {filepath.Join(one, LoginCredentials), 0o600},
		{filepath.Join(l.Root(), "mem-ada"), 0o700}, {filepath.Join(l.Root(), "mem-ada", "claude"), 0o700},
	} {
		info, err := os.Stat(check.path)
		if err != nil || info.Mode().Perm() != check.mode {
			t.Fatalf("%s: %v, %v; want mode %o", check.path, info, err, check.mode)
		}
	}
	a, _ := os.Stat(filepath.Join(one, LoginCredentials))
	b, _ := os.Stat(filepath.Join(two, LoginCredentials))
	if os.SameFile(a, b) {
		t.Fatal("two logins share one credentials file")
	}
	if _, err := l.Add("mem-ada", "claude", "lgn-one0000000"); err == nil {
		t.Fatal("creating a login over an existing one succeeded")
	}
	for _, bad := range []struct {
		member domain.MemberID
		agent  string
		id     domain.LoginID
	}{{"mem-ada", "claude", domain.DefaultLogin}, {"mem-ada", "claude", ""}, {"mem-ada", "../x", "lgn-x"}, {"../mem", "claude", "lgn-x"}, {"mem-ada", "claude", "lgn-../x"}} {
		if _, err := l.Path(bad.member, bad.agent, bad.id); err == nil {
			t.Errorf("Path(%q, %q, %q) succeeded", bad.member, bad.agent, bad.id)
		}
	}
}

// Inspect tells what a sign-in left: a subscription, a keyless Console
// sign-in, a Console API key, or nothing.
func TestInspectReadsWhatTheSignInSaved(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  LoginIdentity
	}{
		{"nothing", nil, LoginIdentity{}},
		{"subscription", map[string]string{LoginCredentials: subscriptionLogin, LoginConfig: cachedAccount},
			LoginIdentity{Kind: LoginSubscription, Plan: "max", Email: "ada@example.test", OrganizationID: "org-test-one", OrganizationName: "Ada's Org"}},
		{"console", map[string]string{
			"anthropic/configs/default.json":     `{"authentication":{"type":"user_oauth"}}`,
			"anthropic/credentials/default.json": `{"access_token":"test-console-access","refresh_token":"test-console-refresh"}`,
			LoginConfig:                          cachedAccount,
		}, LoginIdentity{Kind: LoginConsole, Email: "ada@example.test", OrganizationID: "org-test-one", OrganizationName: "Ada's Org"}},
		{"api key", map[string]string{LoginConfig: `{"primaryApiKey":"test-not-a-key"}`}, LoginIdentity{Kind: LoginAPIKey}},
		{"federation profile", map[string]string{"anthropic/configs/default.json": `{"authentication":{"type":"oidc_federation"}}`}, LoginIdentity{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newTestLogins(t)
			dir, err := l.Add("mem-ada", "claude", "lgn-one0000000")
			if err != nil {
				t.Fatal(err)
			}
			for rel, content := range tc.files {
				writeLoginFile(t, dir, rel, content)
			}
			got, err := l.Inspect("mem-ada", "claude", "lgn-one0000000")
			if err != nil || got != tc.want {
				t.Fatalf("Inspect = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

// A home holding several sign-ins is labelled subscription, then API key,
// then keyless Console sign-in.
func TestClaudeIdentityOrderOfSeveralSignIns(t *testing.T) {
	sub := map[string]string{claudeCredentialPath: subscriptionLogin}
	key := map[string]string{claudeConfigPath: `{"primaryApiKey":"test-not-a-key"}`}
	legacyKey := map[string]string{claudeLegacyConfigPath: `{"primaryApiKey":"test-not-a-key"}`}
	profile := map[string]string{
		AnthropicProfileDir + "/configs/default.json":     `{"authentication":{"type":"user_oauth"}}`,
		AnthropicProfileDir + "/credentials/default.json": `{"access_token":"test-console-access","refresh_token":"test-console-refresh"}`,
	}
	for _, tc := range []struct {
		name  string
		files []map[string]string
		want  string
	}{
		{"none", nil, ""},
		{"subscription", []map[string]string{sub}, LoginSubscription},
		{"api key", []map[string]string{key}, LoginAPIKey},
		{"legacy api key", []map[string]string{legacyKey}, LoginAPIKey},
		{"profile", []map[string]string{profile}, LoginConsole},
		{"subscription and api key", []map[string]string{sub, key}, LoginSubscription},
		{"subscription and profile", []map[string]string{sub, profile}, LoginSubscription},
		{"api key and profile", []map[string]string{key, profile}, LoginAPIKey},
		{"all three", []map[string]string{sub, key, profile}, LoginSubscription},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, files := range tc.files {
				for rel, content := range files {
					writeLoginFile(t, dir, rel, content)
				}
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			got, err := claudeIdentity(root, claudeCredentialPath, []string{claudeLegacyConfigPath, claudeConfigPath}, AnthropicProfileDir)
			if err != nil || got.Kind != tc.want {
				t.Fatalf("claudeIdentity = %+v, %v; want kind %q", got, err, tc.want)
			}
		})
	}
}

// Settle keeps what identifies the login and drops the sign-in's scratch,
// so the configuration copy that held an account and any backups of it go.
func TestSettleKeepsTheIdentityAndDropsTheScratch(t *testing.T) {
	l := newTestLogins(t)
	dir, err := l.Add("mem-ada", "claude", "lgn-one0000000")
	if err != nil {
		t.Fatal(err)
	}
	writeLoginFile(t, dir, LoginCredentials, subscriptionLogin)
	writeLoginFile(t, dir, LoginConfig, cachedAccount)
	writeLoginFile(t, dir, "backups/.claude.json.backup.1", cachedAccount)
	writeLoginFile(t, dir, loginLegacyMask, "")
	identity, err := l.Inspect("mem-ada", "claude", "lgn-one0000000")
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Settle("mem-ada", "claude", "lgn-one0000000", identity); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{LoginConfig, LoginBackups, loginLegacyMask} {
		if _, statErr := os.Lstat(filepath.Join(dir, gone)); !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("%s after Settle: %v; want it gone", gone, statErr)
		}
	}
	if got, idErr := l.Identity("mem-ada", "claude", "lgn-one0000000"); idErr != nil || got != identity {
		t.Fatalf("Identity = %+v, %v; want %+v", got, idErr, identity)
	}
	data, err := l.ReadCredential("mem-ada", "claude", "lgn-one0000000", 1<<20)
	if err != nil || string(data) != subscriptionLogin {
		t.Fatalf("ReadCredential = %q, %v; want the login file", data, err)
	}
}

// A login file planted as a symlink is refused, not followed.
func TestLoginReadsRefuseASymlink(t *testing.T) {
	l := newTestLogins(t)
	dir, err := l.Add("mem-ada", "claude", "lgn-one0000000")
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "elsewhere.json")
	writeLoginFile(t, filepath.Dir(outside), filepath.Base(outside), subscriptionLogin)
	if err := os.Remove(filepath.Join(dir, LoginCredentials)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, LoginCredentials)); err != nil {
		t.Fatal(err)
	}
	if data, err := l.ReadCredential("mem-ada", "claude", "lgn-one0000000", 1<<20); err == nil {
		t.Fatalf("ReadCredential through a symlink = %q; want a refusal", data)
	}
	if got, err := l.Inspect("mem-ada", "claude", "lgn-one0000000"); err == nil {
		t.Fatalf("Inspect through a symlink = %+v; want a refusal", got)
	}
}

// A malformed login file's error names the file and never quotes it.
func TestLoginParseErrorsQuoteNothing(t *testing.T) {
	l := newTestLogins(t)
	dir, err := l.Add("mem-ada", "claude", "lgn-one0000000")
	if err != nil {
		t.Fatal(err)
	}
	writeLoginFile(t, dir, LoginCredentials, `{"claudeAiOauth":{"accessToken":"test-access-one"`)
	_, err = l.Inspect("mem-ada", "claude", "lgn-one0000000")
	if err == nil || containsAny(err.Error(), "test-access-one", "claudeAiOauth") {
		t.Fatalf("Inspect of a torn file: %v; want an error that quotes nothing", err)
	}
}

func containsAny(s string, subs ...string) bool {
	return slices.ContainsFunc(subs, func(sub string) bool { return strings.Contains(s, sub) })
}

// List and Move see each login directory, and Move gives one to another
// member as a merge does.
func TestLoginsListAndMove(t *testing.T) {
	l := newTestLogins(t)
	for _, id := range []domain.LoginID{"lgn-one0000000", "lgn-two0000000"} {
		if _, err := l.Add("mem-bo", "claude", id); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Move("mem-bo", "mem-ada", "claude", "lgn-two0000000"); err != nil {
		t.Fatal(err)
	}
	ada, err := l.List("mem-ada")
	if err != nil || len(ada) != 1 || ada[0].ID != "lgn-two0000000" {
		t.Fatalf("Ada's logins = %+v, %v; want the moved one", ada, err)
	}
	all, err := l.List("")
	if err != nil || len(all) != 2 {
		t.Fatalf("every login = %+v, %v; want two", all, err)
	}
	if err := l.RemoveMember("mem-bo"); err != nil {
		t.Fatal(err)
	}
	if bo, err := l.List("mem-bo"); err != nil || len(bo) != 0 {
		t.Fatalf("Bo's logins after removal = %+v, %v; want none", bo, err)
	}
}

// What a sign-in container wrote reaches the owner's terminal and
// dashboard only when it is short and printable, and a profile selector is
// never made a path unless it is a plain name.
func TestIdentityKeepsOnlyCleanFields(t *testing.T) {
	l := newTestLogins(t)
	dir, err := l.Add("mem-ada", "claude", "lgn-one0000000")
	if err != nil {
		t.Fatal(err)
	}
	writeLoginFile(t, dir, LoginCredentials, subscriptionLogin)
	writeLoginFile(t, dir, LoginConfig, `{"oauthAccount":{"emailAddress":"ada@example.test\u001b[31m","organizationUuid":"`+strings.Repeat("o", 300)+`","organizationName":"Ada's \u202eOrg"}}`)
	got, err := l.Inspect("mem-ada", "claude", "lgn-one0000000")
	if err != nil || got != (LoginIdentity{Kind: LoginSubscription, Plan: "max"}) {
		t.Fatalf("Inspect = %+v, %v; want the control-character email, the long organisation and the bidirectional override dropped", got, err)
	}
	console, err := l.Add("mem-ada", "claude", "lgn-two0000000")
	if err != nil {
		t.Fatal(err)
	}
	writeLoginFile(t, console, "anthropic/active_config", "test-not-a-name/../"+strings.Repeat("x", 400))
	got, err = l.Inspect("mem-ada", "claude", "lgn-two0000000")
	if got.Kind != "" || (err != nil && strings.Contains(err.Error(), "test-not-a-name")) {
		t.Fatalf("Inspect with a damaged selector = %+v, %v; want no login and no error quoting it", got, err)
	}
	writeLoginFile(t, console, "anthropic/active_config", "test-not-a-name/../x")
	if got, err := l.Inspect("mem-ada", "claude", "lgn-two0000000"); err != nil || got.Kind != "" {
		t.Fatalf("Inspect with a path for a selector = %+v, %v; want no login", got, err)
	}
}

// A configuration file too large to read for an identity leaves the
// account unknown and still tells the kind from the login file.
func TestIdentityOfAnOversizedConfiguration(t *testing.T) {
	l := newTestLogins(t)
	dir, err := l.Add("mem-ada", "claude", "lgn-one0000000")
	if err != nil {
		t.Fatal(err)
	}
	writeLoginFile(t, dir, LoginCredentials, subscriptionLogin)
	writeLoginFile(t, dir, LoginConfig, `{"pad":"`+strings.Repeat("p", maxIdentityConfigBytes)+`"}`)
	if got, err := l.Inspect("mem-ada", "claude", "lgn-one0000000"); err != nil || got != (LoginIdentity{Kind: LoginSubscription, Plan: "max"}) {
		t.Fatalf("Inspect = %+v, %v", got, err)
	}
}

// An identity field with a line or paragraph separator is dropped, as one
// with a control character is; so is a name written with a zero-width
// non-joiner or joiner, which some scripts use between letters.
func TestIdentityDropsSeparatorsAndZeroWidthJoiners(t *testing.T) {
	for _, name := range []string{"Ada\u2028Org", "Ada\u2029Org", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645", "\u0915\u094d\u200d\u0937"} {
		l := newTestLogins(t)
		dir, err := l.Add("mem-ada", "claude", "lgn-one0000000")
		if err != nil {
			t.Fatal(err)
		}
		writeLoginFile(t, dir, LoginCredentials, subscriptionLogin)
		writeLoginFile(t, dir, LoginConfig, `{"oauthAccount":{"emailAddress":"ada@example.test","organizationUuid":"org-ada","organizationName":"`+name+`"}}`)
		got, err := l.Inspect("mem-ada", "claude", "lgn-one0000000")
		if err != nil || got.OrganizationName != "" || got.Email != "ada@example.test" {
			t.Fatalf("Inspect with organisation %q = %+v, %v; want the name dropped and the rest kept", name, got, err)
		}
	}
}
