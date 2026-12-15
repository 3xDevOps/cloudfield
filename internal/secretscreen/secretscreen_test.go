package secretscreen

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// token is shaped like a GitHub token; it is not one.
const token = "ghp_TESTONLYnotarealtoken0123456789abcd"

func TestFilesRuleMatchesAtAnyDepth(t *testing.T) {
	for _, p := range []string{"build/.netrc", "a/.git-credentials", "x/.ssh/id_ed25519", "y/.config/gh/hosts.yml", "oauth_creds.json",
		"certs/server.key", ".env", "deploy/.env.production", "keys/tls.pem", "a/b/c/id_rsa", "store/cert.p12"} {
		if !CredentialFile(p) {
			t.Errorf("%s is not a credential file, want one", p)
		}
	}
	for _, p := range []string{"x/.ssh/id_ed25519.pub", "src/billing.js", "docs/keys.md", "gh/README.md", "monkey/notes.txt"} {
		if CredentialFile(p) {
			t.Errorf("%s is a credential file, want none", p)
		}
	}
}

var readShape = Shape{Params: protocol.FilesReadParams{}, Fields: []string{"content", "truncated", "binary", "size", "revision"}, Files: Files{Read: "path"}}

func TestFileWithAPEMBlockIsRefusedWhole(t *testing.T) {
	params := json.RawMessage(`{"path":"notes.txt"}`)
	if _, err := Request(readShape, params); err != nil {
		t.Fatalf("request for notes.txt = %v", err)
	}
	reply := json.RawMessage(`{"content":"keep this\n-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n","size":80}`)
	if out, err := Reply(readShape, params, reply); !errors.Is(err, ErrCredentialFile) {
		t.Fatalf("a file holding a PEM block = %s, %v; want it refused whole", out, err)
	}
	if _, err := Request(readShape, json.RawMessage(`{"path":"deploy/.env"}`)); !errors.Is(err, ErrCredentialFile) {
		t.Fatalf("request for deploy/.env = %v, want it refused", err)
	}
}

func TestTruncatedReadIsRefused(t *testing.T) {
	reply := json.RawMessage(`{"content":"plain text","truncated":true}`)
	if out, err := Reply(readShape, json.RawMessage(`{"path":"big.log"}`), reply); !errors.Is(err, ErrCredentialFile) {
		t.Fatalf("a truncated read = %s, %v; want it refused whole", out, err)
	}
}

func TestTextRuleReplacesKnownShapes(t *testing.T) {
	for in, want := range map[string]string{
		"push with " + token + " now":                                        "push with [secret] now",
		"github_pat_TESTONLY_abc123":                                         "[secret]",
		"key sk-TESTONLYabcdefghijklmnop":                                    "key [secret]",
		"slack xoxb-TESTONLY-123":                                            "slack [secret]",
		"linear: no issue for lin_api_TESTONLY0123456789abcdef":              "linear: no issue for [secret]",
		"Authorization: Bearer abcdefgh.ijklmnop":                            "Authorization: Bearer [secret]",
		"a\n-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\nb": "a\n[secret]\nb",
		"DB_PASSWORD=hunter22":                                               "DB_PASSWORD=[secret]",
		`"apiKey": "x"`:                                                      `"apiKey": [secret]`,
		`"api_key": "abc"`:                                                   `"api_key": [secret]`,
		"GITHUB_TOKEN: abc, next":                                            "GITHUB_TOKEN: [secret]",
		"client_credential=xyz":                                              "client_credential=[secret]",
		"task-runner-abcdefghijklmnopqr and risk-level":                      "task-runner-abcdefghijklmnopqr and risk-level",
		"the bearer token is missing":                                        "the bearer token is missing",
	} {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestURLRuleDropsUserinfoQueryFragmentAndTokenSegments(t *testing.T) {
	for in, want := range map[string]string{
		"https://x-access-token:abc@github.com/acme/api.git":       "https://github.com/acme/api.git",
		"see https://example.com/reset/3f9ac2?token=abc#frag.":     "see https://example.com/reset/*.",
		"https://example.com/a/averyveryverylongsegmentnamehere/b": "https://example.com/a/*/b",
		"(https://user@host.example/path)":                         "(https://host.example/path)",
		"ftp://files.example.com/pub":                              "ftp://files.example.com/pub",
	} {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUnlistedFieldsAreDropped(t *testing.T) {
	s := Shape{Fields: []string{"branch", "changes[].path", "upstream"}}
	reply := json.RawMessage(`{"branch":"main","changes":[{"path":"a.go","status":"M"}],"upstream":{"remote":"origin","branch":"main"},` +
		`"remotes":[{"name":"origin","url":"https://u:p@h/x"}],"output":{"stdout":"x"}}`)
	out, err := Reply(s, nil, reply)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"branch":"main","changes":[{"path":"a.go"}],"upstream":{"branch":"main","remote":"origin"}}`
	if string(out) != want {
		t.Fatalf("Reply = %s, want %s", out, want)
	}
}

func TestListedPathsOfCredentialFilesAreDropped(t *testing.T) {
	tree := Shape{Fields: []string{"entries"}, Files: Files{List: "entries", Keys: []string{"name"}, Dir: "path"}}
	out, err := Reply(tree, json.RawMessage(`{"path":"x/.ssh"}`), json.RawMessage(`{"entries":[{"name":"id_ed25519"},{"name":"id_ed25519.pub"}]}`))
	if err != nil || string(out) != `{"entries":[{"name":"id_ed25519.pub"}]}` {
		t.Fatalf("tree of x/.ssh = %s, %v; want only the public key", out, err)
	}
	find := Shape{Fields: []string{"paths"}, Files: Files{List: "paths"}}
	out, err = Reply(find, nil, json.RawMessage(`{"paths":["src/a.go","build/.netrc","`+token+`.txt"]}`))
	if err != nil || strings.Contains(string(out), ".netrc") || strings.Contains(string(out), token) || !strings.Contains(string(out), "src/a.go") {
		t.Fatalf("find = %s, %v; want no .netrc and the token screened", out, err)
	}
}

// TestFileWithAnyBeginLineIsRefusedWhole: a BEGIN line of any label, such
// as an OpenVPN static key's, refuses the file and is a secret in text.
func TestFileWithAnyBeginLineIsRefusedWhole(t *testing.T) {
	key := "-----BEGIN OpenVPN Static key V1-----\nTESTONLYabcd\n-----END OpenVPN Static key V1-----"
	reply, _ := json.Marshal(map[string]string{"content": "client\n" + key + "\n"})
	if out, err := Reply(readShape, json.RawMessage(`{"path":"vpn/client.ovpn"}`), reply); !errors.Is(err, ErrCredentialFile) {
		t.Fatalf("a file holding an OpenVPN key = %s, %v; want it refused whole", out, err)
	}
	if got := Text("log " + key + " end"); strings.Contains(got, "TESTONLY") {
		t.Fatalf("Text of an OpenVPN key = %q", got)
	}
}

func TestTextRuleCoversEmbeddedTokensAndWholeValues(t *testing.T) {
	for in, want := range map[string]string{
		"archive_xoxb-TESTONLY-123.txt":                    "archive_[secret].txt",
		"build_sk-TESTONLYabcdefghijklmnop.log":            "build_[secret].log",
		"Authorization: Bearer abc123":                     "Authorization: Bearer [secret]",
		"DB_PASSWORD=,abcd":                                "DB_PASSWORD=[secret]",
		"DB_PASSWORD=abc;defXYZ":                           "DB_PASSWORD=[secret]",
		`{"password":"ab\"cdXYZ"}`:                         `{"password":[secret]}`,
		"password: two words XYZ\nnext":                    "password: [secret]\nnext",
		"postgres://o'neil:sampleXYZ@db.example/app":       "postgres://db.example/app",
		"https://a.test/a,https://user:sampleXYZ@b.test/c": "https://a.test/a,https://b.test/c",
	} {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEveryPathOfAListedEntryIsJudged(t *testing.T) {
	status := Shape{Fields: []string{"changes"}, Files: Files{List: "changes", Keys: []string{"path", "original_path"}}}
	out, err := Reply(status, nil, json.RawMessage(`{"changes":[{"path":"example","original_path":"deploy/.env.local"},{"path":"a.go"}]}`))
	if err != nil || strings.Contains(string(out), ".env") || !strings.Contains(string(out), "a.go") {
		t.Fatalf("status with a rename from .env.local = %s, %v; want the rename dropped", out, err)
	}
}

func TestAShapeWithNoFieldsKeepsNothing(t *testing.T) {
	if out, err := Reply(Shape{}, nil, json.RawMessage(`{"content":"x","extra":"y"}`)); err == nil {
		t.Fatalf("Reply with no field list = %s; want it refused", out)
	}
}
