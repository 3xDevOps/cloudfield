package signinfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"filippo.io/age"
	"filippo.io/age/armor"
	"gopkg.in/yaml.v3"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// MaxFile is the largest sign-ins file Open reads; an export of every
// sign-in it carries is a few KiB.
const MaxFile = 1 << 20

// ErrOpen is Open's one error for a wrong passphrase and a damaged file,
// which age cannot tell apart and an importer need not.
var ErrOpen = errors.New("the passphrase is wrong or the file is damaged")

// ErrWorkFactor refuses a file whose scrypt work factor is not WorkFactor,
// which would take more memory to open than the server sets aside, or
// which cloudfield export --logins did not write.
var ErrWorkFactor = fmt.Errorf("the file is not encrypted with a passphrase at scrypt work factor %d, as cloudfield export --logins writes it", WorkFactor)

// exactFactor admits only a single scrypt stanza at WorkFactor before
// scrypt runs.
type exactFactor struct{ *age.ScryptIdentity }

func (e exactFactor) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	if len(stanzas) != 1 || stanzas[0].Type != "scrypt" || len(stanzas[0].Args) != 2 || stanzas[0].Args[1] != strconv.Itoa(WorkFactor) {
		return nil, ErrWorkFactor
	}
	return e.ScryptIdentity.Unwrap(stanzas)
}

// Open decrypts sealed, an ASCII-armored age file of at most MaxFile
// bytes, with passphrase, and returns its payload once Check accepts it.
// Its errors never hold the passphrase or the file's content.
func Open(sealed []byte, passphrase string) (Payload, error) {
	if len(sealed) > MaxFile {
		return Payload{}, fmt.Errorf("the file is %d bytes, over the %d-byte limit of a sign-ins file", len(sealed), MaxFile)
	}
	id, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return Payload{}, ErrOpen
	}
	id.SetMaxWorkFactor(WorkFactor)
	r, err := age.Decrypt(armor.NewReader(bytes.NewReader(sealed)), exactFactor{id})
	if errors.Is(err, ErrWorkFactor) {
		return Payload{}, ErrWorkFactor
	}
	if err != nil {
		return Payload{}, ErrOpen
	}
	plain, err := io.ReadAll(io.LimitReader(r, MaxFile))
	if err != nil {
		return Payload{}, ErrOpen
	}
	notSignIns := errors.New("the file opened but does not hold sign-ins as cloudfield export --logins writes them")
	if err = noRepeatedNames(plain); err != nil {
		return Payload{}, fmt.Errorf("%w: %w", notSignIns, err)
	}
	if err = exactNames(plain); err != nil {
		return Payload{}, fmt.Errorf("%w: %w", notSignIns, err)
	}
	var p Payload
	dec := json.NewDecoder(bytes.NewReader(plain))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil {
		return Payload{}, notSignIns
	}
	if _, err = dec.Token(); !errors.Is(err, io.EOF) {
		return Payload{}, notSignIns
	}
	if err = Check(p); err != nil {
		return Payload{}, err
	}
	for i, in := range p.SignIns {
		p.SignIns[i].Fields = canonical(in)
	}
	return p, nil
}

// noRepeatedNames refuses JSON in which one object names a member twice,
// at any depth: a decoder keeps only one of them, so a checked value could
// stand in for one that is written.
func noRepeatedNames(data []byte) error {
	type level struct {
		names map[string]bool // nil in an array
		name  bool            // the next token of an object is a name
	}
	var levels []*level
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errors.New("it is not JSON")
		}
		n := len(levels)
		if n > 0 && levels[n-1].names != nil && levels[n-1].name && tok != json.Delim('}') {
			name, _ := tok.(string)
			if levels[n-1].names[name] {
				return errors.New("an object in it names one member twice")
			}
			levels[n-1].names[name], levels[n-1].name = true, false
			continue
		}
		switch tok {
		case json.Delim('{'):
			levels = append(levels, &level{names: map[string]bool{}, name: true})
			continue
		case json.Delim('['):
			levels = append(levels, &level{})
			continue
		case json.Delim('}'), json.Delim(']'):
			levels = levels[:n-1]
		}
		if n = len(levels); n > 0 && levels[n-1].names != nil {
			levels[n-1].name = true
		}
	}
}

// exactNames refuses a payload, sign-in or account object with a name its
// type does not have exactly: encoding/json matches a field's name in any
// case, so "Agent" after "agent" would set the agent again.
func exactNames(data []byte) error {
	var top map[string]json.RawMessage
	var ins []map[string]json.RawMessage
	if json.Unmarshal(data, &top) != nil {
		return errors.New("it is not a JSON object")
	}
	if err := namedIn(top, Payload{}); err != nil {
		return err
	}
	if raw, ok := top["sign_ins"]; ok && json.Unmarshal(raw, &ins) != nil {
		return errors.New("its sign_ins are not JSON objects")
	}
	for _, in := range ins {
		if err := namedIn(in, SignIn{}); err != nil {
			return err
		}
		var account map[string]json.RawMessage
		if json.Unmarshal(in["account"], &account) == nil {
			if err := namedIn(account, Account{}); err != nil {
				return err
			}
		}
	}
	return nil
}

// namedIn refuses a name of obj that is not exactly the JSON name of a
// field of the struct of.
func namedIn(obj map[string]json.RawMessage, of any) error {
	t := reflect.TypeOf(of)
	names := make([]string, t.NumField())
	for i := range names {
		names[i], _, _ = strings.Cut(t.Field(i).Tag.Get("json"), ",")
	}
	for name := range obj {
		if !slices.Contains(names, name) {
			return fmt.Errorf("it names %q, which a sign-ins file does not have", name)
		}
	}
	return nil
}

// canonical is a checked sign-in's fields as Keep or a string encodes
// them anew, so what is written is what was checked, never the file's own
// bytes.
func canonical(in SignIn) map[string]json.RawMessage {
	var allow map[string][]string
	switch in.Agent {
	case Claude:
		allow = Fields[ClaudeFile]
	case Codex:
		mode, _ := CodexMode(object(in.Fields))
		allow = CodexFields(mode)
	default:
		out := make(map[string]json.RawMessage, len(in.Fields))
		for name, raw := range in.Fields {
			var s string
			_ = json.Unmarshal(raw, &s)
			out[name], _ = json.Marshal(s)
		}
		return out
	}
	kept, _, _ := Keep(object(in.Fields), allow)
	return kept
}

// Check refuses a payload of another format, and one naming an agent,
// slot or field not on the lists, a field of the wrong type, a sign-in
// without its key or token, or one sign-in twice. Its errors name agents,
// slots and fields, never a value.
func Check(p Payload) error {
	if p.Format != Format {
		return fmt.Errorf("the file is format %d; this server reads format %d", p.Format, Format)
	}
	seen := map[[2]string]bool{}
	for _, in := range p.SignIns {
		key := [2]string{in.Agent, in.Slot}
		if seen[key] {
			return fmt.Errorf("the file holds the %q sign-in %q twice", in.Agent, in.Slot)
		}
		seen[key] = true
		if err := checkSignIn(in); err != nil {
			return fmt.Errorf("the %q sign-in %q: %w", in.Agent, in.Slot, err)
		}
	}
	return nil
}

func checkSignIn(in SignIn) error {
	if in.Agent != Claude && in.Slot != DefaultSlot {
		return errors.New("only a Claude Code login has a slot other than default")
	}
	if in.Agent != GitHub && in.Account.User != "" {
		return errors.New("only a GitHub sign-in names a user")
	}
	if in.Agent != Claude && (in.Account.Plan != "" || in.Account.Email != "" || in.Account.OrganizationID != "" || in.Account.OrganizationName != "") {
		return errors.New("only a Claude Code login records a plan, email or organisation")
	}
	switch in.Agent {
	case Claude:
		if in.Slot != DefaultSlot {
			if err := domain.ValidateLoginName(in.Slot); err != nil {
				return err
			}
		}
		if err := exactly(in.Fields, Fields[ClaudeFile]); err != nil {
			return err
		}
		var oauth struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
		}
		_ = json.Unmarshal(in.Fields["claudeAiOauth"], &oauth)
		if strings.TrimSpace(oauth.AccessToken) == "" && strings.TrimSpace(oauth.RefreshToken) == "" {
			return errors.New("it holds no subscription sign-in")
		}
	case Codex:
		mode, err := CodexMode(object(in.Fields))
		if err != nil || (mode != CodexAPIKey && mode != CodexChatGPT) {
			return errors.New("it is neither an API key nor a ChatGPT sign-in")
		}
		if err = exactly(in.Fields, CodexFields(mode)); err != nil {
			return err
		}
		if CodexKind(in.Fields) == "" {
			return errors.New("it holds no key or token")
		}
	case GitHub:
		for name, raw := range in.Fields {
			var s string
			if !slices.Contains(githubFields, name) || json.Unmarshal(raw, &s) != nil {
				return fmt.Errorf("field %q is not one a GitHub sign-in carries", name)
			}
		}
		var token string
		_ = json.Unmarshal(in.Fields["oauth_token"], &token)
		if token == "" {
			return errors.New("it holds no token")
		}
	case Linear:
		var key string
		if len(in.Fields) != 1 || json.Unmarshal(in.Fields["api_key"], &key) != nil || strings.TrimSpace(key) == "" {
			return errors.New("it holds anything but its api_key")
		}
	default:
		return errors.New("no list of its fields exists")
	}
	return nil
}

// object is fields as the JSON object they came from.
func object(fields map[string]json.RawMessage) []byte {
	data, err := json.Marshal(fields)
	if err != nil {
		return nil
	}
	return data
}

// exactly refuses fields unless Keep would keep every one of them.
func exactly(fields map[string]json.RawMessage, allow map[string][]string) error {
	if len(fields) == 0 {
		return errors.New("it holds no field")
	}
	_, dropped, err := Keep(object(fields), allow)
	if err != nil {
		return err
	}
	if len(dropped) > 0 {
		name, _, _ := strings.Cut(dropped[0], " ")
		return fmt.Errorf("field %q is not one it carries, or not of its type", name)
	}
	return nil
}

// CodexKind is how a person names the Codex login fields hold: "API key",
// "ChatGPT sign-in", or "" when its key or tokens are empty.
func CodexKind(fields map[string]json.RawMessage) string {
	mode, err := CodexMode(object(fields))
	if err != nil {
		return ""
	}
	var key string
	var tokens struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
	}
	_ = json.Unmarshal(fields["OPENAI_API_KEY"], &key)
	_ = json.Unmarshal(fields["tokens"], &tokens)
	switch {
	case mode == CodexAPIKey && key != "":
		return "API key"
	case mode == CodexChatGPT && (tokens.Access != "" || tokens.Refresh != ""):
		return "ChatGPT sign-in"
	}
	return ""
}

// LoginFile is the login file file names, with fields in place of every
// field of the file's list: the other fields of current, a JSON object,
// stay. A current that is empty or no JSON object gives fields alone. A
// Codex file gets the auth_mode fields resolve to, so a selector it keeps,
// such as a personal access token, does not choose another login.
func LoginFile(file string, current []byte, fields map[string]json.RawMessage) ([]byte, error) {
	var out map[string]json.RawMessage
	if json.Unmarshal(current, &out) != nil || out == nil {
		out = map[string]json.RawMessage{}
	}
	for name := range Fields[file] {
		delete(out, name)
	}
	maps.Copy(out, fields)
	if file == CodexFile {
		mode, err := CodexMode(object(fields))
		if err != nil {
			return nil, err
		}
		if out["auth_mode"], err = json.Marshal(mode); err != nil {
			return nil, err
		}
	}
	return json.MarshalIndent(out, "", "  ")
}

// GitHubHosts returns gh's hosts.yml current with its github.com entry set
// to fields alone; every other host stays. current must be empty or the
// shape GitHubFields reads.
func GitHubHosts(current []byte, fields map[string]json.RawMessage) ([]byte, error) {
	if _, _, err := GitHubFields(current); err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(current, &doc); err != nil {
		return nil, errNotGitHubYAML
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	entry := &yaml.Node{Kind: yaml.MappingNode}
	for _, name := range githubFields {
		var value string
		if json.Unmarshal(fields[name], &value) == nil {
			entry.Content = append(entry.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: name}, &yaml.Node{Kind: yaml.ScalarNode, Value: value})
		}
	}
	hosts := doc.Content[0]
	for i := 0; i+1 < len(hosts.Content); i += 2 {
		if hosts.Content[i].Value == "github.com" {
			hosts.Content[i+1] = entry
			return yaml.Marshal(&doc)
		}
	}
	hosts.Content = append(hosts.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "github.com"}, entry)
	return yaml.Marshal(&doc)
}
