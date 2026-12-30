package native

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"testing"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func codexFixture(t *testing.T, dir string) (*os.Root, *sql.DB) {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if err = root.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path.Join(root.Name(), dir, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`CREATE TABLE threads(id TEXT PRIMARY KEY, rollout_path TEXT NOT NULL,cwd TEXT NOT NULL, archived INTEGER, created_at INTEGER,updated_at INTEGER,source TEXT,model_provider TEXT,title TEXT,sandbox_policy TEXT,approval_mode TEXT,tokens_used INTEGER,has_user_event INTEGER,archived_at INTEGER,cli_version TEXT,first_user_message TEXT,agent_nickname TEXT,agent_role TEXT,model TEXT,reasoning_effort TEXT,agent_path TEXT,created_at_ms INTEGER,updated_at_ms INTEGER,thread_source TEXT,preview TEXT,recency_at INTEGER,recency_at_ms INTEGER,name TEXT,originator TEXT,history_mode TEXT DEFAULT 'legacy',attached_thread_parent_id TEXT,
 git_sha TEXT,git_branch TEXT,git_origin_url TEXT,memory_mode TEXT NOT NULL DEFAULT 'enabled',is_pinned INTEGER NOT NULL DEFAULT 0,
 thread_section_id TEXT,section_position INTEGER,section_entered_at_ms INTEGER,project_id TEXT,daybreak_enabled BOOLEAN,creator_user_id TEXT,creator_account_id TEXT);
 CREATE TABLE thread_spawn_edges(parent_thread_id TEXT, child_thread_id TEXT PRIMARY KEY,status TEXT);
 CREATE TABLE thread_dynamic_tools(thread_id TEXT);
 CREATE TABLE thread_read_receipts(thread_id TEXT PRIMARY KEY,first_unread_turn TEXT,revision TEXT NOT NULL,last_published_turn TEXT);
 CREATE TABLE thread_attachments(thread_id TEXT);
 CREATE TABLE session_model_ids(session_id TEXT);
 PRAGMA journal_mode=WAL;`)
	if err != nil {
		t.Fatal(err)
	}
	return root, db
}

func TestCodexDatabase(t *testing.T) {
	c := Codex{id, "/tmp", "/home/member", false}
	src, initDB := codexFixture(t, ".codex")
	if err := initDB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := c.database(t.Context(), Profile{Home: src}, false)
	if err != nil {
		t.Fatal(err)
	}
	limit, err := sqlite.Limit(db.Conn, sqlite3.SQLITE_LIMIT_LENGTH, -1)
	if err = errors.Join(err, db.Close()); err != nil || limit != maxHistory {
		t.Fatalf("database length limit %d: %v", limit, err)
	}
	for _, name := range []string{"threads", "thread_spawn_edges", "thread_dynamic_tools"} {
		t.Run(name, func(t *testing.T) {
			root, fixture := codexFixture(t, ".codex")
			if _, err := fixture.Exec("ALTER TABLE " + name + " RENAME TO original; CREATE VIEW " + name + " AS SELECT * FROM original"); err != nil {
				t.Fatal(err)
			}
			if err := fixture.Close(); err != nil {
				t.Fatal(err)
			}
			for _, restore := range []bool{false, true} {
				if opened, err := c.database(t.Context(), Profile{Home: root}, restore); err == nil {
					_ = opened.Close()
					t.Fatalf("accepted a view for %s", name)
				}
			}
		})
	}
}

func TestCodexHistory(t *testing.T) {
	for _, dir := range []string{".codex", ".codex/vm-sqlite"} {
		t.Run(dir, func(t *testing.T) {
			const parent = "00000000-0000-4000-8000-000000000001"
			const child = "00000000-0000-4000-8000-000000000002"
			c := Codex{parent, "/tmp", "/home/member", dir != ".codex"}
			src, db := codexFixture(t, dir)
			var rel string
			for i, id := range []string{parent, child} {
				d, source := ".codex/sessions/2026/01/02", `"vscode"`
				if i == 1 {
					d = ".codex/archived_sessions"
					source = fmt.Sprintf(`{"subagent":{"thread_spawn":{"parent_thread_id":%q,"depth":1,"agent_nickname":null,"agent_role":null,"agent_path":null}}}`, parent)
				}
				if err := src.MkdirAll(d, 0700); err != nil {
					t.Fatal(err)
				}
				rel = path.Join(d, "rollout-2026-01-02T03-04-05-"+id+".jsonl")
				data := fmt.Sprintf(`{"timestamp":"2026-01-02T03:04:05.000Z","type":"session_meta","payload":{"id":%q,"timestamp":"2026-01-02T03:04:05.000Z","cwd":"/tmp","originator":"test","cli_version":"0.173.0","source":%s,"model_provider":"openai"}}
{"timestamp":"2026-01-02T03:04:06.000Z","type":"event_msg","payload":{"type":"user_message","message":"saved task","images":[]}}
`, id, source)
				if i == 0 {
					for _, bad := range []string{
						strings.Replace(data, `"id":`, `"id":"`+child+`","ID":`, 1),
						strings.Replace(data, `"id":`, `"id":"`+child+`","id":`, 1),
						strings.Replace(data, "0.173.0", "unknown", 1), strings.Replace(data, "user_message", "unknown", 1)} {
						if (codexThread{ID: id, Rel: rel, Rollout: []byte(bad)}).valid(c) {
							t.Error("accepted unknown rollout")
						}
					}
				}
				if err := src.WriteFile(rel, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(`INSERT INTO threads(id,rollout_path,cwd,archived,created_at_ms,title,
					created_at,updated_at,source,model_provider,sandbox_policy,approval_mode)
					VALUES(?,?,?,?,?,?,1767323045,1767323046,'vscode','local','{}','on-request')`,
					id, path.Join(c.Home, rel), c.Cwd, i, 1767323045000, "saved task"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Exec("INSERT INTO thread_spawn_edges VALUES(?,?,'closed')", parent, child); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO threads(id,rollout_path,cwd,title) VALUES('other','unused','/tmp','unrelated')"); err != nil {
				t.Fatal(err)
			}
			if info, err := src.Stat(dir + "/state_5.sqlite-wal"); err != nil || info.Size() == 0 {
				t.Fatal("missing WAL")
			}
			if _, err := db.Exec("UPDATE threads SET memory_mode='disabled',is_pinned=1 WHERE id=?", parent); err != nil {
				t.Fatal(err)
			}
			scope := Scope{Run: "run", Team: "team", Worker: "worker", ControllerRevision: 1, Attempt: 1, Generation: 1, Image: [32]byte{1}, Mode: "acp", ACPHistory: [32]byte{2}, Adapter: "codex", Schema: 5, NativeID: c.ID, CWD: c.Cwd, CodexHome: c.Home, CodexVM: c.VM}
			frozen, pin := checkFrozen(t, src, scope)
			data, err := c.Capture(src)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(data, []byte("unrelated")) {
				t.Fatal("unrelated row")
			}
			if _, err = db.Exec("UPDATE threads SET title=CAST(title AS BLOB) WHERE id=?", child); err != nil {
				t.Fatal(err)
			}
			if _, err = c.Capture(src); err == nil {
				t.Error("unsupported column type")
			}
			if _, err = db.Exec("UPDATE threads SET title=CAST(title AS TEXT) WHERE id=?", child); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec("UPDATE threads SET project_id='project' WHERE id=?", child); err != nil {
				t.Fatal(err)
			}
			if _, err = c.Capture(src); err == nil {
				t.Error("unsupported project reference")
			}
			if _, err = db.Exec("UPDATE threads SET project_id=NULL WHERE id=?", child); err != nil {
				t.Fatal(err)
			}
			wrongCwd := c
			wrongCwd.Cwd = "/elsewhere"
			if _, err = wrongCwd.Capture(src); err == nil {
				t.Fatal("accepted wrong working directory")
			}
			if _, err = db.Exec("UPDATE threads SET rollout_path='unbound' WHERE id=?", child); err != nil {
				t.Fatal(err)
			}
			if _, err = c.Capture(src); err == nil {
				t.Fatal("accepted missing child")
			}
			if _, err = db.Exec("UPDATE threads SET rollout_path=? WHERE id=?", path.Join(c.Home, rel), child); err != nil {
				t.Fatal(err)
			}
			if err = src.WriteFile(rel, []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err = c.Capture(src); err == nil {
				t.Fatal("accepted partial rollout")
			}
			_ = db.Close()
			_ = src.Close()
			if err = os.RemoveAll(src.Name()); err != nil {
				t.Fatal(err)
			}
			target, initDB := codexFixture(t, dir)
			_ = initDB.Close()
			if err = frozen.Restore(target, scope, pin); err != nil {
				t.Fatal(err)
			}
			if got, readErr := c.Capture(target); readErr != nil || !bytes.Equal(got, data) {
				t.Fatal("codex recapture", readErr)
			}
			dst, fresh := codexFixture(t, dir)
			_ = fresh.Close()
			digest := sha256.Sum256(data)
			c.Home = "/home/restored"
			wrong := c
			wrong.ID = child
			if wrong.Restore(dst, data, digest) == nil || c.Restore(dst, data[:len(data)-1], digest) == nil {
				t.Fatal("accepted wrong binding or incomplete bytes")
			}
			side := dir + "/state_5.sqlite-shm"
			if err = dst.WriteFile(side, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if c.Restore(dst, data, digest) == nil {
				t.Fatal("accepted orphan sidecar")
			}
			if err = dst.Remove(side); err != nil {
				t.Fatal(err)
			}
			wal := dir + "/state_5.sqlite-wal"
			if err = dst.WriteFile(wal, []byte("partial"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err = c.Capture(dst); err == nil {
				t.Fatal("accepted orphan WAL")
			}
			if err = dst.Remove(wal); err != nil {
				t.Fatal(err)
			}
			if err = c.Restore(dst, data, digest); err != nil {
				t.Fatal(err)
			}
			var mode string
			var pinned int
			reopened, openErr := c.database(t.Context(), Profile{Home: dst}, false)
			if openErr != nil {
				t.Fatal(openErr)
			}
			err = reopened.QueryRowContext(t.Context(), "SELECT memory_mode,is_pinned FROM threads WHERE id=?", parent).Scan(&mode, &pinned)
			_ = reopened.Close()
			if err != nil || mode != "disabled" || pinned != 1 {
				t.Fatalf("thread settings %q %d: %v", mode, pinned, err)
			}
			again, err := c.Capture(dst)
			if err != nil || !bytes.Equal(data, again) || !bytes.Contains(again, []byte(child)) {
				t.Fatalf("round trip failed: %v", err)
			}
		})
	}
}

func TestCodexExchange(t *testing.T) {
	const root = "00000000-0000-4000-8000-000000000001"
	c := Codex{root, "/workspace", "/home/member", false}
	data := `{"timestamp":"2026-01-02T03:04:05Z","ordinal":0,"type":"session_meta","payload":{"session_id":"` + root + `","id":"` + root + `","timestamp":"2026-01-02T03:04:05Z","cwd":"/workspace","originator":"test","cli_version":"0.173.0","source":"cli","history_mode":"legacy","git":{"branch":"main"},"base_instructions":{"text":"Answer briefly."}}}
{"timestamp":"2026-01-02T03:04:06Z","type":"event_msg","payload":{"type":"task_started","turn_id":"turn","started_at":1,"collaboration_mode_kind":"default"}}
{"timestamp":"2026-01-02T03:04:07Z","type":"turn_context","payload":{"turn_id":"turn","model":"local","cwd":"/workspace","approval_policy":"on-request","sandbox_policy":{"type":"read-only"},"permission_profile":{},"effort":"low","summary":"auto"}}
{"timestamp":"2026-01-02T03:04:07Z","type":"world_state","payload":{"full":true,"state":{}}}
{"timestamp":"2026-01-02T03:04:08Z","type":"event_msg","payload":{"type":"user_message","message":"hello","local_images":[],"text_elements":[],"local_audio":[]}}
{"timestamp":"2026-01-02T03:04:09Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}}
{"timestamp":"2026-01-02T03:04:10Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"hello back"}]}}
{"timestamp":"2026-01-02T03:04:11Z","type":"event_msg","payload":{"type":"agent_message","message":"hello back","phase":"final_answer","memory_citation":null}}
{"timestamp":"2026-01-02T03:04:12Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":null}}
{"timestamp":"2026-01-02T03:04:13Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"turn","last_agent_message":"hello back","started_at":1,"completed_at":2,"duration_ms":1000}}
`
	th := codexThread{ID: root, Rel: ".codex/sessions/2026/01/02/rollout-2026-01-02T03-04-05-" + root + ".jsonl", Rollout: []byte(data)}
	if !th.valid(c) {
		t.Fatal("text exchange")
	}
	for _, bad := range []string{
		strings.Replace(data, `"local_audio":[]`, `"local_audio":["voice"]`, 1),
		strings.Replace(data, `"memory_citation":null`, `"memory_citation":{}`, 1),
		strings.Replace(data, `"state":{}`, `"state":{"unknown":true}`, 1),
		strings.Replace(data, root, "other", 1), strings.Replace(data, "legacy", "other", 1), strings.Replace(data, `"local_images":[]`, `"local_images":["image"]`, 1), strings.Replace(data, `"task_complete","turn_id":"turn"`, `"task_complete","turn_id":"other"`, 1), data[:strings.LastIndex(data, "\n{")+1]} {
		th.Rollout = []byte(bad)
		if th.valid(c) {
			t.Fatal("unsupported exchange")
		}
	}
}

func TestCodexPaginatedConversation(t *testing.T) {
	const thread = "00000000-0000-4000-8000-000000000001"
	const turn = "00000000-0000-4000-8000-000000000002"
	const rev = "00000000-0000-4000-8000-000000000003"
	const dir = ".codex/sessions/2026/01/02"
	const rel = dir + "/rollout-2026-01-02T03-04-05-" + thread + ".jsonl"
	const stamp = "2026-01-02T03:04:05Z"
	c := Codex{thread, "/workspace", "/home/member", false}
	var log strings.Builder
	for i, row := range []string{
		`"type":"session_meta","payload":{"session_id":"THREAD","id":"THREAD","timestamp":"STAMP","cwd":"/workspace","runtime_workspace_roots":["/workspace"],"account_scoped":true,"originator":"test","cli_version":"0.173.0","source":"vscode","history_mode":"paginated","context_window":{"window_id":"window"},"base_instructions":{"text":"Brief","provenance":{"type":"model","model":"local"}}}`,
		`"type":"event_msg","payload":{"type":"task_started","turn_id":"TURN","root_turn_id":"TURN","turn_attribution":{"turn_id":"TURN","root_turn_id":"TURN"}}`,
		`"type":"world_state","payload":{"full":true,"state":{"environments":{"environments":{"local":{"cwd":"/workspace"}}},"skills":{"includeInstructions":false}}}`,
		`"type":"turn_context","payload":{"turn_id":"TURN","root_turn_id":"TURN","model":"local","cwd":"/workspace","realtime_active":false}`,
		`"type":"event_msg","payload":{"type":"thread_settings_applied","thread_id":"THREAD","thread_settings":{"model":"local","cwd":"/workspace","runtime_workspace_roots":["/workspace"]}}`,
		`"type":"response_item","metadata":{"history_sequence":1,"user_input_order":0,"retained_source":{"id":{"message_id":"q","turn_id":"TURN","role":"user"},"complete":true}},"payload":{"type":"message","id":"q","role":"user","content":[{"type":"input_text","text":"hello"}],"internal_chat_message_metadata_passthrough":{"turn_id":"TURN","content_item_kinds":["user.text"]}}`,
		`"type":"event_msg","payload":{"type":"item_completed","thread_id":"THREAD","turn_id":"TURN","item":{"type":"UserMessage","id":"question","content":[{"type":"text","text":"hello","text_elements":[]}]}}`,
		`"type":"event_msg","payload":{"type":"item_completed","thread_id":"THREAD","turn_id":"TURN","item":{"type":"AgentMessage","id":"a","content":[{"type":"Text","text":"hi"}]}}`,
		`"type":"response_item","metadata":{"history_sequence":2,"user_input_order":1,"retained_source":{"id":{"message_id":"a","turn_id":"TURN","role":"assistant"},"complete":true}},"payload":{"type":"message","id":"a","role":"assistant","status":"completed","content":[{"type":"output_text","text":"hi","annotations":[]}],"internal_chat_message_metadata_passthrough":{"turn_id":"TURN","content_item_kinds":["unknown"]}}`,
		`"type":"token_usage_record","payload":{"thread_id":"THREAD","turn_id":"TURN","session_id":"THREAD","root_turn_id":"TURN","usage":{"total_tokens":2}}`,
		`"type":"event_msg","payload":{"type":"task_complete","turn_id":"TURN","root_turn_id":"TURN","last_agent_message":"hi"}`,
	} {
		fmt.Fprintf(&log, `{"ordinal":%d,"timestamp":"%s",%s}`+"\n", i, stamp, row)
	}
	original := strings.NewReplacer("THREAD", thread, "TURN", turn, "STAMP", stamp).Replace(log.String())
	src, db := codexFixture(t, ".codex")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(src.MkdirAll(dir, 0700))
	must(src.WriteFile(rel, []byte(original), 0600))
	_, err := db.Exec(`INSERT INTO threads(id,rollout_path,cwd,archived,created_at,updated_at,source,model_provider,title,sandbox_policy,approval_mode,history_mode)
 VALUES(?,?,?,0,1767323045,1767323046,'vscode','local','hello','{}','on-request','paginated')`, thread, path.Join(c.Home, rel), c.Cwd)
	must(err)
	_, err = db.Exec("INSERT INTO thread_read_receipts VALUES(?,?,?,?),(?,?,?,?)", thread, turn, rev, turn, "unused", nil, "unrelated", nil)
	must(err)
	data, err := c.Capture(src)
	must(err)
	if bytes.Contains(data, []byte("unrelated")) {
		t.Fatal("unexpected receipt")
	}
	for _, change := range []string{
		"UPDATE threads SET history_mode='legacy'",
		"UPDATE threads SET creator_user_id='user'",
		"UPDATE threads SET creator_account_id='account'",
		"UPDATE threads SET created_at=NULL",
		"UPDATE thread_read_receipts SET first_unread_turn='other'",
		"INSERT INTO thread_attachments SELECT id FROM threads",
		"INSERT INTO session_model_ids SELECT id FROM threads",
	} {
		_, err = db.Exec(change)
		must(err)
		if _, err = c.Capture(src); err == nil {
			t.Fatal("accepted inconsistent database", change)
		}
		_, err = db.Exec("UPDATE threads SET history_mode='paginated', creator_user_id=NULL, creator_account_id=NULL, created_at=1767323045; DELETE FROM session_model_ids; DELETE FROM thread_attachments")
		must(err)
		_, err = db.Exec("UPDATE thread_read_receipts SET first_unread_turn=? WHERE thread_id=?", turn, thread)
		must(err)
	}
	event := codexThread{ID: thread, Rel: rel, Paginated: true, Receipt: &codexReadReceipt{Revision: rev}, Rollout: []byte(original)}
	if !event.valid(c) {
		t.Fatal("expected a completed exchange")
	}

	t.Run("thread settings on resume", func(t *testing.T) {
		resumed := event
		lines := strings.Split(strings.TrimSuffix(original, "\n"), "\n")
		preferences := strings.Replace(lines[4], `"model":"local"`, `"model":"local","service_tier":"default","reasoning_effort":"medium","reasoning_summary":"none"`, 1)
		var history strings.Builder
		history.WriteString(original)
		next := len(lines)
		add := func(row string) {
			_, rest, ok := strings.Cut(row, ",")
			if !ok {
				t.Fatal("invalid thread row")
			}
			fmt.Fprintf(&history, `{"ordinal":%d,%s`+"\n", next, rest)
			next++
		}
		add(strings.Replace(preferences, `"reasoning_effort":"medium",`, "", 1))
		resumed.Rollout = []byte(history.String())
		if resumed.valid(c) {
			t.Fatal("accepted pending settings without a new turn")
		}
		add(preferences)
		second := strings.NewReplacer(turn, "00000000-0000-4000-8000-000000000004",
			`"history_sequence":1`, `"history_sequence":3`, `"history_sequence":2`, `"history_sequence":4`)
		for _, row := range lines[1:] {
			add(second.Replace(row))
		}
		resumed.Rollout = []byte(history.String())
		if !resumed.valid(c) {
			t.Fatal("expected settings before the second turn")
		}
		tail := history.String()[len(original):]
		for _, change := range [][2]string{
			{`"thread_id":"` + thread + `"`, `"thread_id":"other"`},
			{`"runtime_workspace_roots":["/workspace"]`, `"runtime_workspace_roots":["/elsewhere"]`},
			{`"reasoning_summary":"none"`, `"reasoning_summary":"unknown"`},
			{`"service_tier":"default"`, `"service_tier":"other"`},
		} {
			changed := strings.Replace(tail, change[0], change[1], 1)
			resumed.Rollout = []byte(original + changed)
			if changed == tail || resumed.valid(c) {
				t.Fatal("unexpected settings", change[0])
			}
		}
	})
	for _, pair := range [][2]string{
		{`"account_scoped":true`, `"account_scoped":false`},
		{`"ordinal":5`, `"ordinal":7`},
		{`"complete":true`, `"complete":false`},
		{`"UserMessage"`, `"Other"`},
		{`"thread_id":"` + thread + `"`, `"thread_id":"other"`},
		{`"text":"hi"`, `"text":"different"`},
		{`"local":{"cwd":"/workspace"}`, `"local":{"cwd":"/elsewhere"}`},
		{`"history_sequence":2`, `"history_sequence":4`},
	} {
		changed := strings.Replace(original, pair[0], pair[1], 1)
		event.Rollout = []byte(changed)
		if changed == original || event.valid(c) {
			t.Fatal("unexpected record", pair[0])
		}
	}
	settings := strings.Replace(original, `"thread_settings":{`, `"thread_settings":{"service_tier":"default","reasoning_effort":"medium","reasoning_summary":"auto",`, 1)
	must(src.WriteFile(rel, []byte(settings), 0600))
	data, err = c.Capture(src)
	must(err)
	if _, err = db.Exec("DELETE FROM thread_read_receipts"); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Capture(src); err == nil {
		t.Fatal("expected the read state")
	}
	must(db.Close())
	must(src.Close())
	must(os.RemoveAll(src.Name()))
	occupied, other := codexFixture(t, ".codex")
	_, err = other.Exec("INSERT INTO thread_read_receipts(thread_id,revision) VALUES('other','earlier')")
	must(err)
	must(other.Close())
	if c.Restore(occupied, data, sha256.Sum256(data)) == nil {
		t.Fatal("expected an empty destination")
	}
	dest, init := codexFixture(t, ".codex")
	must(init.Close())
	must(c.Restore(dest, data, sha256.Sum256(data)))
	content, err := dest.ReadFile(rel)
	must(err)
	if string(content) != settings || settings == original {
		t.Fatal("expected the exact thread settings")
	}
	got, err := c.Capture(dest)
	must(err)
	if !bytes.Equal(data, got) {
		t.Fatal("thread or read state changed")
	}
}
