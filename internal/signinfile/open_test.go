package signinfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"
)

const testPassphrase = "made-up-passphrase-for-this-test"

func testPayload() Payload {
	return Payload{Format: Format, ExportedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), SignIns: []SignIn{
		{Agent: Claude, Slot: DefaultSlot, Account: Account{Plan: "max", Email: "ada@example.com"},
			Fields: map[string]json.RawMessage{"claudeAiOauth": json.RawMessage(`{"refreshToken":"made-up-refresh","scopes":["user:inference"]}`)}},
		{Agent: Claude, Slot: "work", Fields: map[string]json.RawMessage{"claudeAiOauth": json.RawMessage(`{"accessToken":"made-up-access"}`)}},
		{Agent: Codex, Slot: DefaultSlot, Fields: map[string]json.RawMessage{"auth_mode": json.RawMessage(`"apikey"`), "OPENAI_API_KEY": json.RawMessage(`"made-up-key"`)}},
		{Agent: GitHub, Slot: DefaultSlot, Account: Account{User: "octo-test"},
			Fields: map[string]json.RawMessage{"oauth_token": json.RawMessage(`"made-up-gh"`), "user": json.RawMessage(`"octo-test"`)}},
		{Agent: Linear, Slot: DefaultSlot, Fields: map[string]json.RawMessage{"api_key": json.RawMessage(`"made-up-linear"`)}},
	}}
}

// sealAt is Seal at another work factor, as no Cloudfield writes.
func sealAt(t *testing.T, p Payload, factor int) []byte {
	t.Helper()
	plain, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return sealPlain(t, plain, factor)
}

// sealPlain encrypts plain as Seal does a payload, at factor.
func sealPlain(t *testing.T, plain []byte, factor int) []byte {
	t.Helper()
	r, err := age.NewScryptRecipient(testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	r.SetWorkFactor(factor)
	var out bytes.Buffer
	a := armor.NewWriter(&out)
	w, err := age.Encrypt(a, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A file Seal wrote opens to its payload. A wrong passphrase and a
// damaged file give one error, which holds neither the passphrase nor the
// file; a file at another work factor, and one over 1 MiB, are refused
// before scrypt runs.
func TestOpenRefusesAllButTheFileSealWrites(t *testing.T) {
	sealed, err := Seal(testPayload(), testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Open(sealed, testPassphrase)
	if err != nil || len(p.SignIns) != 5 || p.SignIns[1].Slot != "work" || !p.ExportedAt.Equal(testPayload().ExportedAt) {
		t.Fatalf("Open = %+v, %v; want the payload", p, err)
	}

	damaged := bytes.Clone(sealed)
	end := bytes.LastIndex(damaged, []byte(armor.Footer)) - 10
	damaged[end] = map[bool]byte{true: 'B', false: 'A'}[damaged[end] == 'A']
	_, wrong := Open(sealed, "made-up-wrong-passphrase")
	_, broken := Open(damaged, testPassphrase)
	if !errors.Is(wrong, ErrOpen) || !errors.Is(broken, ErrOpen) || wrong.Error() != broken.Error() {
		t.Fatalf("a wrong passphrase = %v, a damaged file = %v; want the same error", wrong, broken)
	}
	if strings.Contains(wrong.Error(), "made-up") {
		t.Fatalf("the error %q quotes the passphrase", wrong)
	}

	for _, factor := range []int{17, 19} {
		if _, err = Open(sealAt(t, testPayload(), factor), testPassphrase); !errors.Is(err, ErrWorkFactor) {
			t.Fatalf("a file at work factor %d = %v, want refused", factor, err)
		}
	}
	big := append(bytes.Clone(sealed), bytes.Repeat([]byte("\n"), MaxFile)...)
	if _, err = Open(big, testPassphrase); err == nil || !strings.Contains(err.Error(), "over the 1048576-byte limit") {
		t.Fatalf("a file over 1 MiB = %v, want refused", err)
	}
}

// A payload naming any agent, slot or field not on the lists, a field of
// the wrong type, or one sign-in twice, is refused whole, by name and
// never by value.
func TestCheckRefusesTheWholeFile(t *testing.T) {
	if err := Check(testPayload()); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(p *Payload){
		"an unknown agent": func(p *Payload) { p.SignIns[4].Agent = "copilot" },
		"a Codex slot":     func(p *Payload) { p.SignIns[2].Slot = "work" },
		"an invalid name":  func(p *Payload) { p.SignIns[1].Slot = "Made-Up Name" },
		"a gateway URL": func(p *Payload) {
			p.SignIns[0].Fields["claudeAiOauth"] = json.RawMessage(`{"refreshToken":"x","gatewayUrl":"made-up-url"}`)
		},
		"an MCP token": func(p *Payload) { p.SignIns[0].Fields["mcpOAuth"] = json.RawMessage(`{"made-up":"mcp"}`) },
		"a nested value": func(p *Payload) {
			p.SignIns[0].Fields["claudeAiOauth"] = json.RawMessage(`{"refreshToken":{"made-up":1}}`)
		},
		"no token": func(p *Payload) {
			p.SignIns[1].Fields["claudeAiOauth"] = json.RawMessage(`{"scopes":["user:inference"]}`)
		},
		"Codex both logins":    func(p *Payload) { p.SignIns[2].Fields["tokens"] = json.RawMessage(`{"refresh_token":"made-up"}`) },
		"a Codex provider":     func(p *Payload) { p.SignIns[2].Fields["model_provider"] = json.RawMessage(`"made-up-gateway"`) },
		"another gh host":      func(p *Payload) { p.SignIns[3].Fields["ghe.example.com"] = json.RawMessage(`"made-up"`) },
		"a Linear extra":       func(p *Payload) { p.SignIns[4].Fields["url"] = json.RawMessage(`"made-up"`) },
		"a Linear account":     func(p *Payload) { p.SignIns[4].Account.Email = "made-up@example.com" },
		"a duplicate":          func(p *Payload) { p.SignIns = append(p.SignIns, p.SignIns[2]) },
		"another format":       func(p *Payload) { p.Format = 2 },
		"an empty Linear key":  func(p *Payload) { p.SignIns[4].Fields["api_key"] = json.RawMessage(`""`) },
		"a GitHub number user": func(p *Payload) { p.SignIns[3].Fields["user"] = json.RawMessage(`5`) },
	} {
		p := testPayload()
		change(&p)
		err := Check(p)
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "made-up") {
			t.Errorf("%s: %q quotes a value", name, err)
		}
	}
	plain, err := json.Marshal(testPayload())
	if err != nil {
		t.Fatal(err)
	}
	extra := bytes.Replace(plain, []byte(`"slot":"work"`), []byte(`"slot":"work","path":"made-up"`), 1)
	if _, err = Open(sealPlain(t, extra, WorkFactor), testPassphrase); err == nil || strings.Contains(err.Error(), "made-up") {
		t.Fatalf("a sign-in with a key the format does not have = %v, want refused", err)
	}
}

// A login file keeps every field of the one it replaces but those on its
// list; gh's hosts.yml keeps every other host.
func TestLoginFilesKeepWhatTheFileDoesNotCarry(t *testing.T) {
	fields := map[string]json.RawMessage{"claudeAiOauth": json.RawMessage(`{"refreshToken":"made-up-new"}`)}
	out, err := LoginFile(ClaudeFile, []byte(`{"claudeAiOauth":{"refreshToken":"made-up-old"},"mcpOAuth":{"srv":"kept"}}`), fields)
	if err != nil || !strings.Contains(string(out), "made-up-new") || strings.Contains(string(out), "made-up-old") || !strings.Contains(string(out), `"kept"`) {
		t.Fatalf("LoginFile = %s, %v", out, err)
	}
	codex := map[string]json.RawMessage{"OPENAI_API_KEY": json.RawMessage(`"made-up-key"`)}
	if out, err = LoginFile(CodexFile, []byte(`{"auth_mode":"chatgpt","tokens":{"refresh_token":"made-up-old"}}`), codex); err != nil ||
		string(out) != "{\n  \"OPENAI_API_KEY\": \"made-up-key\",\n  \"auth_mode\": \"apikey\"\n}" {
		t.Fatalf("a Codex file switching login = %s, %v; want the other login's fields gone", out, err)
	}
	for _, current := range []string{`{"personal_access_token":"made-up-pat"}`, `{"auth_mode":"personalAccessToken","personal_access_token":"made-up-pat"}`} {
		out, err = LoginFile(CodexFile, []byte(current), codex)
		if mode, modeErr := CodexMode(out); err != nil || modeErr != nil || mode != CodexAPIKey {
			t.Fatalf("over %s, the Codex file %s uses %q (%v, %v); want the imported API key", current, out, mode, err, modeErr)
		}
	}
	chatgpt := map[string]json.RawMessage{"tokens": json.RawMessage(`{"refresh_token":"made-up-refresh"}`)}
	if out, err = LoginFile(CodexFile, []byte(`{"bedrock_api_key":"made-up-bedrock"}`), chatgpt); err != nil {
		t.Fatal(err)
	}
	if mode, _ := CodexMode(out); mode != CodexChatGPT {
		t.Fatalf("over a Bedrock key, the Codex file %s uses %q; want the imported ChatGPT sign-in", out, mode)
	}
	hosts := "ghe.example.com:\n    user: other\n    oauth_token: made-up-ghe\ngithub.com:\n    user: old\n    oauth_token: made-up-old\n    users:\n        old:\n            oauth_token: made-up-old\n"
	gh := map[string]json.RawMessage{"oauth_token": json.RawMessage(`"made-up-gh"`), "user": json.RawMessage(`"octo-test"`)}
	out, err = GitHubHosts([]byte(hosts), gh)
	if err != nil {
		t.Fatal(err)
	}
	got, dropped, err := GitHubFields(out)
	if err != nil || string(got["oauth_token"]) != `"made-up-gh"` || string(got["user"]) != `"octo-test"` || len(dropped) != 1 || dropped[0] != "ghe.example.com" ||
		!strings.Contains(string(out), "made-up-ghe") || strings.Contains(string(out), "made-up-old") {
		t.Fatalf("hosts.yml = %s (%v, %q); want github.com replaced and the other host kept", out, err, dropped)
	}
	if out, err = GitHubHosts(nil, gh); err != nil || string(out) != "github.com:\n    oauth_token: made-up-gh\n    user: octo-test\n" {
		t.Fatalf("a new hosts.yml = %q, %v", out, err)
	}
	if _, err = GitHubHosts([]byte("github.com: &a\n  user: x\n"), gh); err == nil {
		t.Fatal("a hosts.yml gh does not write was rewritten")
	}
	two := []byte("github.com:\n    user: old\n    oauth_token: made-up-old\n---\nghe.example.com:\n    oauth_token: made-up-ghe\n")
	if _, _, err = GitHubFields(two); err == nil {
		t.Fatal("a hosts.yml of two documents was read")
	}
	if _, err = GitHubHosts(two, gh); err == nil {
		t.Fatal("a hosts.yml of two documents was rewritten, dropping the second")
	}
	if out, err = GitHubHosts([]byte("# made-up comment\n"), gh); err != nil || !strings.Contains(string(out), "made-up-gh") {
		t.Fatalf("a hosts.yml of a comment alone = %q, %v", out, err)
	}
}

// What Open returns is what Check checked: an object naming a member twice,
// at any depth, and anything after the payload are refused, and each field
// is encoded anew. An agent's name is quoted in an error.
func TestOpenWritesOnlyWhatItChecked(t *testing.T) {
	plain, err := json.Marshal(testPayload())
	if err != nil {
		t.Fatal(err)
	}
	for name, file := range map[string][]byte{
		"a repeated nested name": bytes.Replace(plain, []byte(`{"refreshToken":"made-up-refresh"`), []byte(`{"refreshToken":{"made-up":1},"refreshToken":"made-up-refresh"`), 1),
		"a repeated field":       bytes.Replace(plain, []byte(`"fields":{"api_key"`), []byte(`"fields":{"api_key":{"made-up":1},"api_key"`), 1),
		"a trailing bracket":     append(bytes.Clone(plain), ']'),
		"a slot in another case": bytes.Replace(plain, []byte(`"slot":"work"`), []byte(`"slot":"work","Slot":"made-up"`), 1),
		"an account in another case": bytes.Replace(plain, []byte(`"email":"ada@example.com"`),
			[]byte(`"email":"ada@example.com","Email":"made-up@example.com"`), 1),
		"a format in another case": bytes.Replace(plain, []byte(`"format":1`), []byte(`"format":1,"Format":1`), 1),
		"a second payload":         append(bytes.Clone(plain), plain...),
	} {
		if bytes.Equal(file, plain) {
			t.Fatalf("%s: the test did not change the payload", name)
		}
		if _, err = Open(sealPlain(t, file, WorkFactor), testPassphrase); err == nil || strings.Contains(err.Error(), "made-up") {
			t.Errorf("%s: Open = %v; want refused, quoting no value", name, err)
		}
	}
	spaced := bytes.Replace(plain, []byte(`{"refreshToken":"made-up-refresh","scopes":["user:inference"]}`), []byte(`{ "refreshToken" : "made-up-refresh" , "scopes" : [ "user:inference" ] }`), 1)
	p, err := Open(sealPlain(t, spaced, WorkFactor), testPassphrase)
	if err != nil || string(p.SignIns[0].Fields["claudeAiOauth"]) != `{"refreshToken":"made-up-refresh","scopes":["user:inference"]}` {
		t.Fatalf("Open = %s, %v; want the fields encoded anew", p.SignIns[0].Fields["claudeAiOauth"], err)
	}
	odd := testPayload()
	odd.SignIns[4].Agent = "made\x1b[2Jup"
	if err = Check(odd); err == nil || strings.ContainsRune(err.Error(), '\x1b') {
		t.Fatalf("Check = %q; want the agent's name quoted", err)
	}
}
