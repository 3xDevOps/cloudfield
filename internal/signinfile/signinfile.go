// Package signinfile is the encrypted sign-ins file: the named fields of each
// login file a member may export, the payload that carries them, and its
// encryption with a passphrase as an age file.
package signinfile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"
)

// The agents and services a sign-ins file names.
const (
	Claude = "claude"
	Codex  = "codex"
	GitHub = "github"
	Linear = "linear"
)

// DefaultSlot names the login in the member's home; an added Claude Code
// login goes by its name.
const DefaultSlot = "default"

// Format is the version of Payload this package writes.
const Format = 1

// WorkFactor is the scrypt work factor of every file: 2^18, about 256 MiB.
const WorkFactor = 18

// MinPassphrase is the fewest characters a passphrase a person types may
// have.
const MinPassphrase = 15

// Home-relative login files whose fields Fields lists.
const (
	ClaudeFile = ".claude/.credentials.json"
	CodexFile  = ".codex/auth.json"
)

// Fields are the keys each login file may carry out of the server, with
// the keys allowed inside an object value; a scalar key has none. Claude
// Code also reads a gateway URL, MCP tokens and plugin secrets from its
// file, and Codex other auth modes from its own.
var Fields = map[string]map[string][]string{
	ClaudeFile: {
		"claudeAiOauth": {"accessToken", "refreshToken", "expiresAt", "refreshTokenExpiresAt", "scopes", "subscriptionType", "rateLimitTier", "clientId"},
	},
	CodexFile: {
		"auth_mode":      nil,
		"OPENAI_API_KEY": nil,
		"tokens":         {"id_token", "access_token", "refresh_token", "account_id"},
		"last_refresh":   nil,
	},
}

var codexAuthModes = []string{`"chatgpt"`, `"apikey"`}

// stringLists are the kept fields the vendor writes as an array of
// strings. Every other kept field without inner keys must be a string, a
// number, a boolean or null, so no kept value carries nested data.
var stringLists = []string{"claudeAiOauth.scopes"}

// ErrNotObject is Keep's error for a file that is not a JSON object.
var ErrNotObject = fmt.Errorf("not a JSON object")

// The Codex logins a sign-ins file carries, as auth_mode names them.
const (
	CodexAPIKey  = "apikey"
	CodexChatGPT = "chatgpt"
)

// codexSelectors are the fields that choose Codex's login when auth_mode
// is absent, in the order Codex tries them, with the mode each chooses.
var codexSelectors = []struct{ field, mode string }{
	{"personal_access_token", "personalAccessToken"},
	{"bedrock_api_key", "bedrockApiKey"},
	{"bedrock_access_keys", "bedrockAccessKeys"},
	{"OPENAI_API_KEY", CodexAPIKey},
}

// CodexMode is the login Codex uses from its whole auth.json, resolved as
// Codex 0.159.3 does (codex-rs/login/src/auth/manager.rs, resolved_mode):
// auth_mode when it is there and not null, else the mode of the first of
// codexSelectors there and not null, even when empty, else a ChatGPT
// sign-in.
func CodexMode(data []byte) (string, error) {
	var file map[string]json.RawMessage
	if json.Unmarshal(data, &file) != nil || file == nil {
		return "", ErrNotObject
	}
	present := func(key string) bool {
		raw, ok := file[key]
		return ok && string(bytes.TrimSpace(raw)) != "null"
	}
	if present("auth_mode") {
		var mode string
		if json.Unmarshal(file["auth_mode"], &mode) != nil {
			return "", fmt.Errorf("its auth_mode is not a string")
		}
		return mode, nil
	}
	for _, s := range codexSelectors {
		if present(s.field) {
			return s.mode, nil
		}
	}
	return CodexChatGPT, nil
}

// CodexFields are the fields of Codex's auth.json a sign-ins file carries
// for mode: the API key, or the ChatGPT tokens, never both.
func CodexFields(mode string) map[string][]string {
	allow := map[string][]string{"auth_mode": nil}
	switch mode {
	case CodexAPIKey:
		allow["OPENAI_API_KEY"] = nil
	case CodexChatGPT:
		allow["tokens"], allow["last_refresh"] = Fields[CodexFile]["tokens"], nil
	}
	return allow
}

// Keep returns the keys of the JSON object data that allow lists, and
// names, sorted, each key it dropped: "key" for a top-level one, or one
// whose value is not of its type, "key.name" for one inside it, and
// "auth_mode <value>" for an auth mode Codex does not have. The value is
// never in an error.
func Keep(data []byte, allow map[string][]string) (map[string]json.RawMessage, []string, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return nil, nil, ErrNotObject
	}
	var dropped []string
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		inner, ok := allow[key]
		switch {
		case !ok:
			dropped = append(dropped, key)
			delete(fields, key)
		case key == "auth_mode" && !slices.Contains(codexAuthModes, string(fields[key])):
			dropped = append(dropped, "auth_mode "+string(fields[key]))
			delete(fields, key)
		case inner == nil && !typed(key, fields[key]):
			dropped = append(dropped, key)
			delete(fields, key)
		case inner != nil:
			var obj map[string]json.RawMessage
			if json.Unmarshal(fields[key], &obj) != nil || obj == nil {
				dropped = append(dropped, key)
				delete(fields, key)
				continue
			}
			for name := range obj {
				if !slices.Contains(inner, name) || !typed(key+"."+name, obj[name]) {
					dropped = append(dropped, key+"."+name)
					delete(obj, name)
				}
			}
			out, err := json.Marshal(obj)
			if err != nil {
				return nil, nil, err
			}
			fields[key] = out
		}
	}
	slices.Sort(dropped)
	return fields, dropped, nil
}

// typed reports whether the kept field path holds the type it may: an
// array of strings for one of stringLists, else a scalar.
func typed(path string, raw json.RawMessage) bool {
	if slices.Contains(stringLists, path) {
		var list []*string
		return json.Unmarshal(raw, &list) == nil && list != nil && !slices.Contains(list, nil)
	}
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] != '{' && raw[0] != '['
}

// Account is what the server recorded about a login's account: for Claude
// Code what it cached at sign-in, for GitHub the user. Whose account it
// really is the server cannot prove.
type Account struct {
	Plan             string `json:"plan,omitempty"`
	Email            string `json:"email,omitempty"`
	OrganizationID   string `json:"organization_id,omitempty"`
	OrganizationName string `json:"organization_name,omitempty"`
	User             string `json:"user,omitempty"`
}

// SignIn is one login: its agent or service, its slot, the account
// recorded for it and its named fields. It never holds a path or a whole
// file.
type SignIn struct {
	Agent   string                     `json:"agent"`
	Slot    string                     `json:"slot"`
	Account Account                    `json:"account"`
	Fields  map[string]json.RawMessage `json:"fields"`
}

// Payload is what a sign-ins file decrypts to.
type Payload struct {
	Format     int       `json:"format"`
	ExportedAt time.Time `json:"exported_at"`
	SignIns    []SignIn  `json:"sign_ins"`
}

// Seal encrypts p to passphrase as an ASCII-armored age file at
// WorkFactor. Its errors never hold the passphrase.
func Seal(p Payload, passphrase string) ([]byte, error) {
	plain, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("signinfile: encode the payload: %w", err)
	}
	r, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return nil, fmt.Errorf("signinfile: %w", err)
	}
	r.SetWorkFactor(WorkFactor)
	var out bytes.Buffer
	a := armor.NewWriter(&out)
	w, err := age.Encrypt(a, r)
	if err != nil {
		return nil, fmt.Errorf("signinfile: encrypt: %w", err)
	}
	if _, err = w.Write(plain); err != nil {
		return nil, fmt.Errorf("signinfile: encrypt: %w", err)
	}
	if err = w.Close(); err != nil {
		return nil, fmt.Errorf("signinfile: encrypt: %w", err)
	}
	if err = a.Close(); err != nil {
		return nil, fmt.Errorf("signinfile: encrypt: %w", err)
	}
	return out.Bytes(), nil
}
