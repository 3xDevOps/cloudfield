// Package secretscreen screens what a read behind the assistant-access
// option returns before it leaves the assistant's tool socket: it keeps
// only the fields a method lists, drops credential files, and replaces
// text shaped like a known secret in every string and key. It is not a
// scanner: a secret in a shape it does not know passes.
package secretscreen

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"iter"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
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
	// Environment are fields, as paths like Fields', that hold an
	// environment: one present reads [secret] whole, its names too,
	// whatever it holds.
	Environment []string
	// Plain are fields, as paths like Environment's, the name rule leaves
	// alone: neither their own name nor a name field beside them blanks
	// them. The text rule still runs on them.
	Plain []string
	// Picture is a top-level field of Fields holding a PNG in standard
	// base64, which passes whole, unscreened by the text and name rules;
	// anything else there refuses the reply.
	Picture string
}

// Files says where a call names files of a checkout, for the files rule.
type Files struct {
	// Read is the params field naming a file the reply holds whole, under
	// content.
	Read string
	// List is the reply field, as a path like Fields', listing paths at
	// any depth; see Files.listing. Dir is the params field those paths,
	// and Read's, are relative to.
	List, Dir string
	Keys      []string
}

var (
	// ErrCredentialFile refuses a credential file, a read whose content the
	// files rule cannot clear whole, or a reply holding a BEGIN line.
	ErrCredentialFile = errors.New("credential file: not read")
	// ErrParams refuses params the method's handler does not decode.
	ErrParams = errors.New("invalid params")
	// errNotJSON quotes nothing of the reply, as a decoder's error can.
	errNotJSON = errors.New("secretscreen: the reply is not JSON")
)

// Request is params as the method's handler decodes them, which the call
// goes on with, so the files rule judges what the handler acts on; it
// refuses a call that reads a credential file whole.
func Request(s Shape, params json.RawMessage) (json.RawMessage, error) {
	params, err := decoded(s.Params, params)
	if err != nil {
		return nil, err
	}
	if s.Files.Read != "" && CredentialFile(path.Join(stringField(params, s.Files.Dir), stringField(params, s.Files.Read))) {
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

// Reply is reply as the assistant may receive it: refused whole when any of
// its strings or keys holds a BEGIN line, then the files rule, then
// only s's fields, with its environment fields blanked, then the text rule
// on every string and key, and every value a secret's name holds blanked
// but Plain's. A method that lists no fields answers only an empty object.
func Reply(s Shape, params, reply json.RawMessage) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(reply))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, errNotJSON
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errNotJSON
	}
	if begin, err := holdsBegin(reply); err != nil {
		return nil, err
	} else if begin {
		return nil, ErrCredentialFile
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
	picture, err := s.picture(root)
	if err != nil {
		return nil, err
	}
	if picture != "" {
		delete(root, s.Picture)
	}
	kept, _ := keep(root, tree(s.Fields))
	for _, p := range s.Environment {
		kept = at(kept, steps(p), blankWhole)
	}
	screened := screen(kept, tree(s.Plain))
	if picture != "" {
		screened.(map[string]any)[s.Picture] = picture
	}
	out, err := json.Marshal(screened)
	if err != nil {
		return nil, fmt.Errorf("secretscreen: encode the reply: %w", err)
	}
	return out, nil
}

var errNotPicture = errors.New("secretscreen: the picture field holds no PNG")

// picture is the value of root's picture field, or "" with none: a PNG
// in standard base64 exactly as it encodes.
func (s Shape) picture(root map[string]any) (string, error) {
	v, ok := root[s.Picture]
	if s.Picture == "" || !ok || !slices.Contains(s.Fields, s.Picture) {
		return "", nil
	}
	encoded, _ := v.(string)
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || base64.StdEncoding.EncodeToString(data) != encoded {
		return "", errNotPicture
	}
	if _, err = png.DecodeConfig(bytes.NewReader(data)); err != nil {
		return "", errNotPicture
	}
	return encoded, nil
}

// ErrorText is msg, an error a read returned with data, as the assistant
// may receive it: refused whole when msg or data holds a BEGIN line, else
// msg through the text rule.
func ErrorText(msg string, data json.RawMessage) (string, error) {
	if pemBegin.MatchString(msg) {
		return "", ErrCredentialFile
	}
	if len(bytes.TrimSpace(data)) > 0 {
		if begin, err := holdsBegin(data); err != nil {
			return "", err
		} else if begin {
			return "", ErrCredentialFile
		}
	}
	return Text(msg), nil
}

// beginLine is the BEGIN line of a PEM block or of key material framed the
// same way, whatever its label, or a line starting as one does, such as a
// preview cut short.
const beginLine = `(?:-----BEGIN [^\n]*?-----|(?m:^)-----BEGIN )`

var pemBegin = regexp.MustCompile(beginLine)

// holdsBegin reports whether any string or key in raw holds a BEGIN line,
// read as tokens so a value or key a later duplicate key replaces counts.
func holdsBegin(raw json.RawMessage) (bool, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, errNotJSON
		}
		if s, ok := tok.(string); ok && pemBegin.MatchString(s) {
			return true, nil
		}
	}
}

func (f Files) apply(params json.RawMessage, root map[string]any) error {
	if truncated, _ := root["truncated"].(bool); f.Read != "" && truncated {
		return ErrCredentialFile
	}
	if f.List != "" {
		dir := stringField(params, f.Dir)
		at(root, steps(f.List), func(v any) any { return f.listing(v, dir, dir) })
	}
	return nil
}

func stringField(raw json.RawMessage, field string) string {
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	s, _ := fields[field].(string)
	return s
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

// at is v with each value at the path of steps replaced by fn's. An array
// met where a name is due is walked item by item, and a map met where []
// is due is taken both as an item and as a map of items.
func at(v any, steps []string, fn func(any) any) any {
	if len(steps) == 0 {
		return fn(v)
	}
	switch v := v.(type) {
	case map[string]any:
		if steps[0] == "[]" {
			if len(steps) == 1 {
				return fn(v)
			}
			at(v, steps[1:], fn)
			for key, item := range v {
				v[key] = at(item, steps[1:], fn)
			}
		} else if child, ok := v[steps[0]]; ok {
			v[steps[0]] = at(child, steps[1:], fn)
		}
	case []any:
		rest := steps
		if steps[0] == "[]" {
			rest = steps[1:]
		}
		for i := range v {
			v[i] = at(v[i], rest, fn)
		}
	}
	return v
}

// blankWhole is v as [secret] whatever it holds, true, false and null too.
func blankWhole(any) any { return secret }

// blank is v as [secret], but for true, false and null, which hold none.
func blank(v any) any {
	switch v.(type) {
	case bool, nil:
		return v
	}
	return secret
}

// screen is v through the text rule and the name rule, which leaves alone
// each field at a leaf of plain, a trie of Plain paths at v.
func screen(v any, plain node) any {
	switch v := v.(type) {
	case string:
		return Text(v)
	case []any:
		items, ok := plain["[]"]
		if !ok {
			items = plain
		}
		return screenItems(v, items)
	case map[string]any:
		return screenMap(v, plain)
	}
	return v
}

// screenItems screens each run of adjacent strings of items as one text, a
// line each, so a secret split across them is judged whole, then splits it
// back into as many items.
func screenItems(items []any, plain node) []any {
	for i := 0; i < len(items); {
		var run []string
		for j := i; j < len(items); j++ {
			s, ok := items[j].(string)
			if !ok {
				break
			}
			run = append(run, s)
		}
		if len(run) == 0 {
			items[i] = screen(items[i], plain)
			i++
			continue
		}
		lines := strings.Split(text(strings.Join(run, "\n"), true), "\n")
		for _, s := range run {
			n := strings.Count(s, "\n") + 1
			items[i] = strings.Join(lines[:n], "\n")
			lines = lines[n:]
			i++
		}
	}
	return items
}

// nameKeys are the fields of an object that can name its other values, as
// in {"name": "DB_PASSWORD", "value": "..."}.
var nameKeys = []string{"name", "key", "variable", "var"}

// screenMap screens m's keys and values, but blanks each value a secret's
// name holds, other than a number, true, false or null: by its own key, or
// by a name field beside it whose value is a secret's name. A name field
// beside a value field is a name whatever its own key says. A field at a
// leaf of plain is never blanked.
func screenMap(m map[string]any, plain node) map[string]any {
	var names []string
	named, valued := false, false
	for key, value := range m {
		lower := strings.ToLower(key)
		valued = valued || lower == "value"
		if s, ok := value.(string); ok && slices.Contains(nameKeys, lower) {
			names = append(names, key)
			named = named || SecretName(s)
		}
	}
	out := make(map[string]any, len(m))
	for key, value := range m {
		isName := slices.Contains(names, key)
		_, number := value.(json.Number)
		below, ok := plain[key]
		left := ok && len(below) == 0
		if !left && !number && (named && !isName || SecretName(key) && (!isName || !valued)) {
			out[Text(key)] = blank(value)
		} else {
			out[Text(key)] = screen(value, below)
		}
	}
	return out
}

// secretWords are the words that make a name a secret's, alone or joined
// into one word.
var secretWords = []string{"password", "passwd", "pwd", "pass", "passphrase", "passcode", "secret", "token", "key", "auth",
	"authorization", "credential", "cookie", "session", "private", "apikey", "accesskey", "secretkey", "privatekey", "authkey",
	"authtoken", "accesstoken", "refreshtoken", "sessionid", "sessiontoken", "sessionkey", "clientsecret"}

var identifier = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// SecretName reports whether name is an identifier with a word of
// secretWords, in any case or in the plural.
func SecretName(name string) bool {
	if !identifier.MatchString(name) {
		return false
	}
	for _, word := range words(name) {
		word = strings.ToLower(word)
		if slices.Contains(secretWords, word) || slices.Contains(secretWords, strings.TrimSuffix(word, "s")) {
			return true
		}
	}
	return false
}

// words splits name at anything but a letter or a digit, and before each
// upper-case letter that starts a word: "dbAPIKey_v2" is db, API, Key, v2.
func words(name string) []string {
	var out []string
	runes := []rune(name)
	start := 0
	for i, r := range runes {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			if i > start {
				out = append(out, string(runes[start:i]))
			}
			start = i + 1
		case i > start && unicode.IsUpper(r) && (!unicode.IsUpper(runes[i-1]) || i+1 < len(runes) && unicode.IsLower(runes[i+1])):
			out = append(out, string(runes[start:i]))
			start = i
		}
	}
	if start < len(runes) {
		out = append(out, string(runes[start:]))
	}
	return out
}

const secret = "[secret]"

var (
	scheme = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://`)
	// rules are the shapes Text replaces, in order; each is replaced after
	// its first group, when it has one, up to its tail group, when it has
	// one.
	rules = []rule{
		{re: regexp.MustCompile(`(?s)` + beginLine + `.*?(?:-----END [^\n]*?-----|$)`)},
		{re: regexp.MustCompile(`gh[pousr]_[A-Za-z0-9_]+|github_pat_[A-Za-z0-9_]+`)},
		{re: regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*`)},
		// Token shapes start a word, which _ ends too.
		{re: regexp.MustCompile(`(^|[^A-Za-z0-9])(?:sk-[A-Za-z0-9_-]{16,}|xox[abposre]-[A-Za-z0-9-]+|xapp-[A-Za-z0-9-]{10,}|` +
			`(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}|whsec_[A-Za-z0-9]{16,}|(?:glpat|glrt|pypi)-[A-Za-z0-9_-]{16,}|` +
			`(?:npm|hf|shpat|shpss|dop_v1)_[A-Za-z0-9]{16,}|lin_api_[A-Za-z0-9]{16,}|hv[sb]\.[A-Za-z0-9_-]{16,}|AGE-SECRET-KEY-1[A-Z0-9]{16,}|` +
			`(?:AKIA|ASIA)[A-Z0-9]{16}|AIza[A-Za-z0-9_-]{35}|SG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{16,})`)},
		// An authentication header's whole value, after its scheme word,
		// whatever its length or shape.
		{re: regexp.MustCompile(`(?im)\b((?:proxy-)?authorization["']?[ \t]*[:=][ \t]*(?:(?:bearer|basic|token|digest|negotiate|ntlm)[ \t]+)?)[^\n]+`)},
		// A Bearer credential of eight characters or more, or one that is
		// not a plain word, so "the bearer token is" stays prose.
		{re: regexp.MustCompile(`(?i)\b(bearer[ \t]+)(?:[A-Za-z0-9._~+/=-]{8,}|[A-Za-z0-9._~+/=-]*[0-9._~+/=-][A-Za-z0-9._~+/=-]*)`)},
		// The value of a command-line flag with a secret's name.
		{re: regexp.MustCompile(`((?:^|[^A-Za-z0-9_-])--?([A-Za-z0-9][A-Za-z0-9_-]*)(?:[ \t]+|=))(?:"(?:[^"\\\n]|\\.)*"?|'[^'\n]*'?|[^\s"'-]\S*)`),
			when: func(s string, m []int) bool { return SecretName(s[m[4]:m[5]]) }},
		// -p, a password only after these commands.
		{re: regexp.MustCompile(`(?i)((?:^|[^A-Za-z0-9_-])(?:sshpass|login|mysql|mysqldump|mysqladmin|mariadb)\b[^\n]*?[ \t]-p[ \t]*)\S+`)},
		{re: regexp.MustCompile(`((?:^|[^A-Za-z0-9_-])(?:-u|--user)(?:[ \t]+|=)[^\s:]+:)\S+`)},
		// A user and password before a host, without a scheme.
		{re: regexp.MustCompile(`((?:^|[^A-Za-z0-9._%+-])[A-Za-z0-9._%+-]+:)[^\s:@/"']+(?P<tail>@)`)},
		// An XML element with a secret's name.
		{re: regexp.MustCompile(`(<([A-Za-z][A-Za-z0-9_.:-]*)(?:[ \t][^>\n]*)?>)[^<]*`),
			when: func(s string, m []int) bool {
				name := s[m[4]:m[5]]
				return SecretName(name) && strings.HasPrefix(s[m[1]:], "</"+name+">")
			}},
		// A run of 48 or more base64 or hex characters: longer than a git
		// commit's hash, with a margin.
		{re: regexp.MustCompile(`(^|[^A-Za-z0-9+/=_-])[A-Za-z0-9+/_-]{48,}={0,2}`), when: encoded},
	}
	// pair takes a quoted value to its closing quote, on a later line too,
	// past quotes escaped by a backslash or doubled, or to the end of the
	// line when it has none; a YAML block value with its indented lines;
	// and any other value to the end of the line, and of each line after
	// one that ends in a backslash.
	pair = regexp.MustCompile(`(?im)(([A-Za-z0-9_.-]+)(?:\\?["'])?[ \t]*([:=])[ \t]*)` +
		`(?:"(?:[^"\\]|\\.|"")*"|"(?:[^"\\\n]|\\.|"")*$|'(?:[^'\\]|\\.|'')*'|'(?:[^'\\\n]|\\.|'')*$|` +
		`[|>][-+0-9]*[ \t]*(?:\n[ \t]+[^\n]*)+|(?:[^\n]*\\\n)*[^\n]+)`)
)

type rule struct {
	re *regexp.Regexp
	// when, if set, says whether a match is a secret.
	when func(s string, m []int) bool
}

// encoded reports whether the run m matched is hex, or base64 with upper-
// and lower-case letters and a digit and a part between slashes of 24
// characters or more, which a path rarely has.
func encoded(s string, m []int) bool {
	run := strings.TrimRight(s[m[3]:m[1]], "=")
	if strings.Trim(run, "0123456789abcdefABCDEF") == "" {
		return true
	}
	longest := 0
	for part := range strings.SplitSeq(run, "/") {
		longest = max(longest, len(part))
	}
	return longest >= 24 && strings.ContainsAny(run, "0123456789") &&
		strings.IndexFunc(run, unicode.IsUpper) >= 0 && strings.IndexFunc(run, unicode.IsLower) >= 0
}

// Text is s with every URL cut to its scheme, host and plain path
// segments, then each known secret shape replaced by [secret]: known
// token prefixes, a JWT, an Authorization header's value, a Bearer
// credential, a PEM block or key material framed like one, a long base64
// or hex run, the value of a flag, an XML element or a NAME=value or
// NAME: value pair whose name is a secret's, and a password in user:pass
// before a host.
func Text(s string) string {
	return text(s, false)
}

// Shaped reports whether s holds text of a secret shape Text replaces.
// Of a URL's path it counts only a segment shaped like a token, so an
// ordinary link passes.
func Shaped(s string) bool {
	t := s
	for _, r := range rules {
		t = r.redact(t, false)
	}
	if pairs(t, false) != s {
		return true
	}
	for from, to := range urlSpans(s) {
		if u, err := url.Parse(s[from:to]); err == nil && slices.ContainsFunc(strings.Split(u.EscapedPath(), "/"), tokenSegment) {
			return true
		}
	}
	return false
}

// tokenRun is a run of base64url characters long enough to be a token.
var tokenRun = regexp.MustCompile(`[A-Za-z0-9_-]{24,}`)

// tokenSegment reports whether a URL path segment holds a run of 24 or
// more base64url characters with a digit and an upper- and a lower-case
// letter, as Text's encoded rule judges a part between slashes.
func tokenSegment(seg string) bool {
	return slices.ContainsFunc(tokenRun.FindAllString(seg, -1), func(run string) bool {
		return strings.ContainsAny(run, "0123456789") && strings.IndexFunc(run, unicode.IsUpper) >= 0 && strings.IndexFunc(run, unicode.IsLower) >= 0
	})
}

// text is Text, keeping the line breaks of what it replaces when lines is
// set, so lines joined into s split into as many lines again.
func text(s string, lines bool) string {
	s = screenURLs(s)
	for _, r := range rules {
		s = r.redact(s, lines)
	}
	return pairs(s, lines)
}

func (r rule) redact(s string, lines bool) string {
	tail := r.re.SubexpIndex("tail")
	var b strings.Builder
	last := 0
	for _, m := range r.re.FindAllStringSubmatchIndex(s, -1) {
		if r.when != nil && !r.when(s, m) {
			continue
		}
		from, to := m[0], m[1]
		if len(m) > 2 {
			from = m[3]
		}
		if tail > 0 {
			to = m[2*tail]
		}
		b.WriteString(s[last:from])
		b.WriteString(blanked(s[from:to], lines))
		last = to
	}
	b.WriteString(s[last:])
	return b.String()
}

// pairs replaces the value of each pair whose name is a secret's. Another
// pair is passed at its name, so a pair in its value is judged too; so is
// an authorization header, whose rule keeps its scheme word, and PASS:, a
// test runner's.
func pairs(s string, lines bool) string {
	var b strings.Builder
	for {
		m := pair.FindStringSubmatchIndex(s)
		if m == nil {
			break
		}
		name := s[m[4]:m[5]]
		if !SecretName(name) || strings.HasSuffix(strings.ToLower(name), "authorization") || s[m[6]:m[7]] == ":" && strings.EqualFold(name, "pass") {
			b.WriteString(s[:m[5]])
			s = s[m[5]:]
			continue
		}
		b.WriteString(s[:m[3]])
		b.WriteString(blanked(s[m[3]:m[1]], lines))
		s = s[m[1]:]
	}
	b.WriteString(s)
	return b.String()
}

// blanked is [secret] for s, with s's line breaks when lines is set.
func blanked(s string, lines bool) string {
	if !lines {
		return secret
	}
	return secret + strings.Repeat("\n", strings.Count(s, "\n"))
}

// screenURLs passes each URL in s through screenURL. A URL runs from its
// scheme to the next space, double quote or angle bracket, so one URL
// holds any other scheme that follows it.
func screenURLs(s string) string {
	var b strings.Builder
	last := 0
	for from, to := range urlSpans(s) {
		b.WriteString(s[last:from])
		b.WriteString(screenURL(s[from:to]))
		last = to
	}
	b.WriteString(s[last:])
	return b.String()
}

// urlSpans yields the start and end of each URL in s, as screenURLs cuts
// them.
func urlSpans(s string) iter.Seq2[int, int] {
	return func(yield func(int, int) bool) {
		last := 0
		for _, m := range scheme.FindAllStringIndex(s, -1) {
			if m[0] < last {
				continue
			}
			last = len(s)
			if j := strings.IndexFunc(s[m[0]:], func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(`"<>`, r) }); j >= 0 {
				last = m[0] + j
			}
			if !yield(m[0], last) {
				return
			}
		}
	}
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
