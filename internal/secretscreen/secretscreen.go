// Package secretscreen screens what a read behind the assistant-access
// option returns before it leaves the assistant's tool socket: it keeps
// only the fields a method lists, drops credential files, and replaces
// text shaped like a known secret in every string and key. It is not a
// scanner: a secret in a shape it does not know passes.
package secretscreen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/profile"
)

// Shape is what Reply keeps of a method's reply.
type Shape struct {
	// Params is a value of the type the method's handler decodes its
	// params into; nil when it takes none.
	Params any
	// Fields are the reply's fields the assistant receives, as dotted
	// paths with [] for each item of an array, such as "entries[].name";
	// a path keeps everything below it. Every other field is dropped, and
	// a shape with none keeps nothing.
	Fields []string
	Files  Files
}

// Files says where a call names files of a checkout, for the files rule.
type Files struct {
	// Read is the params field naming a file the reply holds whole, under
	// content.
	Read string
	// List is the reply field listing paths, or entries whose Keys fields
	// are paths; Dir is the params field those paths are relative to.
	List, Dir string
	Keys      []string
}

var (
	// ErrCredentialFile refuses a credential file, or a read whose content
	// the files rule cannot clear whole.
	ErrCredentialFile = errors.New("credential file: not read")
	// ErrParams refuses params the method's handler does not decode.
	ErrParams = errors.New("invalid params")
)

// Request is params as the method's handler decodes them, which the call
// goes on with, so the files rule judges what the handler acts on; it
// refuses a call that reads a credential file whole.
func Request(s Shape, params json.RawMessage) (json.RawMessage, error) {
	params, err := decoded(s.Params, params)
	if err != nil {
		return nil, err
	}
	if s.Files.Read != "" && CredentialFile(stringField(params, s.Files.Read)) {
		return nil, ErrCredentialFile
	}
	return params, nil
}

// decoded is raw decoded into a value of typ's type as the handler decodes
// it, then encoded again; a field the type lacks is refused.
func decoded(typ any, raw json.RawMessage) (json.RawMessage, error) {
	var none map[string]json.RawMessage
	target := any(&none)
	if typ != nil {
		target = reflect.New(reflect.TypeOf(typ)).Interface()
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(target); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrParams, err)
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: data after the params object", ErrParams)
		}
	}
	if typ == nil {
		if len(none) > 0 {
			return nil, fmt.Errorf("%w: this method takes no params", ErrParams)
		}
		return json.RawMessage(`{}`), nil
	}
	return json.Marshal(target)
}

// Reply is reply as the assistant may receive it: the files rule, then
// only s's fields, then the text rule on every string and key. A method
// that lists no fields answers only an empty object.
func Reply(s Shape, params, reply json.RawMessage) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(reply))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("secretscreen: decode the reply: %w", err)
	}
	root, _ := v.(map[string]any)
	if root == nil {
		return nil, errors.New("secretscreen: the reply is not an object")
	}
	if len(s.Fields) == 0 {
		if len(root) > 0 {
			return nil, errors.New("secretscreen: the method lists no fields")
		}
		return json.RawMessage(`{}`), nil
	}
	if err := s.Files.apply(params, root); err != nil {
		return nil, err
	}
	kept, _ := keep(root, tree(s.Fields))
	out, err := json.Marshal(screen(kept))
	if err != nil {
		return nil, fmt.Errorf("secretscreen: encode the reply: %w", err)
	}
	return out, nil
}

// beginLine is the BEGIN line of a PEM block or of key material framed the
// same way, whatever its label.
const beginLine = `-----BEGIN [^\n]*?-----`

var pemBegin = regexp.MustCompile(beginLine)

func (f Files) apply(params json.RawMessage, root map[string]any) error {
	if f.Read != "" {
		content, _ := root["content"].(string)
		if truncated, _ := root["truncated"].(bool); truncated || pemBegin.MatchString(content) {
			return ErrCredentialFile
		}
	}
	if f.List == "" {
		return nil
	}
	items, _ := root[f.List].([]any)
	dir := stringField(params, f.Dir)
	kept := make([]any, 0, len(items))
	for _, item := range items {
		if !f.credential(dir, item) {
			kept = append(kept, item)
		}
	}
	if items != nil {
		root[f.List] = kept
	}
	return nil
}

// credential reports whether a listed item, a path or an entry, names a
// credential file in any of its path fields.
func (f Files) credential(dir string, item any) bool {
	paths := []any{item}
	if entry, ok := item.(map[string]any); ok {
		paths = paths[:0]
		for _, key := range f.Keys {
			paths = append(paths, entry[key])
		}
	}
	for _, p := range paths {
		if p, ok := p.(string); ok && CredentialFile(path.Join(dir, p)) {
			return true
		}
	}
	return false
}

func stringField(raw json.RawMessage, field string) string {
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	s, _ := fields[field].(string)
	return s
}

// keyFiles are credential files named by an exact path component.
var keyFiles = []string{".netrc", ".git-credentials", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519"}

// CredentialFile reports whether p, a slash-separated path in a checkout,
// is a credential file. Every component counts, at any depth: one the
// member home's deny names cover, .netrc, .git-credentials, gh/hosts.yml,
// anything below .ssh but *.pub, a private key's name, or *.key, *.p12 or
// *.pfx.
func CredentialFile(p string) bool {
	p = path.Clean(p)
	if profile.DeniedBasename(p, memberhome.ShippedDenyNames()) {
		return true
	}
	parts := strings.Split(strings.ToLower(p), "/")
	last := parts[len(parts)-1]
	for i, part := range parts {
		switch {
		case slices.Contains(keyFiles, part),
			strings.HasSuffix(part, ".key"), strings.HasSuffix(part, ".p12"), strings.HasSuffix(part, ".pfx"),
			part == "hosts.yml" && i > 0 && parts[i-1] == "gh",
			part == ".ssh" && i < len(parts)-1 && !strings.HasSuffix(last, ".pub"):
			return true
		}
	}
	return false
}

// node is a trie of field paths; a node without children keeps everything
// below it.
type node map[string]node

func tree(paths []string) node {
	root := node{}
	for _, p := range paths {
		n := root
		for _, step := range steps(p) {
			if n[step] == nil {
				n[step] = node{}
			}
			n = n[step]
		}
	}
	return root
}

// steps splits "entries[].name" into entries, [] and name.
func steps(p string) []string {
	var out []string
	for _, part := range strings.Split(p, ".") {
		name, items := strings.CutSuffix(part, "[]")
		out = append(out, name)
		if items {
			out = append(out, "[]")
		}
	}
	return out
}

// keep is what n keeps of v, and false when it keeps nothing.
func keep(v any, n node) (any, bool) {
	if len(n) == 0 {
		return v, true
	}
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, child := range n {
			if value, ok := v[key]; ok && key != "[]" {
				if kept, ok := keep(value, child); ok {
					out[key] = kept
				}
			}
		}
		return out, true
	case []any:
		child, ok := n["[]"]
		if !ok {
			return nil, false
		}
		out := make([]any, 0, len(v))
		for _, item := range v {
			if kept, ok := keep(item, child); ok {
				out = append(out, kept)
			}
		}
		return out, true
	}
	return nil, false
}

func screen(v any) any {
	switch v := v.(type) {
	case string:
		return Text(v)
	case []any:
		for i := range v {
			v[i] = screen(v[i])
		}
		return v
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, value := range v {
			out[Text(key)] = screen(value)
		}
		return out
	}
	return v
}

const secret = "[secret]"

var (
	scheme = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://`)
	shapes = []*regexp.Regexp{
		regexp.MustCompile(`(?s)` + beginLine + `.*?(?:-----END [^\n]*?-----|$)`),
		regexp.MustCompile(`gh[pousr]_[A-Za-z0-9_]+|github_pat_[A-Za-z0-9_]+`),
	}
	// prefixed are token shapes that start a word, which _ ends too.
	prefixed = regexp.MustCompile(`(^|[^A-Za-z0-9])(?:sk-[A-Za-z0-9_-]{16,}|xox[abposr]-[A-Za-z0-9-]+)`)
	// authorization takes an authentication header's whole value, after
	// its scheme word, whatever its length or shape.
	authorization = regexp.MustCompile(`(?im)\b((?:proxy-)?authorization["']?[ \t]*[:=][ \t]*(?:(?:bearer|basic|token|digest|negotiate|ntlm)[ \t]+)?)[^\n]+`)
	// bearer takes a credential of eight characters or more, or one that is
	// not a plain word, so "the bearer token is" stays prose.
	bearer = regexp.MustCompile(`(?i)\b(bearer[ \t]+)(?:[A-Za-z0-9._~+/=-]{8,}|[A-Za-z0-9._~+/=-]*[0-9._~+/=-][A-Za-z0-9._~+/=-]*)`)
	// pair takes a quoted value to its closing quote, past quotes escaped
	// by a backslash or doubled, or to the end of the line when it has
	// none, and any other value to the end of the line.
	pair = regexp.MustCompile(`(?im)([A-Za-z0-9_.-]*(?:token|secret|password|passwd|api_key|apikey|private_key|credential)[A-Za-z0-9_.-]*["']?[ \t]*[:=][ \t]*)` +
		`("(?:[^"\\\n]|\\.|"")*(?:"|$)|'(?:[^'\\\n]|\\.|'')*(?:'|$)|[^\n]+)`)
)

// Text is s with every URL cut to its scheme, host and plain path
// segments, then each known secret shape replaced by [secret]: GitHub,
// OpenAI-style and Slack tokens, an Authorization header's value, a
// Bearer credential, a PEM block or key material framed like one, and the
// value of a NAME=value or NAME: value pair whose name says it is a token,
// secret, password, API key, private key or credential.
func Text(s string) string {
	s = screenURLs(s)
	for _, re := range shapes {
		s = re.ReplaceAllString(s, secret)
	}
	s = prefixed.ReplaceAllString(s, "${1}"+secret)
	s = authorization.ReplaceAllString(s, "${1}"+secret)
	s = bearer.ReplaceAllString(s, "${1}"+secret)
	return pair.ReplaceAllString(s, "${1}"+secret)
}

// screenURLs passes each URL in s through screenURL. A URL runs from its
// scheme to the next space, double quote or angle bracket, so one URL
// holds any other scheme that follows it.
func screenURLs(s string) string {
	starts := scheme.FindAllStringIndex(s, -1)
	var b strings.Builder
	last := 0
	for _, m := range starts {
		if m[0] < last {
			continue
		}
		end := len(s)
		if j := strings.IndexFunc(s[m[0]:], func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(`"<>`, r) }); j >= 0 {
			end = m[0] + j
		}
		b.WriteString(s[last:m[0]])
		b.WriteString(screenURL(s[m[0]:end]))
		last = end
	}
	b.WriteString(s[last:])
	return b.String()
}

// screenURL rebuilds raw from its scheme, host and path alone, with each
// path segment that is not a plain word of at most 24 letters, '.', '-',
// '_' or '~' replaced by *. A URL that does not parse, or whose host is
// not a name, an address or a bracketed IPv6 address, is [secret] whole.
// Punctuation that ends a sentence stays outside the URL, but for the ']'
// closing a bracketed host.
func screenURL(raw string) string {
	trimmed := raw
	for strings.ContainsAny(trimmed[len(trimmed)-1:], ".,;:!?)]}'`") && !closesHost(trimmed) {
		trimmed = trimmed[:len(trimmed)-1]
	}
	u, err := url.Parse(trimmed)
	if err != nil || !plainHost.MatchString(u.Host) {
		return secret + raw[len(trimmed):]
	}
	segments := strings.Split(u.EscapedPath(), "/")
	for i, seg := range segments {
		if utf8.RuneCountInString(seg) > 24 || strings.IndexFunc(seg, func(r rune) bool { return !unicode.IsLetter(r) && !strings.ContainsRune(".-_~", r) }) >= 0 {
			segments[i] = "*"
		}
	}
	return u.Scheme + "://" + u.Host + strings.Join(segments, "/") + raw[len(trimmed):]
}

// plainHost is a host name or address with an optional port, or a
// bracketed IPv6 address with one.
var plainHost = regexp.MustCompile(`^(?:[\pL\pN._-]+|\[[0-9A-Fa-f:.]+\])(?::[0-9]*)?$`)

// closesHost reports whether raw ends with the ']' of a bracketed host
// with nothing after it.
func closesHost(raw string) bool {
	rest := raw[strings.Index(raw, "://")+3:]
	return strings.HasSuffix(rest, "]") && strings.LastIndex(rest, "[") >= 0 && !strings.ContainsAny(rest, "/?#")
}
