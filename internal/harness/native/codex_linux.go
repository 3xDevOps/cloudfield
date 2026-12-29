package native

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/harness"
	_ "modernc.org/sqlite"
)

var errCodex = errors.New("unsupported or incomplete codex history")

// Codex binds independently observed launch details to a frozen private home.
// Home is the absolute path inside the agent's mount namespace.
type Codex struct {
	ID, Cwd, Home string
	VM            bool
}

type codexThread struct {
	ID, Rel, Parent, Status string
	Archived                int
	Rollout                 []byte
	Fields                  []any
}

const threadFields = "created_at,updated_at,source,model_provider,title,sandbox_policy,approval_mode,tokens_used,has_user_event,archived_at,cli_version,first_user_message,agent_nickname,agent_role,model,reasoning_effort,agent_path,created_at_ms,updated_at_ms,thread_source,preview,recency_at,recency_at_ms,name,originator"

func (c Codex) database(home *os.Root, restore bool) (*sql.DB, error) {
	p, _ := harness.Lookup("codex")
	if !p.ConversationID.MatchString(c.ID) || !path.IsAbs(c.Home) || path.Clean(c.Home) != c.Home || !path.IsAbs(c.Cwd) || path.Clean(c.Cwd) != c.Cwd {
		return nil, errCodex
	}
	dir := ".codex"
	if c.VM {
		dir = p.VMState[0].Dir
	}
	if err := checkDir(home, dir, false); err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(home.FS(), dir)
	if err != nil {
		return nil, err
	}
	const name = "state_5.sqlite"
	var main, wal, shm bool
	var walSize int64
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "state_") {
			continue
		}
		info, readErr := e.Info()
		if readErr != nil {
			return nil, readErr
		}
		if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return nil, errCodex
		}
		switch e.Name() {
		case name:
			main = info.Size() > 0
		case name + "-wal":
			wal = true
			walSize = info.Size()
		case name + "-shm":
			shm = true
		default:
			return nil, errCodex
		}
	}
	if !main || wal != shm || restore && wal {
		return nil, errCodex
	}
	mode := "ro"
	if restore {
		mode = "rw"
	}
	u := url.URL{Scheme: "file", Path: path.Join(home.Name(), dir, name), RawQuery: "mode=" + mode + "&_pragma=trusted_schema(OFF)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if walSize > 0 {
		var pageSize int64
		if err = db.QueryRow("PRAGMA page_size").Scan(&pageSize); err != nil || walSize < 32 || (walSize-32)%(24+pageSize) != 0 {
			_ = db.Close()
			return nil, errors.Join(errCodex, err)
		}
	}
	var ok string
	if err = db.QueryRow("PRAGMA integrity_check").Scan(&ok); err != nil || ok != "ok" {
		_ = db.Close()
		return nil, errors.Join(errCodex, err)
	}
	return db, nil
}

func (t codexThread) valid(c Codex) bool {
	p, _ := harness.Lookup("codex")
	if !p.ConversationID.MatchString(t.ID) || len(t.Rollout) > maxHistory || !utf8.Valid(t.Rollout) || !bytes.HasSuffix(t.Rollout, []byte("\n")) {
		return false
	}
	stamp, ok := strings.CutSuffix(strings.TrimPrefix(path.Base(t.Rel), "rollout-"), "-"+t.ID+".jsonl")
	if !ok {
		return false
	}
	if _, err := time.Parse("2006-01-02T15-04-05", stamp); err != nil {
		return false
	}
	dir := p.Conversations[1]
	if t.Archived == 0 {
		dir = path.Join(p.Conversations[0], strings.ReplaceAll(stamp[:10], "-", "/"))
	} else if t.Archived != 1 {
		return false
	}
	if t.Rel != path.Join(dir, "rollout-"+stamp+"-"+t.ID+".jsonl") {
		return false
	}
	first := true
	user := false
	for line := range bytes.SplitSeq(bytes.TrimSuffix(t.Rollout, []byte("\n")), []byte("\n")) {
		var e struct {
			Timestamp time.Time
			Type      string
			Payload   json.RawMessage
		}
		if !decode(line, &e) || e.Timestamp.IsZero() {
			return false
		}
		if first {
			var m struct {
				ID, Cwd, Originator string
				Timestamp           time.Time
				Provider            string `json:"model_provider"`
				Version             string `json:"cli_version"`
				Source              json.RawMessage
			}
			if e.Type != "session_meta" || !decode(e.Payload, &m) || m.ID != t.ID || m.Cwd != c.Cwd || m.Timestamp.IsZero() || m.Version != "0.173.0" || m.Originator == "" {
				return false
			}
			if t.Parent == "" {
				if string(m.Source) != `"cli"` && string(m.Source) != `"vscode"` && string(m.Source) != `"exec"` {
					return false
				}
			} else {
				var s struct {
					Agent struct {
						Spawn struct {
							Depth  int    `json:"depth"`
							Parent string `json:"parent_thread_id"`
						} `json:"thread_spawn"`
					} `json:"subagent"`
				}
				if !decode(m.Source, &s) || s.Agent.Spawn.Parent != t.Parent {
					return false
				}
			}
			first = false
			continue
		}
		var event struct {
			Type, Message, Cwd, Model, Role string
			Images                          []string
			Content                         []struct{ Type, Text string }
		}
		if !decode(e.Payload, &event) {
			return false
		}
		switch e.Type {
		case "turn_context":
			if event.Cwd != c.Cwd || event.Model == "" {
				return false
			}
		case "event_msg":
			switch event.Type {
			case "user_message", "agent_message":
				if event.Message == "" || len(event.Images) != 0 {
					return false
				}
				user = user || event.Type == "user_message"
			case "task_started", "task_complete", "token_count":
			default:
				return false
			}
		case "response_item":
			if event.Type != "message" || len(event.Content) == 0 {
				return false
			}
			for _, block := range event.Content {
				if block.Text == "" || (block.Type != "input_text" && block.Type != "output_text") {
					return false
				}
			}
			switch event.Role {
			case "user", "assistant", "developer":
			default:
				return false
			}
		default:
			return false
		}
	}
	return user
}

// Capture reads one tree in a single SQLite snapshot. The caller must stop
// writers to both the rollouts and database before opening the home.
func (c Codex) Capture(home *os.Root) ([]byte, error) {
	db, err := c.database(home, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	tree := []codexThread{{ID: c.ID}}
	seen := map[string]bool{c.ID: true}
	total := 0
	for i := 0; i < len(tree); i++ {
		t := &tree[i]
		var file, cwd string
		dst := []any{&file, &cwd, &t.Archived}
		t.Fields = make([]any, strings.Count(threadFields, ",")+1)
		for j := range t.Fields {
			dst = append(dst, &t.Fields[j])
		}
		err = tx.QueryRow("SELECT rollout_path,cwd,archived,"+threadFields+" FROM threads WHERE id=? AND history_mode='legacy' AND attached_thread_parent_id IS NULL AND NOT EXISTS (SELECT 1 FROM thread_dynamic_tools WHERE thread_id=threads.id)", t.ID).Scan(dst...)
		if err != nil {
			return nil, err
		}
		if cwd != c.Cwd {
			return nil, errCodex
		}
		t.Rel = strings.TrimPrefix(file, c.Home+"/")
		if !fs.ValidPath(t.Rel) || file == t.Rel {
			return nil, errCodex
		}
		if err = checkDir(home, path.Dir(t.Rel), false); err != nil {
			return nil, err
		}
		info, err := home.Lstat(t.Rel)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 || info.Size() > int64(maxHistory-total) {
			return nil, errCodex
		}
		t.Rollout, err = home.ReadFile(t.Rel)
		if err != nil {
			return nil, err
		}
		if !t.valid(c) {
			return nil, errCodex
		}
		total += len(t.Rollout)
		rows, err := tx.Query("SELECT parent_thread_id,child_thread_id,status FROM thread_spawn_edges WHERE parent_thread_id=? OR child_thread_id=? ORDER BY child_thread_id", t.ID, t.ID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var child codexThread
			if err = rows.Scan(&child.Parent, &child.ID, &child.Status); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if child.ID == t.ID && child.Parent == t.Parent && t.Parent != "" {
				continue
			}
			if seen[child.ID] || child.Parent != t.ID || child.Status == "" {
				_ = rows.Close()
				return nil, errCodex
			}
			seen[child.ID] = true
			tree = append(tree, child)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	return json.Marshal(tree)
}

// Restore requires a fresh, stopped Codex installation initialized with the
// same migrations. Discard the private staging home on any error.
func (c Codex) Restore(home *os.Root, data []byte, digest [32]byte) error {
	if sha256.Sum256(data) != digest {
		return errCodex
	}
	var tree []codexThread
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	d.DisallowUnknownFields()
	if d.Decode(&tree) != nil || len(tree) == 0 || tree[0].ID != c.ID {
		return errCodex
	}
	canonical, err := json.Marshal(tree)
	if err != nil || !bytes.Equal(data, canonical) {
		return errCodex
	}
	seen := map[string]bool{}
	for i, t := range tree {
		if !t.valid(c) || seen[t.ID] || i == 0 && t.Parent != "" || i > 0 && (!seen[t.Parent] || t.Status == "") || len(t.Fields) != strings.Count(threadFields, ",")+1 {
			return errCodex
		}
		seen[t.ID] = true
	}
	db, err := c.database(home, true)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var count int
	if err = tx.QueryRow("SELECT (SELECT count(*) FROM threads)+(SELECT count(*) FROM thread_spawn_edges)").Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return errCodex
	}
	p, _ := harness.Lookup("codex")
	for _, dir := range p.Conversations {
		if err = checkDir(home, dir, true); err != nil {
			return err
		}
		entries, readErr := fs.ReadDir(home.FS(), dir)
		if readErr != nil {
			return readErr
		}
		if len(entries) != 0 {
			return errCodex
		}
	}
	for _, t := range tree {
		args := append([]any{t.ID, path.Join(c.Home, t.Rel), c.Cwd, t.Archived}, t.Fields...)
		if _, err = tx.Exec("INSERT INTO threads(id,rollout_path,cwd,archived,"+threadFields+") VALUES (?"+strings.Repeat(",?", len(args)-1)+")", args...); err != nil {
			return err
		}
		if t.Parent != "" {
			if _, err = tx.Exec("INSERT INTO thread_spawn_edges(parent_thread_id,child_thread_id,status) VALUES(?,?,?)", t.Parent, t.ID, t.Status); err != nil {
				return err
			}
		}
		if err = checkDir(home, path.Dir(t.Rel), true); err != nil {
			return err
		}
		f, err := home.OpenFile(t.Rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(t.Rollout)
		if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
			return err
		}
	}
	return tx.Commit()
}
