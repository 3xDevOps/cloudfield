package secretscreen

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCredentialPathJudgesTheResolvedPath: a file named innocently, under a
// root that is a link to a credential folder or itself a link to a
// credential file, passes the name rule but not the resolved path's.
func TestCredentialPathJudgesTheResolvedPath(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "repo")
	for _, dir := range []string{filepath.Join(home, ".config", "gh"), filepath.Join(home, ".ssh"), repo} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(home, ".config", "gh", "hosts.yml"), filepath.Join(home, ".ssh", "config"),
		filepath.Join(repo, ".env"), filepath.Join(repo, "README.md")} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"work": filepath.Join("..", ".config", "gh"), "keys": filepath.Join("..", ".ssh"), "notes.md": ".env", "doc.md": "README.md"} {
		if err := os.Symlink(target, filepath.Join(repo, link)); err != nil {
			t.Fatal(err)
		}
	}
	for name, refused := range map[string]bool{"work/hosts.yml": true, "keys/config": true, "notes.md": true, "doc.md": false} {
		if CredentialFile(name) {
			t.Fatalf("%s is refused by its name; the case needs a name that passes", name)
		}
		real, err := filepath.EvalSymlinks(filepath.Join(repo, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := CredentialPath(real); got != refused {
			t.Errorf("CredentialPath(%s) for %s = %v, want %v", real, name, got, refused)
		}
	}
}

func screened(t *testing.T, s Shape, reply string) string {
	t.Helper()
	out, err := Reply(s, nil, json.RawMessage(reply))
	if err != nil {
		t.Fatalf("Reply(%s) = %v", reply, err)
	}
	return string(out)
}

// TestOnlyListedFieldsLeaveAtEveryDepth: a field leaves only by its full
// path, so one named like a listed field at another depth stays behind, and
// a listed parent keeps its objects and arrays whole.
func TestOnlyListedFieldsLeaveAtEveryDepth(t *testing.T) {
	s := Shape{Fields: []string{"title", "items[].name", "upstream", "a.b"}}
	reply := `{"title":"T","name":"top",` +
		`"items":[{"name":"n1","title":"x","meta":{"name":"x"}},"x",[{"name":"x"}],{"other":"x"}],` +
		`"upstream":{"remote":{"name":"origin","urls":["https://h.example/r"]},"tags":[["v1"],{"n":1}]},` +
		`"a":"x","other":{"title":"x","items":[{"name":"x"}]}}`
	want := `{"items":[{"name":"n1"},{}],"title":"T","upstream":{"remote":{"name":"origin","urls":["https://h.example/r"]},"tags":[["v1"],{"n":1}]}}`
	if got := screened(t, s, reply); got != want {
		t.Fatalf("Reply = %s, want %s", got, want)
	}
}

// TestNoValueUnderASecretNameLeaves: a value whose key, or whose sibling
// name field, names a secret is blanked in maps, name/value arrays and
// nested objects; other values, and names that only contain such a word,
// stay.
func TestNoValueUnderASecretNameLeaves(t *testing.T) {
	const v = "sampleXYZ"
	s := Shape{Fields: []string{"env", "vars", "nested", "plain"}}
	reply := `{"env":{"DB_PASSWORD":"` + v + `","STRIPE_KEY":"` + v + `","smtpPass":"` + v + `","MYSQL_PWD":"` + v + `",` +
		`"apiKey":"` + v + `","Session":"` + v + `","AUTH":"` + v + `","passphrase":"` + v + `","PATH":"/usr/bin"},` +
		`"vars":[{"name":"DB_PASSWORD","value":"` + v + `"},{"Key":"SESSION_SECRET","Value":"` + v + `"},` +
		`{"variable":"authToken","default":"` + v + `"},{"name":"PATH","value":"/usr/bin"},{"key":"HOME","value":"/home/u"}],` +
		`"nested":{"a":{"b":[{"credentials":{"user":"u","x":"` + v + `"}}],"Cookie":"` + v + `","tls.key":"` + v + `"}},` +
		`"plain":{"author":"Ada","keyboard":"us","monkey":"m","title":"Fix token refresh","name":"Fix token refresh","id":"run-1","private":true}}`
	got := screened(t, s, reply)
	if strings.Contains(got, "sampleXYZ") {
		t.Errorf("Reply = %s, want no value under a secret name", got)
	}
	for _, kept := range []string{`"PATH":"/usr/bin"`, `"DB_PASSWORD"`, `"SESSION_SECRET"`, `"authToken"`, `"value":"/usr/bin"`, `"value":"/home/u"`,
		`"author":"Ada"`, `"keyboard":"us"`, `"monkey":"m"`, `"id":"run-1"`, `"title":"Fix token refresh"`, `"private":true`} {
		if !strings.Contains(got, kept) {
			t.Errorf("Reply = %s, want %s kept", got, kept)
		}
	}
}

// TestTheNameRuleKeepsNumbersAndLiterals: a number, true, false or null
// under a secret's name, or beside a name field naming one, stays; a string,
// object or array there is blanked.
func TestTheNameRuleKeepsNumbersAndLiterals(t *testing.T) {
	s := Shape{Fields: []string{"usage", "entries"}}
	got := screened(t, s, `{"usage":{"input_tokens":1200,"output_tokens":3.5,"session_cap":-2,"auth":false,"token":null,"key":"sampleXYZ","tokens":[1]},`+
		`"entries":[{"name":"auth","kind":"dir","size":4096}]}`)
	want := `{"entries":[{"kind":"[secret]","name":"auth","size":4096}],` +
		`"usage":{"auth":false,"input_tokens":1200,"key":"[secret]","output_tokens":3.5,"session_cap":-2,"token":null,"tokens":"[secret]"}}`
	if got != want {
		t.Fatalf("Reply = %s, want %s", got, want)
	}
}

// TestTheNameRuleLeavesPlainFields: a Plain field is not blanked by its own
// name or by a name field beside it, and does not count as a name itself;
// the text rule still runs on its value, and other fields are judged as
// before.
func TestTheNameRuleLeavesPlainFields(t *testing.T) {
	const token = "ghp_TESTONLYnotarealtoken0123456789abcd"
	s := Shape{Fields: []string{"entries", "auth", "url_key", "team", "issues", "secret"},
		Plain: []string{"entries[].kind", "auth", "url_key", "team.key", "issues[].team.key"}}
	got := screened(t, s, `{"entries":[{"name":"token.go","kind":"file","size":3},{"name":"keys","kind":"`+token+`"}],`+
		`"auth":"none","url_key":"acme","team":{"key":"AUTH","name":"Platform"},"issues":[{"team":{"key":"KEY","name":"Core"}}],"secret":"sampleXYZ"}`)
	want := `{"auth":"none","entries":[{"kind":"file","name":"token.go","size":3},{"kind":"[secret]","name":"keys"}],` +
		`"issues":[{"team":{"key":"KEY","name":"Core"}}],"secret":"[secret]","team":{"key":"AUTH","name":"Platform"},"url_key":"acme"}`
	if got != want {
		t.Fatalf("Reply = %s, want %s", got, want)
	}
}

// TestCheckRefusesAPlainFieldItCannotKeep: a Plain path must be kept by
// Fields and not lie under Environment.
func TestCheckRefusesAPlainFieldItCannotKeep(t *testing.T) {
	if err := Check(Shape{Fields: []string{"team", "auth"}, Plain: []string{"team.key", "auth"}}); err != nil {
		t.Errorf("Check = %v, want nil", err)
	}
	for _, s := range []Shape{
		{Fields: []string{"team.name"}, Plain: []string{"team.key"}},
		{Fields: []string{"launch"}, Environment: []string{"launch.env"}, Plain: []string{"launch.env"}},
		{Fields: []string{"launch"}, Environment: []string{"launch.env"}, Plain: []string{"launch.env.HOME"}},
	} {
		if err := Check(s); err == nil {
			t.Errorf("Check(%+v) = nil, want an error", s)
		}
	}
}

// TestDigestFieldsKeepAHexDigest: a value of exactly 40 or 64 hex digits
// at a Digests path is kept; the same at another path, and anything else at
// a Digests path, gets the text rule.
func TestDigestFieldsKeepAHexDigest(t *testing.T) {
	const (
		sha256 = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
		sha1   = "A94A8FE5CCB19BA61C4C0873D391E987982FBBD3"
		token  = "ghp_TESTONLYnotarealtoken0123456789abcd"
	)
	s := Shape{Fields: []string{"revision", "head", "other", "pulls"}, Digests: []string{"revision", "head", "pulls[].head"}}
	for _, c := range []struct{ reply, want string }{
		{`{"revision":"` + sha256 + `","head":"` + sha1 + `","other":"` + sha256 + `","pulls":[{"head":"` + sha256 + `"}]}`,
			`{"head":"` + sha1 + `","other":"[secret]","pulls":[{"head":"` + sha256 + `"}],"revision":"` + sha256 + `"}`},
		{`{"revision":"` + token + `","head":"` + sha256 + `f","pulls":[{"head":"rev ` + sha256 + `"}]}`,
			`{"head":"[secret]","pulls":[{"head":"rev [secret]"}],"revision":"[secret]"}`},
	} {
		if got := screened(t, s, c.reply); got != c.want {
			t.Errorf("Reply(%s) = %s, want %s", c.reply, got, c.want)
		}
	}
}

// TestCheckRefusesADigestFieldItCannotKeep: a Digests path must be kept by
// Fields and not lie under Environment.
func TestCheckRefusesADigestFieldItCannotKeep(t *testing.T) {
	if err := Check(Shape{Fields: []string{"revision", "pr"}, Digests: []string{"revision", "pr.head"}}); err != nil {
		t.Errorf("Check = %v, want nil", err)
	}
	for _, s := range []Shape{
		{Fields: []string{"pr.title"}, Digests: []string{"pr.head"}},
		{Fields: []string{"launch"}, Environment: []string{"launch.env"}, Digests: []string{"launch.env.HEAD"}},
	} {
		if err := Check(s); err == nil {
			t.Errorf("Check(%+v) = nil, want an error", s)
		}
	}
}

// TestAnEnvironmentFieldIsBlankedWhole: a field the shape marks as an
// environment reads [secret] whole, names and values, true, false and null
// too, in every shape it takes and wherever its path meets an array or a
// map of items.
func TestAnEnvironmentFieldIsBlankedWhole(t *testing.T) {
	s := Shape{Fields: []string{"launch", "containers", "procs", "pods", "title"},
		Environment: []string{"launch.env", "containers[].env", "procs.env", "pods[].env"}}
	got := screened(t, s, `{"title":"T","launch":{"cmd":"run","env":{"HOME_DIR":"/home/u","N":3,"DEBUG":true,"deep":{"A":"v1"}}},`+
		`"containers":[{"name":"web","env":["LANG_X=C","v2"]},{"name":"db","env":[{"name":"MODE_X","value":"v3"}]},{"name":"q","env":[["TUPLE_X","v4"]]}],`+
		`"procs":[{"env":{"PROC_X":"v5"}},[{"env":[{"NESTED_X":"v6"}]}]],`+
		`"pods":{"api":{"env":{"POD_X":"v7"}},"none":{"env":null},"on":{"env":true},"off":{"env":false},"n":{"env":7}}}`)
	want := `{"containers":[{"env":"[secret]","name":"web"},{"env":"[secret]","name":"db"},{"env":"[secret]","name":"q"}],` +
		`"launch":{"cmd":"run","env":"[secret]"},"pods":{"api":{"env":"[secret]"},"n":{"env":"[secret]"},"none":{"env":"[secret]"},"off":{"env":"[secret]"},"on":{"env":"[secret]"}},` +
		`"procs":[{"env":"[secret]"},[{"env":"[secret]"}]],"title":"T"}`
	if got != want {
		t.Fatalf("Reply = %s, want %s", got, want)
	}
}

// TestABeginLineAnywhereRefusesTheReply: a key-material BEGIN line in any
// string or key of a reply, at any depth and in any shape, listed or not,
// replaced by a later duplicate key or not, refuses the whole reply, for a
// shape with no fields too. A line starting with "-----BEGIN " counts
// without its closing dashes.
func TestABeginLineAnywhereRefusesTheReply(t *testing.T) {
	const begin = "-----BEGIN TESTONLY PRIVATE KEY-----"
	s := Shape{Fields: []string{"a"}}
	for _, reply := range []string{
		`{"a":"` + begin + `"}`,
		`{"a":"head\r\n` + begin + `\r\nTESTONLYbody"}`,
		`{"a":["x",null,"` + begin + `","TESTONLYbody"]}`,
		`{"a":[{"n":1,"text":"` + begin + `"},{"n":2,"text":"TESTONLYbody"}]}`,
		`{"a":{"1":"` + begin + `","2":"TESTONLYbody"}}`,
		`{"a":{"header":"` + begin + `","body":"TESTONLYbody\nmore"}}`,
		`{"a":[[{"deep":{"x":["` + begin + `"]}}]]}`,
		`{"a":{"` + begin + `":1}}`,
		`{"a":"x","b":"` + begin + `"}`,
		`{"a":"kept","x":{"` + begin + `":1},"x":0}`,
		`{"a":"kept","x":"` + begin + `","x":0}`,
		`{"a":"kept","a":"` + begin + `","a":"kept"}`,
		`{"a":"-----BEGIN TESTONLY PRIV"}`,
		`{"a":"head\r\n-----BEGIN TESTONLY"}`,
		`{"a":{"-----BEGIN ":1}}`,
	} {
		if out, err := Reply(s, nil, json.RawMessage(reply)); !errors.Is(err, ErrCredentialFile) || out != nil {
			t.Errorf("Reply(%s) = %s, %v; want it refused whole", reply, out, err)
		}
	}
	if out, err := Reply(Shape{}, nil, json.RawMessage(`{"a":"`+begin+`"}`)); !errors.Is(err, ErrCredentialFile) || out != nil {
		t.Errorf("Reply of a shape with no fields = %s, %v; want it refused as a credential file", out, err)
	}
	for _, msg := range []string{"-----BEGIN TESTONLY PRIV", "fatal:\n-----BEGIN TESTONLY"} {
		if _, err := ErrorText(msg, nil); !errors.Is(err, ErrCredentialFile) {
			t.Errorf("ErrorText(%q) = %v, want it refused whole", msg, err)
		}
	}
}

// TestAReplyThatDoesNotDecodeQuotesNothing: a reply the screen cannot
// decode is refused with one fixed error, whatever the reply holds.
func TestAReplyThatDoesNotDecodeQuotesNothing(t *testing.T) {
	var first error
	for _, reply := range []string{`{"a":Q}`, `{"a":"x"`, `Qq`, `{"a":"x"}}`, ``} {
		_, err := Reply(Shape{Fields: []string{"a"}}, nil, json.RawMessage(reply))
		if err == nil || strings.Contains(err.Error(), "Q") || strings.Contains(err.Error(), "x") {
			t.Errorf("Reply(%s) = %v, want a fixed error quoting nothing", reply, err)
		}
		if first == nil {
			first = err
		} else if err != nil && err.Error() != first.Error() {
			t.Errorf("Reply(%s) = %v, want the same error as %v", reply, err, first)
		}
	}
}

// TestLinesOfOneFieldAreJudgedTogether: adjacent strings of an array are
// one text, a line each, so a value continued on later lines goes whole;
// every item keeps its place.
func TestLinesOfOneFieldAreJudgedTogether(t *testing.T) {
	s := Shape{Fields: []string{"lines"}}
	lines := []any{"before", "after", "password: |", "  sampleXYZ", "  moreXYZ", "done", `PASSWORD="abc`, `defXYZ"`, "two\nTOKEN=x\\", "contXYZ", 7, "tail"}
	reply, _ := json.Marshal(map[string]any{"lines": lines})
	var out struct{ Lines []any }
	if err := json.Unmarshal([]byte(screened(t, s, string(reply))), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Lines) != len(lines) {
		t.Fatalf("lines = %q, want %d items", out.Lines, len(lines))
	}
	for i, want := range map[int]any{0: "before", 1: "after", 5: "done", 10: float64(7), 11: "tail"} {
		if out.Lines[i] != want {
			t.Errorf("line %d = %q, want %q", i, out.Lines[i], want)
		}
	}
	if raw, _ := json.Marshal(out.Lines); strings.Contains(string(raw), "XYZ") {
		t.Errorf("lines = %s, want no continued value", raw)
	}
}
