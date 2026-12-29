// Package native handles local state in frozen, private agent homes.
package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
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

func checkDir(home *os.Root, dir string, create bool) error {
	var prefix string
	for part := range strings.SplitSeq(dir, "/") {
		prefix = path.Join(prefix, part)
		if create {
			if err := home.Mkdir(prefix, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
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

// CapturePi requires a quiescent home and an independently recorded native ID.
func CapturePi(home *os.Root, id, cwd string) (PiHistory, error) {
	dir, err := piDir(id, cwd)
	if err != nil {
		return PiHistory{}, err
	}
	if err = checkDir(home, dir, false); err != nil {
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
	if err = checkDir(home, dir, true); err != nil {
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
	return nil
}

// encoding/json accepts duplicate fields and folds case. Pi reads exact names.
func exactFields(d *json.Decoder, depth int) bool {
	if depth > 8 {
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
			switch field {
			case "type", "id", "cwd", "timestamp", "version", "parentId", "message", "role", "content", "api", "provider", "model", "stopReason", "usage", "input", "output", "cacheRead", "cacheWrite", "totalTokens", "cost", "total", "text":
			default:
				return false
			}
			seen[field] = true
		}
		if !exactFields(d, depth+1) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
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
	seen := map[string]bool{}
	for line := range lines {
		if !exactFields(json.NewDecoder(bytes.NewReader(line)), 0) {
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
			Type, ID  string
			ParentID  json.RawMessage
			Timestamp time.Time
			Message   struct {
				Role                             string
				Content                          json.RawMessage
				Timestamp                        int64
				API, Provider, Model, StopReason string
				Usage                            *struct {
					Input, Output                      *int64
					CacheRead, CacheWrite, TotalTokens int64
					Cost                               *struct{ Input, Output, CacheRead, CacheWrite, Total float64 }
				}
			}
		}
		if !decode(line, &e) || e.Type != "message" || e.ID == "" || seen[e.ID] || e.Timestamp.IsZero() || e.Message.Timestamp <= 0 {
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
		m := e.Message
		if len(seen)%2 == 0 && m.Role != "user" || len(seen)%2 == 1 && m.Role != "assistant" {
			return false
		}
		if m.Role == "assistant" && (m.API == "" || m.Model == "" || m.Provider == "" || m.StopReason != "stop" || m.Usage == nil || m.Usage.Input == nil || m.Usage.Output == nil) {
			return false
		}
		var blocks []struct{ Type, Text string }
		var content string
		if decode(m.Content, &blocks) && len(blocks) > 0 {
			for _, b := range blocks {
				if b.Type != "text" || b.Text == "" {
					return false
				}
			}
		} else if m.Role != "user" || !decode(m.Content, &content) || content == "" {
			return false
		}
		seen[e.ID] = true
		parent = e.ID
	}
	return parent != "" && len(seen)%2 == 0
}
