package signinfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"
)

// Only the named fields of a login file are kept; every other one is
// named as dropped, and a file that is not a JSON object is refused
// without its content in the error.
func TestKeepCarriesOnlyNamedFields(t *testing.T) {
	claude := `{"claudeAiOauth":{"accessToken":"made-up-access","refreshToken":"made-up-refresh","subscriptionType":"max","gatewayUrl":"https://gw.example"},` +
		`"mcpOAuth":{"server":{"accessToken":"made-up-mcp"}},"pluginSecrets":"made-up-plugin"}`
	fields, dropped, err := Keep([]byte(claude), Fields[ClaudeFile])
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"claudeAiOauth.gatewayUrl", "mcpOAuth", "pluginSecrets"}; !slices.Equal(dropped, want) {
		t.Fatalf("dropped = %q, want %q", dropped, want)
	}
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"gw.example", "made-up-mcp", "made-up-plugin"} {
		if strings.Contains(string(out), leak) {
			t.Fatalf("kept %s: %s", leak, out)
		}
	}
	if !strings.Contains(string(out), "made-up-refresh") {
		t.Fatalf("kept %s, want the refresh token", out)
	}

	codex := `{"auth_mode":"chatgpt","tokens":{"refresh_token":"made-up","id_token":"x","extra":"y"},"OPENAI_API_KEY":null,"model_provider":"made-up-gateway"}`
	if _, dropped, err = Keep([]byte(codex), Fields[CodexFile]); err != nil || !slices.Equal(dropped, []string{"model_provider", "tokens.extra"}) {
		t.Fatalf("codex dropped %q, %v", dropped, err)
	}
	if _, dropped, err = Keep([]byte(`{"auth_mode":"proxy"}`), Fields[CodexFile]); err != nil || !slices.Equal(dropped, []string{`auth_mode "proxy"`}) {
		t.Fatalf("an unknown auth mode: dropped %q, %v", dropped, err)
	}
	typed := `{"claudeAiOauth":{"scopes":{"made-up":"nested"},"clientId":["made-up"],"expiresAt":1,"subscriptionType":null}}`
	if fields, dropped, err = Keep([]byte(typed), Fields[ClaudeFile]); err != nil || !slices.Equal(dropped, []string{"claudeAiOauth.clientId", "claudeAiOauth.scopes"}) ||
		string(fields["claudeAiOauth"]) != `{"expiresAt":1,"subscriptionType":null}` {
		t.Fatalf("structured values: kept %s, dropped %q, %v", fields["claudeAiOauth"], dropped, err)
	}
	for _, scopes := range []string{"null", "[null]", `["user:inference",null]`, `"user:inference"`} {
		if _, dropped, err = Keep([]byte(`{"claudeAiOauth":{"scopes":`+scopes+`}}`), Fields[ClaudeFile]); err != nil || !slices.Equal(dropped, []string{"claudeAiOauth.scopes"}) {
			t.Fatalf("scopes %s: dropped %q, %v; want it dropped", scopes, dropped, err)
		}
	}
	if _, dropped, err = Keep([]byte(`{"last_refresh":{"made-up":"nested"},"tokens":{"access_token":["made-up"]}}`), Fields[CodexFile]); err != nil ||
		!slices.Equal(dropped, []string{"last_refresh", "tokens.access_token"}) {
		t.Fatalf("structured codex values: dropped %q, %v", dropped, err)
	}
	if _, _, err = Keep([]byte(`["made-up-token"]`), Fields[ClaudeFile]); !errors.Is(err, ErrNotObject) || strings.Contains(err.Error(), "made-up") {
		t.Fatalf("a JSON array = %v, want ErrNotObject without the content", err)
	}
}

// Of gh's hosts.yml only the github.com entry's token, user and protocol
// are kept, the token taken from the active user when the entry has none;
// every other host and key is named as dropped.
func TestGitHubFieldsKeepsOnlyGitHubCom(t *testing.T) {
	hosts := "github.com:\n  user: octo-test\n  oauth_token: made-up-gh\n  git_protocol: https\n  extra_key: made-up-extra\n  users:\n    octo-test:\n      oauth_token: made-up-gh\n" +
		"ghe.example.com:\n  user: other\n  oauth_token: made-up-ghe\n"
	fields, dropped, err := GitHubFields([]byte(hosts))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(slices.Sorted(maps.Keys(fields)), []string{"git_protocol", "oauth_token", "user"}) || !slices.Equal(dropped, []string{"ghe.example.com", "github.com.extra_key", "github.com.users"}) {
		t.Fatalf("fields %v, dropped %q", fields, dropped)
	}
	if string(fields["oauth_token"]) != `"made-up-gh"` {
		t.Fatalf("token = %s", fields["oauth_token"])
	}
	multi := "github.com:\n  user: octo-test\n  users:\n    octo-test:\n      oauth_token: made-up-active\n    other:\n      oauth_token: made-up-other\n"
	if fields, _, err = GitHubFields([]byte(multi)); err != nil || string(fields["oauth_token"]) != `"made-up-active"` {
		t.Fatalf("token from users = %s, %v", fields["oauth_token"], err)
	}
	if fields, _, err = GitHubFields([]byte("ghe.example.com:\n  oauth_token: made-up\n")); err != nil || fields != nil {
		t.Fatalf("no github.com entry = %v, %v", fields, err)
	}
	if _, _, err = GitHubFields([]byte("- made-up-token\n")); err == nil || strings.Contains(err.Error(), "made-up") {
		t.Fatalf("a YAML list = %v, want an error without the content", err)
	}
}

// A hosts.yml not in the shape gh writes is refused, never expanded, and
// its content stays out of the error: an alias cannot make user show
// another value, nor a merge key pull another host's token.
func TestGitHubFieldsRefusesWhatGhDoesNotWrite(t *testing.T) {
	bomb := "a: &a [made-up-x, made-up-x, made-up-x, made-up-x, made-up-x, made-up-x, made-up-x, made-up-x, made-up-x]\n"
	for i := range 9 {
		bomb += fmt.Sprintf("%c: &%c [*%c, *%c, *%c, *%c, *%c, *%c, *%c, *%c, *%c]\n", 'b'+i, 'b'+i, 'a'+i, 'a'+i, 'a'+i, 'a'+i, 'a'+i, 'a'+i, 'a'+i, 'a'+i, 'a'+i)
	}
	bomb += "github.com:\n  oauth_token: made-up-gh\n  user: *j\n"
	for name, hosts := range map[string]string{
		"an alias bomb":       bomb,
		"an alias for user":   "github.com:\n  oauth_token: &t made-up-gh\n  user: *t\n",
		"a merge key":         "ghe.example.com: &other\n  oauth_token: made-up-ghe\ngithub.com:\n  <<: *other\n  user: octo-test\n",
		"an anchor":           "github.com: &g\n  oauth_token: made-up-gh\n",
		"a list":              "github.com:\n  oauth_token: made-up-gh\n  extra: [made-up-a]\n",
		"a tag":               "github.com:\n  oauth_token: !!str made-up-gh\n",
		"a repeated key":      "github.com:\n  user: octo-test\n  user: made-up-other\n  oauth_token: made-up-gh\n",
		"a noncomparable key": "github.com:\n  ? [made-up-a]\n  : made-up-b\n  oauth_token: made-up-gh\n",
		"too deep":            "github.com:\n  users:\n    octo-test:\n      x:\n        oauth_token: made-up-gh\n",
		"too large":           "github.com:\n  oauth_token: made-up-gh\n  user: " + strings.Repeat("x", githubMaxBytes) + "\n",
		"deep nesting":        "github.com: " + strings.Repeat("[", 5000) + strings.Repeat("]", 5000) + "\n",
	} {
		fields, _, err := GitHubFields([]byte(hosts))
		if err == nil || fields != nil || strings.Contains(err.Error(), "made-up") {
			t.Errorf("%s = %v, %v; want refused without the content", name, fields, err)
		}
	}
}

// A sealed payload is an ASCII-armored age file with one scrypt stanza at
// work factor 18, which the passphrase alone opens.
func TestSealIsAnArmoredAgeFileAtFactor18(t *testing.T) {
	p := Payload{Format: Format, ExportedAt: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC),
		SignIns: []SignIn{{Agent: Linear, Slot: DefaultSlot, Fields: map[string]json.RawMessage{"api_key": json.RawMessage(`"made-up-linear"`)}}}}
	const pass = "fixture-passphrase-for-tests"
	sealed, err := Seal(p, pass)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(sealed, []byte(armor.Header+"\n")) || bytes.Contains(sealed, []byte("made-up-linear")) {
		t.Fatalf("sealed file:\n%s", sealed)
	}
	raw, err := io.ReadAll(armor.NewReader(bytes.NewReader(sealed)))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`\Aage-encryption\.org/v1\n-> scrypt \S+ 18\n\S+\n--- `).Match(raw) {
		t.Fatalf("header = %q, want one scrypt stanza at work factor 18", raw[:min(len(raw), 120)])
	}
	id, err := age.NewScryptIdentity(pass)
	if err != nil {
		t.Fatal(err)
	}
	id.SetMaxWorkFactor(WorkFactor)
	r, err := age.Decrypt(armor.NewReader(bytes.NewReader(sealed)), id)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	var got Payload
	if err = json.Unmarshal(plain, &got); err != nil || got.Format != 1 || len(got.SignIns) != 1 || string(got.SignIns[0].Fields["api_key"]) != `"made-up-linear"` {
		t.Fatalf("decrypted %s, %v", plain, err)
	}
	wrong, err := age.NewScryptIdentity("not-the-fixture-passphrase")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = age.Decrypt(armor.NewReader(bytes.NewReader(sealed)), wrong); err == nil {
		t.Fatal("a wrong passphrase opened the file")
	}
}

// A made passphrase is ten words of the age tool's list joined by "-".
func TestPassphraseIsTenWords(t *testing.T) {
	a, b := Passphrase(), Passphrase()
	words := strings.Split(a, "-")
	if len(wordlist) != 2048 || len(words) != 10 || a == b {
		t.Fatalf("list %d words, passphrases %q and %q", len(wordlist), a, b)
	}
	for _, w := range words {
		if !slices.Contains(wordlist, w) {
			t.Fatalf("%q is not on the list", w)
		}
	}
}
