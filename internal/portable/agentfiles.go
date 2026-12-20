package portable

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SectionFiles holds agent files and agent memory. --only does not name
// it: each part is a separate opt-in, on export and on import.
const SectionFiles = "files"

// MaxAgentFileBytes is the most a file in the files section may hold.
const MaxAgentFileBytes = 256 << 10

// AgentFile is one file of an agent's own directory in the home: Path is
// relative to that directory and matches a Slot of Agent. Lines joined
// with "\n" are the file's bytes, whose SHA-256 is SHA256.
type AgentFile struct {
	Agent  string   `json:"agent"`
	Path   string   `json:"path"`
	SHA256 string   `json:"sha256"`
	Lines  []string `json:"lines"`
}

// Slot is an allow-list entry: Pattern is a path relative to the agent's
// directory in which "*" stands for one name and "*.md" for one name
// ending in .md. Memory marks what the agent wrote itself; Frontmatter
// is the file name pattern of the files whose frontmatter the agent reads
// as settings; a fixed name also matches in any letter case, as on a
// case-insensitive home. Only
// paths that match a slot are opened on export and written on import.
type Slot struct {
	Agent, Pattern string
	Memory         bool
	Frontmatter    string
}

// Slots is the allow list, from each agent's own documentation:
// code.claude.com/docs/en/claude-directory for Claude Code and
// learn.chatgpt.com/docs/agent-configuration/agents-md for Codex.
// Settings, MCP, hook, workflow and login files are on no slot.
var Slots = []Slot{
	{Agent: "claude", Pattern: "CLAUDE.md"},
	{Agent: "claude", Pattern: "rules/*.md"},
	{Agent: "claude", Pattern: "commands/*.md", Frontmatter: "*.md"},
	{Agent: "claude", Pattern: "agents/*.md", Frontmatter: "*.md"},
	{Agent: "claude", Pattern: "skills/*/*.md", Frontmatter: "SKILL.md"},
	{Agent: "claude", Pattern: "projects/*/memory/*.md", Memory: true},
	{Agent: "codex", Pattern: "AGENTS.md"},
	{Agent: "codex", Pattern: "AGENTS.override.md"},
}

// SlotOf is the slot agent and path match. A path matches only as plain
// names: no empty, hidden, "." or ".." part, no control or format
// character, no backslash.
func SlotOf(agent, path string) (Slot, bool) {
	parts := strings.Split(path, "/")
	for _, s := range Slots {
		if s.Agent == agent && matches(strings.Split(s.Pattern, "/"), parts) {
			return s, true
		}
	}
	return Slot{}, false
}

func matches(pattern, parts []string) bool {
	if len(pattern) != len(parts) {
		return false
	}
	for i, p := range pattern {
		if !MatchName(p, parts[i]) {
			return false
		}
	}
	return true
}

// MatchName reports whether name is a plain name that the pattern part p
// matches.
func MatchName(p, name string) bool {
	switch {
	case !plainName(name):
		return false
	case p == "*":
		return true
	case p == "*.md":
		return len(name) > len(".md") && strings.HasSuffix(name, ".md")
	}
	return p == name
}

func plainName(name string) bool {
	if name == "" || name[0] == '.' || len(name) > 255 {
		return false
	}
	for _, r := range name {
		if r == '\\' || r == unicode.ReplacementChar || unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return false
		}
	}
	return true
}

// Label names a file or folder in left_out and in the output: agent:path,
// or, when the scanner flags the path itself, the slot's pattern or no
// path at all.
func Label(agent, path string) string {
	switch s, ok := SlotOf(agent, path); {
	case pathSecret(path) == "":
		return agent + ":" + path
	case ok:
		return agent + ":" + s.Pattern
	}
	return agent + ": a path the secret scanner flags"
}

// NewAgentFile is content as a file entry.
func NewAgentFile(agent, path string, content []byte) AgentFile {
	sum := sha256.Sum256(content)
	return AgentFile{Agent: agent, Path: path, SHA256: hex.EncodeToString(sum[:]), Lines: strings.Split(string(content), "\n")}
}

// Content is the file's bytes.
func (a AgentFile) Content() []byte { return []byte(strings.Join(a.Lines, "\n")) }

// Secret is why the scanner leaves a out, for its path or for its path and
// text scanned together, as rules such as curl-auth-user need; empty when
// it finds nothing.
func (a AgentFile) Secret() string {
	return cmp.Or(pathSecret(a.Path), Secret(a.Path+"\n"+string(a.Content())))
}

// pathSecret scans the path whole and each of its names on a line of its
// own: gitleaks' generic rule needs a delimiter after a value, so a flagged
// folder name followed by "/SKILL.md" passes when scanned whole.
func pathSecret(path string) string {
	return Secret(path + "\n" + strings.ReplaceAll(path, "/", "\n"))
}

// grantKeys are the frontmatter keys with which Claude Code runs a command,
// allows a tool or sends a prompt as the person without asking. They match
// by foldKey, so that no variant of one passes.
var grantKeys = []string{"hooks", "mcpServers", "permissionMode", "allowed-tools", "initialPrompt"}

func foldKey(key string) string {
	return strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(key))
}

// Frontmatter is why a is left out for its frontmatter, empty when it is
// kept: a file matching its slot's Frontmatter whose first line starts
// with "---" must close that block with a "---" line, and each other line
// in it must be blank, a comment, indented by spaces or a "- " item under
// a key, or a plain key at column 0 that is none of grantKeys. A lone CR
// ends a line, as it does for the YAML parser Claude Code uses.
func (a AgentFile) Frontmatter() string {
	name := a.Path[strings.LastIndex(a.Path, "/")+1:]
	if s, _ := SlotOf(a.Agent, a.Path); s.Frontmatter == "" || !MatchName(s.Frontmatter, name) && !strings.EqualFold(s.Frontmatter, name) {
		return ""
	}
	text := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.TrimPrefix(string(a.Content()), "\ufeff"))
	lines := strings.Split(text, "\n")
	if !strings.HasPrefix(lines[0], "---") || strings.Trim(lines[0], "- \t") == "" && strings.TrimRight(lines[0], " \t") != "---" {
		return ""
	}
	if strings.TrimRight(lines[0], " \t") != "---" {
		return "its frontmatter cannot be read: text follows the opening ---"
	}
	declared, keyed := []string{}, false
	for _, line := range lines[1:] {
		line = strings.TrimRight(line, " \t")
		switch {
		case line == "---":
			if len(declared) > 0 {
				return "its frontmatter declares " + strings.Join(declared, ", ") + ", with which Claude Code runs commands, allows tools or sends a prompt for you without asking"
			}
			return ""
		case line == "" || line[0] == '#':
			continue
		case keyed && (line[0] == ' ' || line == "-" || strings.HasPrefix(line, "- ")):
			continue
		}
		key, _, ok := strings.Cut(line, ":")
		if !ok || !plainKey(key) {
			return "its frontmatter cannot be read: a line is not a plain key at column 0 or a value indented under one"
		}
		keyed = true
		for _, g := range grantKeys {
			if foldKey(key) == foldKey(g) && !slices.Contains(declared, g) {
				declared = append(declared, g)
			}
		}
	}
	return "its frontmatter cannot be read: the --- block does not end"
}

func plainKey(key string) bool {
	return key != "" && strings.Trim(key, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") == ""
}

// Binary reports whether content is not text a home editor file may hold:
// it has a NUL byte or is not valid UTF-8.
func Binary(content []byte) bool { return bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content) }

// AddAgentFile adds content as agent's file at path unless it is binary,
// the scanner finds something in it or its frontmatter leaves it out,
// which leaves it out by its label.
func (f *File) AddAgentFile(agent, path string, content []byte) {
	a := NewAgentFile(agent, path, content)
	if Binary(content) {
		f.Leave(Label(agent, path), "binary file")
		return
	}
	if f.clean(Label(agent, path), cmp.Or(a.Secret(), a.Frontmatter())) {
		f.Files = append(f.Files, a)
	}
}

// checkFiles refuses, whole, a files section with an entry outside the
// allow list, a repeated one, or one whose lines do not match its SHA-256.
// Errors name the entry by its place, never by its path.
func checkFiles(files []AgentFile) error {
	seen := map[[2]string]bool{}
	for i, a := range files {
		if _, ok := SlotOf(a.Agent, a.Path); !ok {
			return fmt.Errorf("the export file's files: entry %d names an agent or path that is not on the allow list", i+1)
		}
		if seen[[2]string{a.Agent, a.Path}] {
			return fmt.Errorf("the export file's files: entry %d repeats an earlier one", i+1)
		}
		seen[[2]string{a.Agent, a.Path}] = true
		if NewAgentFile(a.Agent, a.Path, a.Content()).SHA256 != a.SHA256 {
			return fmt.Errorf("the export file's files: entry %d does not match its sha256", i+1)
		}
	}
	return nil
}
