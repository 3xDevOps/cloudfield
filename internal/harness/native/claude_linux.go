package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

var (
	errClaude     = errors.New("unsupported or incomplete Claude history")
	claudeProject = regexp.MustCompile("^/[a-zA-Z0-9-]+(/[a-zA-Z0-9-]+)*$")
	claudeChild   = regexp.MustCompile("^agent(-[a-zA-Z0-9]+)?[.]jsonl$")
	claudeEdit    = regexp.MustCompile("^[a-zA-Z0-9_-]+@v[1-9][0-9]*$")
)

type ClaudeHistory map[string][]byte

func claudePaths(id, cwd string) (string, string, error) {
	p, _ := harness.Lookup("claude")
	if !p.ConversationID.MatchString(id) || !claudeProject.MatchString(cwd) {
		return "", "", errClaude
	}
	return path.Join(p.Conversations[0], strings.ReplaceAll(cwd, "/", "-"), id), path.Join(p.Conversations[1], id), nil
}

// CaptureClaude requires an independently identified session in a frozen private home.
func CaptureClaude(home *os.Root, id, cwd string) (ClaudeHistory, error) {
	base, edits, err := claudePaths(id, cwd)
	if err != nil {
		return nil, err
	}
	if err = checkDir(home, path.Dir(base), nil); err != nil {
		return nil, err
	}
	names := []string{base + ".jsonl"}
	for _, dir := range []string{base, base + "/subagents", edits} {
		if err = checkDir(home, dir, nil); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		entries, err := fs.ReadDir(home.FS(), dir)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if dir == base && e.Name() == "subagents" && e.IsDir() {
				continue
			}
			if dir == base || len(names) >= 1024 {
				return nil, errClaude
			}
			names = append(names, path.Join(dir, e.Name()))
		}
	}
	h := ClaudeHistory{}
	remaining := int64(maxHistory)
	for _, name := range names {
		if !claudeFile(name, base, edits) {
			return nil, errClaude
		}
		info, err := home.Lstat(name)
		if err != nil {
			return nil, err
		}
		remaining -= info.Size()
		if remaining < 0 || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return nil, errClaude
		}
		data, err := home.ReadFile(name)
		if err != nil {
			return nil, err
		}
		if int64(len(data)) != info.Size() {
			return nil, errClaude
		}
		h[name] = data
	}
	if !h.validClaude(base, edits, id, cwd) {
		return nil, errClaude
	}
	return h, nil
}

func claudeFile(name, base, edits string) bool {
	if !fs.ValidPath(name) {
		return false
	}
	switch path.Dir(name) {
	case edits:
		return claudeEdit.MatchString(path.Base(name))
	case base + "/subagents":
		return claudeChild.MatchString(path.Base(name))
	}
	return name == base+".jsonl"
}

func claudeField(field string) bool {
	switch field {
	case "version", "type", "sessionId", "cwd", "uuid", "agentId", "timestamp", "userType", "gitBranch", "slug", "requestId",
		"entrypoint", "parentUuid", "isSidechain", "message", "role", "id", "model", "stop_reason", "stop_sequence",
		"usage", "content", "text", "input_tokens", "output_tokens", "cache_creation_input_tokens", "cache_read_input_tokens":
		return true
	}
	return false
}

func (h ClaudeHistory) validClaude(base, edits, id, cwd string) bool {
	if len(h) > 1024 || len(h[base+".jsonl"]) == 0 {
		return false
	}
	p, _ := harness.Lookup("claude")
	remaining := maxHistory
	for name, data := range h {
		remaining -= len(data)
		if remaining < 0 || !claudeFile(name, base, edits) {
			return false
		}
		if path.Dir(name) == edits {
			continue
		}
		if !utf8.Valid(data) || !bytes.HasSuffix(data, []byte{10}) {
			return false
		}
		seen := map[string]bool{}
		child := name != base+".jsonl"
		for line := range bytes.SplitSeq(data[:len(data)-1], []byte{10}) {
			var row struct {
				Type, Version, SessionID, Cwd, UUID, AgentID                string
				Timestamp, UserType, GitBranch, Slug, RequestID, EntryPoint string
				ParentUUID                                                  json.RawMessage
				IsSidechain                                                 bool
				Message                                                     struct {
					Role, ID, Type, Model string
					StopReason            string `json:"stop_reason"`
					StopSequence          string `json:"stop_sequence"`
					Usage                 map[string]json.RawMessage
					Content               json.RawMessage
				}
			}
			if !exactFields(json.NewDecoder(bytes.NewReader(line)), 0, claudeField) {
				return false
			}
			if !decode(line, &row) || row.Version != "" && row.Version != "2.1.358" || row.SessionID != id || row.Cwd != cwd || !p.ConversationID.MatchString(row.UUID) || seen[row.UUID] || row.IsSidechain != child {
				return false
			}
			if child {
				expected := "agent.jsonl"
				if row.AgentID != "" {
					expected = "agent-" + row.AgentID + ".jsonl"
				}
				if path.Base(name) != expected {
					return false
				}
			} else if row.AgentID != "" {
				return false
			}
			var parent string
			if string(row.ParentUUID) != "null" {
				if json.Unmarshal(row.ParentUUID, &parent) != nil || !seen[parent] {
					return false
				}
			} else if len(seen) != 0 {
				return false
			}
			seen[row.UUID] = true
			if (row.Type != "user" && row.Type != "assistant") || row.Message.Role != row.Type {
				return false
			}
			var content string
			if json.Unmarshal(row.Message.Content, &content) == nil {
				if content == "" {
					return false
				}
				continue
			}
			var blocks []struct{ Type, Text string }
			if !decode(row.Message.Content, &blocks) || len(blocks) == 0 {
				return false
			}
			for _, b := range blocks {
				if b.Type != "text" || b.Text == "" {
					return false
				}
			}
		}
	}
	return true
}

// Digest binds the entire file set to the frozen record.
func (h ClaudeHistory) Digest() [32]byte {
	data, _ := json.Marshal(h)
	return sha256.Sum256(data)
}

// RestoreClaude requires a fresh private home. Discard it on any failure.
func (h ClaudeHistory) RestoreClaude(home *os.Root, id, cwd string, digest [32]byte) error {
	base, edits, err := claudePaths(id, cwd)
	if err != nil || !h.validClaude(base, edits, id, cwd) || h.Digest() != digest {
		return errClaude
	}
	dirs := restoreDirs{}
	for _, dir := range []string{path.Dir(base), edits} {
		if err = checkDir(home, dir, dirs); err != nil {
			return err
		}
		entries, readErr := fs.ReadDir(home.FS(), dir)
		if readErr != nil {
			return readErr
		}
		if len(entries) != 0 {
			return errClaude
		}
	}
	for name, data := range h {
		if err = checkDir(home, path.Dir(name), dirs); err != nil {
			return err
		}
		f, err := home.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		if err == nil {
			err = f.Sync()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return dirs.sync(home)
}
