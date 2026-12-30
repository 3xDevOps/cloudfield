// Package native handles local state in frozen, private agent homes.
package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

const maxHistory = 16 << 20

var errUnsupported = errors.New("unsupported or incomplete pi history")

type PiHistory struct {
	Name string
	Data []byte
}

func piDir(id, cwd string) (string, error) {
	p, _ := harness.Lookup("pi")
	if !p.ConversationID.MatchString(id) || !path.IsAbs(cwd) || path.Clean(cwd) != cwd || cwd == "/" || strings.ContainsAny(cwd, "\\:\x00") {
		return "", errUnsupported
	}
	return path.Join(p.Conversations[0], "--"+strings.ReplaceAll(cwd[1:], "/", "-")+"--"), nil
}

type restoreDirs map[string]bool

func checkDir(home *os.Root, dir string, dirs restoreDirs) error {
	var prefix string
	for part := range strings.SplitSeq(dir, "/") {
		prefix = path.Join(prefix, part)
		if dirs != nil {
			if err := home.Mkdir(prefix, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			dirs[prefix] = true
			dirs["."] = true
		}
		info, err := home.Lstat(prefix)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errUnsupported
		}
	}
	return nil
}

func (dirs restoreDirs) sync(home *os.Root) error {
	// Flush each directory before the parent entry that names it.
	for _, dir := range slices.Backward(slices.Sorted(maps.Keys(dirs))) {
		f, err := home.Open(dir)
		if err != nil {
			return err
		}
		if err = errors.Join(f.Sync(), f.Close()); err != nil {
			return err
		}
	}
	return nil
}

// CapturePi requires a quiescent home and an independently recorded native ID.
func CapturePi(home *os.Root, id, cwd string) (PiHistory, error) {
	dir, err := piDir(id, cwd)
	if err != nil {
		return PiHistory{}, err
	}
	if err = checkDir(home, dir, nil); err != nil {
		return PiHistory{}, err
	}
	entries, err := fs.ReadDir(home.FS(), dir)
	if err != nil {
		return PiHistory{}, err
	}
	var name string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), "_"+id+".jsonl") {
			if name != "" {
				return PiHistory{}, errUnsupported
			}
			name = entry.Name()
		}
	}
	if name == "" {
		return PiHistory{}, errUnsupported
	}
	rel := path.Join(dir, name)
	info, err := home.Lstat(rel)
	if err != nil {
		return PiHistory{}, err
	}
	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 || info.Size() > maxHistory {
		return PiHistory{}, errUnsupported
	}
	f, err := home.Open(rel)
	if err != nil {
		return PiHistory{}, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxHistory+1))
	if err != nil {
		return PiHistory{}, err
	}
	h := PiHistory{name, data}
	if int64(len(data)) != info.Size() || !h.valid(id, cwd) {
		return PiHistory{}, errUnsupported
	}
	return h, nil
}

// RestorePi requires a fresh private home and a digest from the frozen record.
func (h PiHistory) RestorePi(home *os.Root, id, cwd string, digest [32]byte) error {
	dir, err := piDir(id, cwd)
	if err != nil || sha256.Sum256(h.Data) != digest || !h.valid(id, cwd) {
		return errUnsupported
	}
	dirs := restoreDirs{}
	if err = checkDir(home, dir, dirs); err != nil {
		return err
	}
	entries, err := fs.ReadDir(home.FS(), dir)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errUnsupported
	}
	rel := path.Join(dir, h.Name)
	f, err := home.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(h.Data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, home.Remove(rel))
	}
	return dirs.sync(home)
}

// encoding/json accepts duplicate fields and folds case. Native readers use exact names.
func exactFields(d *json.Decoder, remaining int, allowed func(string) bool) bool {
	if remaining < 0 {
		return false
	}
	token, err := d.Token()
	if err != nil {
		return false
	}
	if token != json.Delim('{') && token != json.Delim('[') {
		return true
	}
	seen := map[string]bool{}
	for d.More() {
		if token == json.Delim('{') {
			k, readErr := d.Token()
			field, ok := k.(string)
			if readErr != nil || !ok || seen[field] {
				return false
			}
			if !allowed(field) {
				return false
			}
			seen[field] = true
		}
		if !exactFields(d, remaining-1, allowed) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}

func piField(field string) bool {
	switch field {
	case "type", "id", "cwd", "timestamp", "version", "parentId", "message", "role", "content", "text",
		"sections", "preamble", "tools", "rules", "docs", "addendum",
		"api", "provider", "model", "modelId", "thinkingLevel", "providerThinkingLevel",
		"durationMs", "responseId", "responseModel", "stopReason", "rawStopReason",
		"usage", "input", "output", "cacheRead", "cacheWrite", "reasoning", "totalTokens", "cost", "total", "totalFromProvider":
		return true
	case "toolsAdded", "name", "description", "parameters", "required", "properties", "path", "offset", "limit",
		"constrainedSampling", "strict", "command", "timeout", "edits", "items", "oldText", "newText":
		return true
	}
	return false
}

func decode(line []byte, v any) bool {
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}

func (h PiHistory) valid(id, cwd string) bool {
	if len(h.Data) > maxHistory || !utf8.Valid(h.Data) || !bytes.HasSuffix(h.Data, []byte("\n")) {
		return false
	}
	lines := bytes.SplitSeq(bytes.TrimSuffix(h.Data, []byte("\n")), []byte("\n"))
	var header struct {
		Type, ID, Cwd, Timestamp string
		Version                  int
	}
	var parent string
	var system bool
	messages := 0
	seen := map[string]bool{}
	for line := range lines {
		if !exactFields(json.NewDecoder(bytes.NewReader(line)), 10, piField) {
			return false
		}
		if header.Type == "" {
			if !decode(line, &header) || header.Type != "session" || header.Version != 3 || header.ID != id || header.Cwd != cwd {
				return false
			}
			if _, err := time.Parse("2006-01-02T15:04:05.000Z", header.Timestamp); err != nil || h.Name != strings.NewReplacer(":", "-", ".", "-").Replace(header.Timestamp)+"_"+id+".jsonl" {
				return false
			}
			continue
		}
		var e struct {
			Type, ID                         string
			Provider, ModelID, ThinkingLevel string
			ParentID, Message                json.RawMessage
			Timestamp                        time.Time
		}
		if !decode(line, &e) || e.ID == "" || seen[e.ID] || e.Timestamp.IsZero() {
			return false
		}
		var ref string
		if parent == "" {
			if string(e.ParentID) != "null" {
				return false
			}
		} else if json.Unmarshal(e.ParentID, &ref) != nil || ref != parent {
			return false
		}
		seen[e.ID] = true
		parent = e.ID
		switch e.Type {
		case "model_change":
			if e.Provider == "" || e.ModelID == "" || e.Message != nil || e.ThinkingLevel != "" {
				return false
			}
			continue
		case "thinking_level_change":
			if e.ThinkingLevel == "" || e.Message != nil || e.Provider != "" || e.ModelID != "" {
				return false
			}
			continue
		case "message":
			if e.Message == nil || e.ThinkingLevel != "" || e.Provider != "" || e.ModelID != "" {
				return false
			}
		default:
			return false
		}
		var body json.RawMessage
		if messages%2 == 0 {
			var m struct {
				Role                          string
				Timestamp                     int64
				Content, Sections, ToolsAdded json.RawMessage
			}
			if !decode(e.Message, &m) || m.Timestamp <= 0 {
				return false
			}
			if m.Role == "system" {
				var sections map[string]string
				if system || messages != 0 || string(m.Content) != `""` || !decode(m.Sections, &sections) ||
					sections["preamble"] == "" || sections["model"] == "" || sections["cwd"] != "<cwd>\n"+cwd+"\n</cwd>" {
					return false
				}
				if m.ToolsAdded != nil {
					// Pi 1.12.0 on Linux records read, bash, edit and write even in a text-only turn.
					// Hash the decoded sections.tools text followed by the raw toolsAdded array from pi -p.
					digest := sha256.Sum256(append([]byte(sections["tools"]), m.ToolsAdded...))
					if hex.EncodeToString(digest[:]) != "7db577e61023e82b1ce7d116285352e6a7ba9fd664a52305ff8b6b620fac8722" {
						return false
					}
				} else if text, ok := sections["tools"]; ok && text != "<tools>\n(none)\n\nAdditional tools may be available.\n</tools>" {
					return false
				}
				for key, text := range sections {
					switch key {
					case "preamble", "cwd", "tools":
					case "model", "docs", "rules", "addendum":
						if !strings.HasPrefix(text, "<"+key+">\n") || !strings.HasSuffix(text, "\n</"+key+">") {
							return false
						}
					default:
						return false
					}
				}
				system = true
				continue
			}
			if m.Role != "user" || m.Sections != nil || m.ToolsAdded != nil {
				return false
			}
			body = m.Content
		} else {
			var m struct {
				Role, API, Provider, Model, StopReason           string
				Timestamp                                        int64
				Content, RawStopReason, ResponseModel            json.RawMessage
				DurationMS                                       *int64
				ResponseID, ThinkingLevel, ProviderThinkingLevel string
				Usage                                            *struct {
					Input, Output                                 *int64
					CacheRead, CacheWrite, TotalTokens, Reasoning int64
					Cost                                          *struct {
						Input, Output, CacheRead, CacheWrite, Total float64
						TotalFromProvider                           json.RawMessage
					}
				}
			}
			if !decode(e.Message, &m) || m.Role != "assistant" || m.Timestamp <= 0 || m.API == "" || m.Model == "" ||
				m.Provider == "" || m.StopReason != "stop" || m.Usage == nil || m.Usage.Input == nil || m.Usage.Output == nil {
				return false
			}
			switch string(m.RawStopReason) {
			case "", `"stop"`, `"end"`, `"end_turn"`, `"stop_sequence"`, `"completed"`, `"STOP"`:
			default:
				return false
			}
			var model string
			if m.ResponseModel != nil && (!decode(m.ResponseModel, &model) || model == "") {
				return false
			}
			if cost := m.Usage.Cost; cost != nil {
				switch string(cost.TotalFromProvider) {
				case "", "true", "false":
				default:
					return false
				}
			}
			body = m.Content
		}
		var blocks []struct{ Type, Text string }
		var content string
		if decode(body, &blocks) && len(blocks) > 0 {
			for _, b := range blocks {
				if b.Type != "text" || b.Text == "" {
					return false
				}
			}
		} else if messages%2 != 0 || !decode(body, &content) || content == "" {
			return false
		}
		messages++
	}
	return messages > 0 && messages%2 == 0
}
