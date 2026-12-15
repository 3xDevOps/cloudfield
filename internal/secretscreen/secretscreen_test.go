package secretscreen

import (
	"encoding/json"
	"errors"
	"fmt"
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

// TestCredentialFilesAreRefusedByNameAndPattern holds a name of each family
// of credential files, at some depth and in another case, and ordinary
// files whose names look like them.
func TestCredentialFilesAreRefusedByNameAndPattern(t *testing.T) {
	for _, p := range []string{
		"a/.NETRC", "_netrc", "x/.htpasswd", "home/.vault-token", ".pgpass", "db/.my.cnf", ".mylogin.cnf", ".s3cfg", ".boto", ".dockercfg",
		"u/.docker/config.json", "op/config",
		"keys/deploy.PPK", "a/id_ecdsa_sk", "id_ed25519_sk", "b/id_xmss", "app/release.jks", "android/debug.keystore", "vault.kdbx",
		"k/signing.p8", "u/.gnupg/secring.gpg", "u/.gnupg/private-keys-v1.d/x.key", "sops/age/keys.txt", "vpn/client.ovpn", "etc/wg0.conf",
		"u/.npmrc", ".yarnrc", ".yarnrc.yml", ".pypirc", "u/.config/pip/pip.conf", "pip.ini", ".m2/settings.xml", ".m2/settings-security.xml",
		"u/.gradle/gradle.properties", "u/.nuget/NuGet/NuGet.Config", "u/.cargo/credentials.toml", ".bundle/config", ".gem/credentials",
		"u/.kube/config", "ops/kubeconfig", "prod.kubeconfig", "u/.aws/credentials", "u/.aws/sso/cache/a.json", "u/.azure/msal_token_cache.json",
		".config/gcloud/application_default_credentials.json", "gcloud/access_tokens.db", ".wrangler/config/default.toml", "u/.config/doctl/config.yaml",
		"infra/terraform.tfstate", "infra/terraform.tfstate.backup", "infra/prod.tfvars", "infra/x.auto.tfvars.json", ".terraformrc",
		"u/.terraform.d/credentials.tfrc.json",
		"u/.bash_history", ".zsh_history", ".psql_history", ".mysql_history", ".python_history", ".node_repl_history", ".rediscli_history",
		".local/share/fish/fish_history", ".history",
		"deploy/.env", ".ENV.local", ".env-prod", ".env_local", "prod.env", ".envrc", ".flaskenv", "worker/.dev.vars", "env.local",
		"config/secrets.yml", "secrets.json", ".streamlit/secrets.toml", ".secrets", "fn/local.settings.json", ".idea/dataSources.local.xml",
		".vscode/sftp.json",
		"data/app.db", "app.db-wal", "x.sqlite", "x.SQLITE3", "legacy.mdb",
	} {
		if !CredentialFile(p) {
			t.Errorf("%s is not a credential file, want one", p)
		}
	}
	for _, p := range []string{"settings.go", "config/config.yaml", "src/keys.go", "tokens.go", "secrets.go", "session.go", "history.go",
		"env.go", "environment.ts", ".envoy.yaml", "db/migrations/001_init.sql", "gradle.properties", "nuget.config", "appsettings.Development.json",
		"certs/server.crt", "wget.conf", "docs/history/README.md", "order_history/list.go", "x/.ssh/id_rsa.pub", "op/README.md"} {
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

// TestTextRuleReplacesKnownShapes holds every input a review of the text
// rule raised, with the plain text the rule keeps.
func TestTextRuleReplacesKnownShapes(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"push with " + token + " now", "push with [secret] now"},
		{"github_pat_TESTONLY_abc123", "[secret]"},
		{"key sk-TESTONLYabcdefghijklmnop", "key [secret]"},
		{"slack xoxb-TESTONLY-123", "slack [secret]"},
		{"linear: no issue for lin_api_TESTONLY0123456789abcdef", "linear: no issue for [secret]"},
		{"archive_xoxb-TESTONLY-123.txt", "archive_[secret].txt"},
		{"build_sk-TESTONLYabcdefghijklmnop.log", "build_[secret].log"},
		{"a\n-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\nb", "a\n[secret]\nb"},
		{"Authorization: Bearer abcdefgh.ijklmnop", "Authorization: Bearer [secret]"},
		{"Authorization: Bearer abc123", "Authorization: Bearer [secret]"},
		{"Authorization: Bearer secret", "Authorization: Bearer [secret]"},
		{"Authorization: Basic dXNlcjpwYXNz", "Authorization: Basic [secret]"},
		{"Authorization: secret", "Authorization: [secret]"},
		{`"Authorization": "Token abc"`, `"Authorization": [secret]`},
		{"the bearer token is missing", "the bearer token is missing"},
		{"DB_PASSWORD=hunter22", "DB_PASSWORD=[secret]"},
		{"DB_PASSWORD=,abcd", "DB_PASSWORD=[secret]"},
		{"DB_PASSWORD=abc;defXYZ", "DB_PASSWORD=[secret]"},
		{"password: two words XYZ\nnext", "password: [secret]\nnext"},
		{`"apiKey": "x"`, `"apiKey": [secret]`},
		{`"api_key": "abc"`, `"api_key": [secret]`},
		{`{"password":"ab\"cdXYZ"}`, `{"password":[secret]}`},
		{`password='a\'tailXYZ' rest`, "password=[secret] rest"},
		{`password="a""tailXYZ" rest`, "password=[secret] rest"},
		{`password='a''tailXYZ' rest`, "password=[secret] rest"},
		{"password=\"unclosed tailXYZ\nnext", "password=[secret]\nnext"},
		{"GITHUB_TOKEN: abc, next", "GITHUB_TOKEN: [secret]"},
		{"client_credential=xyz", "client_credential=[secret]"},
		{"task-runner-abcdefghijklmnopqr and risk-level", "task-runner-abcdefghijklmnopqr and risk-level"},
		{"https://x-access-token:abc@github.com/acme/api.git", "https://github.com/acme/api.git"},
		{"see https://example.com/reset/3f9ac2?token=abc#frag.", "see https://example.com/reset/*."},
		{"https://example.com/a/averyveryverylongsegmentnamehere/b", "https://example.com/a/*/b"},
		{"(https://user@host.example/path)", "(https://host.example/path)"},
		{"ftp://files.example.com/pub", "ftp://files.example.com/pub"},
		{"postgres://o'neil:sampleXYZ@db.example/app", "postgres://db.example/app"},
		{"https://a.test/a,https://user:sampleXYZ@b.test/c", "https://a.test/*//*/c"},
		{"https://login.example/start?next=https://app.example&sig=sample12345678", "https://login.example/start"},
		{"https://app.example&sig=sample12345678/x", "[secret]"},
		{"https://x.test/a)?sig=abcdef", "https://x.test/*"},
		{"https://[::1]", "https://[::1]"},
		{"(see https://[::1])", "(see https://[::1])"},
		{"http://[2001:db8::1]:8080/api", "http://[2001:db8::1]:8080/api"},
		{"app --password sample1 --verbose", "app --password [secret] --verbose"},
		{"cmd --token=abc123 -v", "cmd --token=[secret]"},
		{`app --api-key "a b" x`, "app --api-key [secret] x"},
		{"app --verbose file --secret x", "app --verbose file --secret [secret]"},
		{"docker login -u ci -p sample1", "docker login -u ci -p [secret]"},
		{"sshpass -p sample1 ssh h", "sshpass -p [secret] ssh h"},
		{"mysql -u ci -psample1 db", "mysql -u ci -p[secret] db"},
		{"ssh -p 2222 host", "ssh -p 2222 host"},
		{"curl -u ci:sample1 -s", "curl -u ci:[secret] -s"},
		{"X-Api-Key: abc123", "X-Api-Key: [secret]"},
		{"Cookie: sid=abc; theme=dark", "Cookie: [secret]"},
		{"Set-Cookie: sid=abc; Path=/", "Set-Cookie: [secret]"},
		{"Proxy-Authorization: Basic abc", "Proxy-Authorization: Basic [secret]"},
		{"<password>sample1</password>", "<password>[secret]</password>"},
		{`<apiKey type="x">abc</apiKey>`, `<apiKey type="x">[secret]</apiKey>`},
		{"<name>web</name>", "<name>web</name>"},
		{"SMTP_PASS=sample1", "SMTP_PASS=[secret]"},
		{"MYSQL_PWD=x", "MYSQL_PWD=[secret]"},
		{"passphrase=x", "passphrase=[secret]"},
		{"PrivateKey = sampleAbc1", "PrivateKey = [secret]"},
		{"private-key: x", "private-key: [secret]"},
		{"monkey=1 password=x", "monkey=1 password=[secret]"},
		{`{\"DB_PASSWORD\":\"x\"}`, `{\"DB_PASSWORD\":[secret]`},
		{"author: Ada", "author: Ada"},
		{"--- PASS: TestX (0.00s)", "--- PASS: TestX (0.00s)"},
		{"stripe sk_live_TESTONLY0123456789abcd", "stripe [secret]"},
		{"glpat-TESTONLYabcdefghij1234", "[secret]"},
		{"npm_TESTONLYabcdefghij1234567890", "[secret]"},
		{"pypi-AgEITESTONLYabcdefghij", "[secret]"},
		{"id AKIATESTONLY12345678 ok", "id [secret] ok"},
		{"AIzaTESTONLYabcdefghij0123456789abcdefg", "[secret]"},
		{"hf_TESTONLYabcdefghij1234", "[secret]"},
		{"xapp-1-TESTONLY-123", "[secret]"},
		{"xoxe-1-TESTONLY", "[secret]"},
		{"dop_v1_TESTONLYabcdef0123456789", "[secret]"},
		{"SG.TESTONLYabcdefghij.TESTONLYabcdefghij", "[secret]"},
		{"hvs.TESTONLYabcdefghij1234", "[secret]"},
		{"AGE-SECRET-KEY-1TESTONLYABCDEFGHIJ", "[secret]"},
		{"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl", "jwt [secret]"},
		{"blob dGVzdCBvbmx5IHN0cmluZyBmb3IgdGhlIHNjcmVlbiB0ZXN0cw1= end", "blob [secret] end"},
		{"sum 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "sum [secret]"},
		{"commit 0123456789abcdef0123456789abcdef01234567 and 0123456789abcdef0123456789abcdef0123456", "commit 0123456789abcdef0123456789abcdef01234567 and 0123456789abcdef0123456789abcdef0123456"},
		{"src/main/java/com/Example/Service2/Impl/HandlerFactory.java", "src/main/java/com/Example/Service2/Impl/HandlerFactory.java"},
		{"app:sample1@tcp(db:3306)/main", "app:[secret]@tcp(db:3306)/main"},
		{"dsn //u:sample1@db.example/app", "dsn //u:[secret]@db.example/app"},
		{"git@github.com:acme/api.git and ada@example.com", "git@github.com:acme/api.git and ada@example.com"},
	} {
		if got := Text(c.in); got != c.want {
			t.Errorf("Text(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestNoMarkedSecretSurvivesTheTextRule: a secret placed anywhere in a URL
// but its host, or in the value of an assignment or an authentication
// header, quoted or not, never survives, whatever text is around it.
func TestNoMarkedSecretSurvivesTheTextRule(t *testing.T) {
	const marker = "Qz7mark"
	places := []string{
		"https://%s@h.example/p", "https://u:%s@h.example/p", "https://u:o'%s@h.example/", "https://h.example/%s",
		"https://h.example/p?%s", "https://h.example/p?k=%s&z=1", "https://h.example/p#%s",
		"https://h.example/p?next=https://i.example&sig=%s", "https://h.example/p?next=https://u:%s@i.example/",
		"https://[::1]/p?k=%s", "https://[::1]:80/%s", "https://h.example,https://u:%s@i.example/",
		"https://h.example&sig=%s", "https://h.example/a)?sig=%s", "https://h.example/a]?sig=%s",
		"password=%s", "password = x %s tail", `password="%s"`, `password="a\"%s"`, `password="a""%s"`,
		`password='%s'`, `password='a\'%s'`, `password='a''%s'`, `password="a %s`, `password='a %s`,
		`"password": "x%s"`, "api_key: %s", "token=%s", "Bearer %s",
		"Authorization: Bearer %s", "Authorization: Basic %s", "Authorization: Token %s", "Authorization: %s",
		"--password %s", "--token=%s", "-u ci:%s", "Cookie: %s", "X-Api-Key: %s", "<password>%s</password>", "SMTP_PASS=%s",
		"app:%s@tcp(db:1)/main", "//u:%s@h/db", "a=b password=%s",
	}
	around := []string{"%s", "(%s)", "[%s]", `"%s"`, "'%s'", "`%s`", "{%s}", "<%s>", "see %s.", "x %s, y", "a\n%s\nb"}
	for _, place := range places {
		for _, outer := range around {
			in := fmt.Sprintf(outer, fmt.Sprintf(place, marker))
			if got := Text(in); strings.Contains(got, marker) {
				t.Errorf("Text(%q) = %q", in, got)
			}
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
