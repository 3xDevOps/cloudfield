package portable

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
// ending in .md. Memory marks what the agent wrote itself. Only paths that
// match a slot are opened on export and written on import.
type Slot struct {
	Agent, Pattern string
	Memory         bool
}

// Slots is the allow list, from each agent's own documentation:
// code.claude.com/docs/en/claude-directory for Claude Code and
// learn.chatgpt.com/docs/agent-configuration/agents-md for Codex.
// Settings, MCP, hook, workflow and login files are on no slot.
var Slots = []Slot{
	{Agent: "claude", Pattern: "CLAUDE.md"},
	{Agent: "claude", Pattern: "rules/*.md"},
	{Agent: "claude", Pattern: "commands/*.md"},
	{Agent: "claude", Pattern: "agents/*.md"},
	{Agent: "claude", Pattern: "skills/*/*.md"},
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

// Binary reports whether content is not text a home editor file may hold:
// it has a NUL byte or is not valid UTF-8.
func Binary(content []byte) bool { return bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content) }

// AddAgentFile adds content as agent's file at path unless it is binary or
// the scanner finds something in it, which leaves it out by its label.
func (f *File) AddAgentFile(agent, path string, content []byte) {
	a := NewAgentFile(agent, path, content)
	if Binary(content) {
		f.Leave(Label(agent, path), "binary file")
		return
	}
	if f.clean(Label(agent, path), a.Secret()) {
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
