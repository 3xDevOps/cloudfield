package native

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path"
	"strings"
	"testing"
)

func codexFixture(t *testing.T, dir string) (*os.Root, *sql.DB) {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if err = checkDir(root, dir, true); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path.Join(root.Name(), dir, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`CREATE TABLE threads(id TEXT PRIMARY KEY, rollout_path TEXT NOT NULL,cwd TEXT NOT NULL, archived INTEGER, created_at INTEGER,updated_at INTEGER,source TEXT,model_provider TEXT,title TEXT,sandbox_policy TEXT,approval_mode TEXT,tokens_used INTEGER,has_user_event INTEGER,archived_at INTEGER,cli_version TEXT,first_user_message TEXT,agent_nickname TEXT,agent_role TEXT,model TEXT,reasoning_effort TEXT,agent_path TEXT,created_at_ms INTEGER,updated_at_ms INTEGER,thread_source TEXT,preview TEXT,recency_at INTEGER,recency_at_ms INTEGER,name TEXT,originator TEXT,history_mode TEXT DEFAULT 'legacy',attached_thread_parent_id TEXT);
 CREATE TABLE thread_spawn_edges(parent_thread_id TEXT, child_thread_id TEXT PRIMARY KEY,status TEXT);
 CREATE TABLE thread_dynamic_tools(thread_id TEXT);
 PRAGMA journal_mode=WAL;`)
	if err != nil {
		t.Fatal(err)
	}
	return root, db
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
					source = fmt.Sprintf(`{"subagent":{"thread_spawn":{"parent_thread_id":%q,"depth":1}}}`, parent)
				}
				if err := checkDir(src, d, true); err != nil {
					t.Fatal(err)
				}
				rel = path.Join(d, "rollout-2026-01-02T03-04-05-"+id+".jsonl")
				data := fmt.Sprintf(`{"timestamp":"2026-01-02T03:04:05.000Z","type":"session_meta","payload":{"id":%q,"timestamp":"2026-01-02T03:04:05.000Z","cwd":"/tmp","originator":"test","cli_version":"0.173.0","source":%s,"model_provider":"openai"}}
{"timestamp":"2026-01-02T03:04:06.000Z","type":"event_msg","payload":{"type":"user_message","message":"saved task","images":[]}}
`, id, source)
				if i == 0 {
					for _, bad := range []string{strings.Replace(data, "0.173.0", "unknown", 1), strings.Replace(data, "user_message", "unknown", 1)} {
						if (codexThread{ID: id, Rel: rel, Rollout: []byte(bad)}).valid(c) {
							t.Fatal("accepted unknown rollout")
						}
					}
				}
				if err := src.WriteFile(rel, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec("INSERT INTO threads(id,rollout_path,cwd,archived,created_at_ms,title) VALUES(?,?,?,?,?,?)", id, path.Join(c.Home, rel), c.Cwd, i, 1767323045000, "saved task"); err != nil {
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
			scope := Scope{Run: "run", Team: "team", Worker: "worker", ControllerRevision: 1, Attempt: 1, Generation: 1, Image: [32]byte{1}, Mode: "acp", ACPHistory: [32]byte{2}, Adapter: "codex", Schema: 5, NativeID: c.ID, CWD: c.Cwd, CodexHome: c.Home, CodexVM: c.VM}
			frozen, pin := checkFrozen(t, src, scope)
			data, err := c.Capture(src)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(data, []byte("unrelated")) {
				t.Fatal("unrelated row")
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
			again, err := c.Capture(dst)
			if err != nil || !bytes.Equal(data, again) || !bytes.Contains(again, []byte(child)) {
				t.Fatalf("round trip failed: %v", err)
			}
		})
	}
}
