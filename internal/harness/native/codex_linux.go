package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var errCodex = errors.New("unsupported or incomplete codex history")

const (
	codexState      = "state_5.sqlite"
	maxCodexThreads = 1024
	codexTimeout    = 30 * time.Second
)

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
	Paginated               bool              `json:",omitempty"`
	Receipt                 *codexReadReceipt `json:",omitempty"`
}

type codexReadReceipt struct {
	First, Last *string
	Revision    string
}

const threadFields = "created_at,updated_at,source,model_provider,title,sandbox_policy,approval_mode,tokens_used,has_user_event,archived_at,cli_version,first_user_message,agent_nickname,agent_role,model,reasoning_effort,agent_path,created_at_ms,updated_at_ms,thread_source,preview,recency_at,recency_at_ms,name,originator,git_sha,git_branch,memory_mode,is_pinned,daybreak_enabled"

type codexDB struct {
	*sql.Conn
	pool   *sql.DB
	dir    string
	parent *os.File
}

func (db *codexDB) Close() error {
	return errors.Join(db.Conn.Close(), db.pool.Close(), db.parent.Close())
}

// A paginated thread can be marked read, unread from the start, or unread
// from a particular turn. The CLI distinguishes NULL from an empty string.
func (t *codexThread) readReceipt(ctx context.Context, tx *sql.Tx) error {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM main.sqlite_schema WHERE type='table' AND rootpage>0
		 AND name IN ('thread_read_receipts','thread_attachments','session_model_ids'))=3
		AND NOT EXISTS (SELECT 1 FROM thread_attachments WHERE thread_id=?)
		AND NOT EXISTS (SELECT 1 FROM session_model_ids WHERE session_id=?)`, t.ID, t.ID).Scan(&ok)
	if err != nil || !ok {
		return errors.Join(errCodex, err)
	}
	var r codexReadReceipt
	err = tx.QueryRowContext(ctx, `SELECT first_unread_turn,last_published_turn,revision
		FROM thread_read_receipts WHERE thread_id=?`, t.ID).Scan(&r.First, &r.Last, &r.Revision)
	if err == nil {
		t.Receipt = &r
	}
	return err
}

func (c Codex) database(ctx context.Context, profile Profile, restore bool) (*codexDB, error) {
	home := profile.Home
	p, _ := harness.Lookup("codex")
	if !p.ConversationID.MatchString(c.ID) || !path.IsAbs(c.Home) || path.Clean(c.Home) != c.Home || !path.IsAbs(c.Cwd) || path.Clean(c.Cwd) != c.Cwd {
		return nil, errCodex
	}
	dir := ".codex"
	if profile.VM != nil {
		home, dir = profile.VM, "."
	} else if c.VM {
		dir = p.VMState[0].Dir
	}
	if err := checkDir(home, dir, nil); err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(home.FS(), dir)
	if err != nil {
		return nil, err
	}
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
		case codexState:
			main = info.Size() > 0
		case codexState + "-wal":
			wal = true
			walSize = info.Size()
		case codexState + "-shm":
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
	// A root may outlive the path through which it was opened.
	parent, err := home.Open(dir)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: fmt.Sprintf("/proc/self/fd/%d/%s", parent.Fd(), codexState), RawQuery: "mode=" + mode + "&_pragma=trusted_schema(OFF)"}
	pool, err := sql.Open("sqlite", u.String())
	if err != nil {
		_ = parent.Close()
		return nil, err
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		_ = parent.Close()
		_ = pool.Close()
		return nil, err
	}
	db := &codexDB{conn, pool, dir, parent}
	// SQLite applies this limit per connection, before Scan copies a value.
	if _, err = sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_LENGTH, maxHistory); err != nil {
		_ = db.Close()
		return nil, err
	}
	if walSize > 0 {
		var pageSize int64
		if err = db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil || walSize < 32 || (walSize-32)%(24+pageSize) != 0 {
			_ = db.Close()
			return nil, errors.Join(errCodex, err)
		}
	}
	var count int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM main.sqlite_schema
		WHERE type='table' AND rootpage>0 AND name IN ('threads','thread_spawn_edges','thread_dynamic_tools')`).Scan(&count); err != nil || count != 3 {
		_ = db.Close()
		return nil, errors.Join(errCodex, err)
	}
	var ok string
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&ok); err != nil || ok != "ok" {
		_ = db.Close()
		return nil, errors.Join(errCodex, err)
	}
	const columns = "id,rollout_path,cwd,archived,history_mode,attached_thread_parent_id,git_origin_url,thread_section_id,section_position,section_entered_at_ms,project_id,creator_user_id,creator_account_id," + threadFields
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_xinfo('threads')").Scan(&count); err != nil || count != strings.Count(columns, ",")+1 {
		_ = db.Close()
		return nil, errors.Join(errCodex, err)
	}
	if _, err = db.ExecContext(ctx, "SELECT "+columns+" FROM threads LIMIT 0"); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func codexField(field string) bool {
	for _, r := range field {
		if r != '_' && (r < 'a' || r > 'z') {
			return false
		}
	}
	return field != ""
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
	settingsPending := false
	var turn string
	var page codexPage
	fields, depth := codexField, 8
	if t.Paginated {
		fields, depth = codexPageField, 9
	}
	for line := range bytes.SplitSeq(bytes.TrimSuffix(t.Rollout, []byte("\n")), []byte("\n")) {
		var e struct {
			Timestamp time.Time
			Ordinal   *uint64
			Type      string
			Payload   json.RawMessage
			Metadata  *codexMessageMetadata
		}
		if !exactFields(json.NewDecoder(bytes.NewReader(line)), depth, fields) {
			return false
		}
		if !decode(line, &e) || e.Timestamp.IsZero() {
			return false
		}
		if e.Metadata != nil && (!t.Paginated || e.Type != "response_item") {
			return false
		}
		if t.Paginated {
			if e.Ordinal == nil || *e.Ordinal != page.ordinal {
				return false
			}
			page.ordinal++
		}
		if first {
			var m struct {
				ID, Cwd, Originator string
				Git                 *struct {
					Branch string
					Commit string `json:"commit_hash"`
				}
				Timestamp    time.Time
				Provider     string `json:"model_provider"`
				Version      string `json:"cli_version"`
				Source       json.RawMessage
				SessionID    string `json:"session_id"`
				Parent       string `json:"parent_thread_id"`
				History      string `json:"history_mode"`
				Memory       string `json:"memory_mode"`
				ThreadSource string `json:"thread_source"`
				Instructions *struct {
					Text       string
					Provenance *struct{ Type, Model string }
				} `json:"base_instructions"`
				Window *struct {
					ID string `json:"window_id"`
				} `json:"context_window"`
				Roots        []string          `json:"runtime_workspace_roots"`
				Tools        []json.RawMessage `json:"dynamic_tools"`
				Capabilities []json.RawMessage `json:"selected_capability_roots"`
				Scoped       bool              `json:"account_scoped"`
				Attached     bool              `json:"attached_thread"`
			}
			if e.Type != "session_meta" || !decode(e.Payload, &m) || m.ID != t.ID || m.Cwd != c.Cwd || m.Timestamp.IsZero() || m.Version != "0.173.0" || m.Originator == "" {
				return false
			}
			if m.SessionID != "" && m.SessionID != c.ID || m.Parent != "" && m.Parent != t.Parent ||
				m.Attached || len(m.Tools) != 0 || len(m.Capabilities) != 0 ||
				len(m.Roots) > 1 || len(m.Roots) == 1 && m.Roots[0] != c.Cwd {
				return false
			}
			if t.Paginated {
				if m.History != "paginated" || !m.Scoped || m.SessionID != c.ID || m.Window == nil || m.Window.ID == "" {
					return false
				}
			} else if m.History != "" && m.History != "legacy" || m.Scoped || m.Window != nil || m.Instructions != nil && m.Instructions.Provenance != nil {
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
							Depth    int    `json:"depth"`
							Path     string `json:"agent_path"`
							Nickname string `json:"agent_nickname"`
							Role     string `json:"agent_role"`
							Parent   string `json:"parent_thread_id"`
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
		switch e.Type {
		case "world_state":
			if t.Paginated {
				if turn == "" || !validCodexWorld(e.Payload, c.Cwd) {
					return false
				}
				continue
			}
			var world struct {
				Full  *bool
				State map[string]json.RawMessage
			}
			if !decode(e.Payload, &world) || world.Full == nil || world.State == nil || len(world.State) != 0 {
				return false
			}
		case "turn_context":
			if t.Paginated {
				if turn == "" || !validCodexContext(e.Payload, turn, page.root, c.Cwd) {
					return false
				}
				continue
			}
			var context struct {
				Cwd, Model, Effort, Summary string
				Turn                        string          `json:"turn_id"`
				Root                        string          `json:"root_turn_id"`
				Approval                    json.RawMessage `json:"approval_policy"`
				Sandbox                     json.RawMessage `json:"sandbox_policy"`
				Filesystem                  json.RawMessage `json:"file_system_sandbox_policy"`
				Permission                  json.RawMessage `json:"permission_profile"`
				Collaboration               json.RawMessage `json:"collaboration_mode"`
			}
			if !decode(e.Payload, &context) || context.Cwd != c.Cwd || context.Model == "" || context.Turn != "" && context.Turn != turn {
				return false
			}
		case "event_msg":
			var event struct{ Type string }
			if json.Unmarshal(e.Payload, &event) != nil {
				return false
			}
			switch event.Type {
			case "thread_settings_applied":
				if !t.Paginated || !validCodexSettings(e.Payload, t.ID, c.Cwd) {
					return false
				}
				// Resuming a thread can record settings before the next turn starts.
				settingsPending = turn == ""
			case "item_completed":
				if !t.Paginated || turn == "" || !page.completed(e.Payload, t.ID, turn) {
					return false
				}
			case "user_message":
				var msg struct {
					Type, Message string
					Images        []string
					Audio         []string          `json:"local_audio"`
					Local         []string          `json:"local_images"`
					Elements      []json.RawMessage `json:"text_elements"`
				}
				if t.Paginated || !decode(e.Payload, &msg) || msg.Message == "" || len(msg.Images)+len(msg.Local)+len(msg.Elements)+len(msg.Audio) != 0 {
					return false
				}
				user = true
			case "agent_message":
				var msg struct {
					Type, Message, Phase, Delivery string
					Citation                       *json.RawMessage `json:"memory_citation"`
				}
				if t.Paginated || !decode(e.Payload, &msg) || msg.Message == "" || msg.Citation != nil {
					return false
				}
			case "task_started":
				var start struct {
					Type        string
					Turn        string            `json:"turn_id"`
					Root        string            `json:"root_turn_id"`
					Started     *int64            `json:"started_at"`
					Window      *int64            `json:"model_context_window"`
					Mode        string            `json:"collaboration_mode_kind"`
					Attribution *codexAttribution `json:"turn_attribution"`
				}
				if !decode(e.Payload, &start) || turn != "" || start.Turn == "" {
					return false
				}
				if t.Paginated {
					if !page.start(start.Turn, start.Root, start.Attribution) {
						return false
					}
				} else if start.Attribution != nil {
					return false
				}
				turn = start.Turn
				settingsPending = false
			case "task_complete":
				var end struct {
					Type      string
					Turn      string `json:"turn_id"`
					Root      string `json:"root_turn_id"`
					Last      string `json:"last_agent_message"`
					Error     *json.RawMessage
					Started   *int64 `json:"started_at"`
					Completed *int64 `json:"completed_at"`
					Duration  *int64 `json:"duration_ms"`
					First     *int64 `json:"time_to_first_token_ms"`
				}
				if !decode(e.Payload, &end) || turn == "" || turn != end.Turn || end.Error != nil {
					return false
				}
				if t.Paginated {
					if !page.answered || page.reply != end.Last || end.Root != page.root {
						return false
					}
					user = true
				}
				turn = ""
			case "token_count":
				var count struct {
					Type   string
					Info   json.RawMessage
					Limits json.RawMessage `json:"rate_limits"`
				}
				if !decode(e.Payload, &count) {
					return false
				}
			default:
				return false
			}
		case "token_usage_record":
			if !t.Paginated || turn == "" || !validCodexUsage(e.Payload, t.ID, c.ID, turn, page.root) {
				return false
			}
		case "response_item":
			if t.Paginated {
				if turn == "" || !page.message(e.Payload, e.Metadata, turn) {
					return false
				}
				continue
			}
			var item struct {
				Type, Role, ID, Status, Phase string
				Content                       []struct{ Type, Text string }
			}
			if !decode(e.Payload, &item) || item.Type != "message" || len(item.Content) == 0 {
				return false
			}
			for _, block := range item.Content {
				if block.Text == "" || block.Type != "input_text" && block.Type != "output_text" {
					return false
				}
			}
			switch item.Role {
			case "user", "assistant", "developer":
			default:
				return false
			}
		default:
			return false
		}
	}
	return user && turn == "" && !settingsPending && (t.Receipt != nil) == t.Paginated && page.validReceipt(t.Receipt)
}

// Capture reads one tree in a single SQLite snapshot. The caller must stop
// writers to both the rollouts and database before opening the home.
func (c Codex) Capture(home *os.Root) ([]byte, error) {
	return c.capture(Profile{Home: home})
}

func (c Codex) capture(src Profile) ([]byte, error) {
	home := src.Home
	ctx, cancel := context.WithTimeout(context.Background(), codexTimeout)
	defer cancel()
	db, err := c.database(ctx, src, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	tree := []codexThread{{ID: c.ID}}
	seen := map[string]bool{c.ID: true}
	p, _ := harness.Lookup("codex")
	metadata := maxHistory
	total := 0
	for i := 0; i < len(tree); i++ {
		t := &tree[i]
		var file, cwd string
		dst := []any{&file, &cwd, &t.Archived, &t.Paginated}
		t.Fields = make([]any, strings.Count(threadFields, ",")+1)
		for j := range t.Fields {
			dst = append(dst, &t.Fields[j])
		}
		err = tx.QueryRowContext(ctx, `SELECT rollout_path,cwd,archived,history_mode='paginated',`+threadFields+`
			FROM threads WHERE id=? AND history_mode IN ('legacy','paginated')
			AND created_at IS NOT NULL AND updated_at IS NOT NULL AND source IS NOT NULL
			AND model_provider IS NOT NULL AND title IS NOT NULL AND sandbox_policy IS NOT NULL AND approval_mode IS NOT NULL
			AND attached_thread_parent_id IS NULL AND git_origin_url IS NULL
			AND thread_section_id IS NULL AND section_position IS NULL AND section_entered_at_ms IS NULL
			AND project_id IS NULL AND creator_user_id IS NULL AND creator_account_id IS NULL
			AND NOT EXISTS (SELECT 1 FROM thread_dynamic_tools WHERE thread_id=threads.id)`, t.ID).Scan(dst...)
		if err != nil {
			return nil, err
		}
		if t.Paginated {
			if err = t.readReceipt(ctx, tx); err != nil {
				return nil, err
			}
		}
		metadata -= len(file) + len(cwd)
		for _, field := range t.Fields {
			switch v := field.(type) {
			case nil, int64, bool:
			case string:
				metadata -= len(v)
				if !utf8.ValidString(v) {
					return nil, errCodex
				}
			default:
				return nil, errCodex
			}
		}
		if metadata < 0 || cwd != c.Cwd {
			return nil, errCodex
		}
		t.Rel = strings.TrimPrefix(file, c.Home+"/")
		if !fs.ValidPath(t.Rel) || file == t.Rel {
			return nil, errCodex
		}
		if err = checkDir(home, path.Dir(t.Rel), nil); err != nil {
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
		firstChild := len(tree)
		rows, err := tx.QueryContext(ctx, "SELECT parent_thread_id,child_thread_id,status FROM thread_spawn_edges WHERE parent_thread_id=? OR child_thread_id=?", t.ID, t.ID)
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
			metadata -= len(child.ID) + len(child.Parent) + len(child.Status)
			if len(tree) >= maxCodexThreads || metadata < 0 || !p.ConversationID.MatchString(child.ID) || seen[child.ID] || child.Parent != t.ID || child.Status == "" || !utf8.ValidString(child.Status) {
				_ = rows.Close()
				return nil, errCodex
			}
			seen[child.ID] = true
			tree = append(tree, child)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
		slices.SortFunc(tree[firstChild:], func(a, b codexThread) int { return strings.Compare(a.ID, b.ID) })
	}
	return json.Marshal(tree)
}

// Restore requires a fresh, stopped Codex installation initialized with the
// same migrations. Discard the private staging home on any error.
func (c Codex) Restore(home *os.Root, data []byte, digest [32]byte) error {
	return c.restore(Profile{Home: home}, data, digest)
}

func (c Codex) restore(dst Profile, data []byte, digest [32]byte) (err error) {
	home := dst.Home
	if sha256.Sum256(data) != digest {
		return errCodex
	}
	var tree []codexThread
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	d.DisallowUnknownFields()
	if d.Decode(&tree) != nil || len(tree) == 0 || len(tree) > maxCodexThreads || tree[0].ID != c.ID {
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
	ctx, cancel := context.WithTimeout(context.Background(), codexTimeout)
	defer cancel()
	db, err := c.database(ctx, dst, true)
	if err != nil {
		return err
	}
	dirs := restoreDirs{}
	if dst.VM == nil {
		dirs[db.dir] = true
	}
	defer func() {
		err = errors.Join(err, db.Close())
		if err == nil && dst.VM != nil {
			err = restoreDirs{".": true}.sync(dst.VM)
		}
		if err == nil {
			err = dirs.sync(home)
		}
	}()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var count int
	query := "SELECT (SELECT count(*) FROM threads)+(SELECT count(*) FROM thread_spawn_edges)+(SELECT count(*) FROM thread_dynamic_tools)"
	if slices.ContainsFunc(tree, func(t codexThread) bool { return t.Paginated }) {
		query += "+(SELECT count(*) FROM thread_read_receipts)+(SELECT count(*) FROM thread_attachments)+(SELECT count(*) FROM session_model_ids)"
	}
	if err = tx.QueryRowContext(ctx, query).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return errCodex
	}
	p, _ := harness.Lookup("codex")
	for _, dir := range p.Conversations {
		if err = checkDir(home, dir, dirs); err != nil {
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
		mode := "legacy"
		if t.Paginated {
			mode = "paginated"
		}
		args := append([]any{t.ID, path.Join(c.Home, t.Rel), c.Cwd, t.Archived, mode}, t.Fields...)
		if _, err = tx.ExecContext(ctx, "INSERT INTO threads(id,rollout_path,cwd,archived,history_mode,"+threadFields+") VALUES (?"+strings.Repeat(",?", len(args)-1)+")", args...); err != nil {
			return err
		}
		if r := t.Receipt; r != nil {
			if _, err = tx.ExecContext(ctx, "INSERT INTO thread_read_receipts(thread_id,first_unread_turn,revision,last_published_turn) VALUES(?,?,?,?)", t.ID, r.First, r.Revision, r.Last); err != nil {
				return err
			}
		}
		if t.Parent != "" {
			if _, err = tx.ExecContext(ctx, "INSERT INTO thread_spawn_edges(parent_thread_id,child_thread_id,status) VALUES(?,?,?)", t.Parent, t.ID, t.Status); err != nil {
				return err
			}
		}
		if err = checkDir(home, path.Dir(t.Rel), dirs); err != nil {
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
