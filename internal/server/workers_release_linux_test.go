package server

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestWorkerReleaseAndReturnOverSessionLinks(t *testing.T) {
	for _, adapter := range []string{"pi", "claude", "codex"} {
		for _, mode := range []string{"tui", "acp"} {
			t.Run(adapter+"/"+mode, func(t *testing.T) { workerReturn(t, adapter, mode) })
		}
	}
}

func linkThreadDatabase(t *testing.T, home string) *sql.DB {
	t.Helper()
	dir := filepath.Join(home, ".codex/vm-sqlite")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err = db.Exec(`CREATE TABLE threads(id TEXT PRIMARY KEY, rollout_path TEXT NOT NULL,cwd TEXT NOT NULL, archived INTEGER, created_at INTEGER,updated_at INTEGER,source TEXT,model_provider TEXT,title TEXT,sandbox_policy TEXT,approval_mode TEXT,tokens_used INTEGER,has_user_event INTEGER,archived_at INTEGER,cli_version TEXT,first_user_message TEXT,agent_nickname TEXT,agent_role TEXT,model TEXT,reasoning_effort TEXT,agent_path TEXT,created_at_ms INTEGER,updated_at_ms INTEGER,thread_source TEXT,preview TEXT,recency_at INTEGER,recency_at_ms INTEGER,name TEXT,originator TEXT,history_mode TEXT DEFAULT 'legacy',attached_thread_parent_id TEXT,
 git_sha TEXT,git_branch TEXT,git_origin_url TEXT,memory_mode TEXT NOT NULL DEFAULT 'enabled',is_pinned INTEGER NOT NULL DEFAULT 0,
 thread_section_id TEXT,section_position INTEGER,section_entered_at_ms INTEGER,project_id TEXT,daybreak_enabled BOOLEAN,creator_user_id TEXT,creator_account_id TEXT);
 CREATE TABLE thread_spawn_edges(parent_thread_id TEXT, child_thread_id TEXT PRIMARY KEY,status TEXT);
 CREATE TABLE thread_dynamic_tools(thread_id TEXT);
 PRAGMA journal_mode=WAL;`); err != nil {
		t.Fatal(err)
	}
	return db
}

func workerReturn(t *testing.T, adapter, mode string) {
	c := runningLinkFor(t, adapter, domain.LaunchMode(mode))
	ctx, s := c.ctx, c.e.s
	r, err := s.made(c.id, 1)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := r.Statement()
	if !ok {
		t.Fatal("no create statement")
	}
	record := workercheck.VMRecord{
		Team: st.Team, Controller: st.Controller, Session: c.id, Generation: 1, Grant: st.CreateID,
		Admission: workercheck.Admission{Under: workercheck.UnderOrder, GrantID: r.OrderRef, Epoch: st.Epoch,
			Seq: st.Seq, CreateID: st.CreateID, CreatedAt: signed.At(time.Now())},
	}
	const session = "11111111-1111-4111-8111-111111111111"
	const dir = ".pi/agent/sessions/--workspace--"
	const file = dir + "/2026-12-10T09-52-23-701Z_" + session + ".jsonl"
	const history = `{"type":"session","version":3,"id":"` + session + `","cwd":"/workspace","timestamp":"2026-12-10T09:52:23.701Z"}
{"type":"message","id":"11111111","parentId":null,"timestamp":"2026-12-10T09:52:24.000Z","message":{"role":"user","content":"hello","timestamp":1796896344000}}
{"type":"message","id":"22222222","parentId":"11111111","timestamp":"2026-12-10T09:52:25.000Z","message":{"role":"assistant","content":[{"type":"text","text":"hi"}],"api":"test","provider":"test","model":"test","usage":{"input":1,"output":1},"stopReason":"stop","timestamp":1796896345000}}
`
	logPath := filepath.Join(t.TempDir(), "items.jsonl")
	log, err := acphost.OpenLogWithDurability(logPath, true)
	if err != nil {
		t.Fatal(err)
	}
	for i, txt := range []string{"hello", "hi"} {
		msg := &acphost.Message{Role: []string{"user", "assistant"}[i], Text: txt, Complete: true}
		if err = log.Append(&acphost.Item{Turn: 1, Kind: acphost.KindMessage, Message: msg}); err != nil {
			t.Fatal(err)
		}
	}
	if err = log.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	files := map[string]string{file: history}
	scope := native.Scope{Run: c.run, Team: st.Team, Worker: st.Worker, ControllerRevision: st.Epoch, Attempt: 1, Generation: st.Generation, Wake: 4, Image: sha256.Sum256([]byte("fixture image")), Adapter: adapter, Schema: 3, Mode: mode, NativeID: session, CWD: "/workspace"}
	if mode == "acp" {
		scope.ACPHistory = sha256.Sum256(raw)
	}
	var sourceDB *sql.DB
	switch adapter {
	case "claude":
		scope.Schema = 1
		const project = ".claude/projects/-workspace/" + session
		const turns = `{"parentUuid":null,"isSidechain":false,"sessionId":"` + session + `","cwd":"/workspace","uuid":"11111111-1111-4111-8111-111111111111","type":"user","message":{"role":"user","content":"hello"}}
{"parentUuid":"11111111-1111-4111-8111-111111111111","isSidechain":false,"sessionId":"` + session + `","cwd":"/workspace","uuid":"22222222-2222-4222-8222-222222222222","type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}
`
		files = map[string]string{
			project + ".jsonl":                             turns,
			project + "/subagents/agent-abc.jsonl":         strings.ReplaceAll(turns, "false", `true,"agentId":"abc"`),
			".claude/file-history/" + session + "/edit@v1": "before",
		}
	case "codex":
		scope.Schema, scope.CodexVM, scope.CodexHome = 5, true, "/home/member"
		files = make(map[string]string)
		sourceDB = linkThreadDatabase(t, src)
		const child = "33333333-3333-4333-8333-333333333333"
		for i, id := range []string{session, child} {
			d, source := ".codex/sessions/2026/01/02", `"vscode"`
			if i == 1 {
				d = ".codex/archived_sessions"
				source = fmt.Sprintf(`{"subagent":{"thread_spawn":{"parent_thread_id":%q,"depth":1,"agent_nickname":null,"agent_role":null,"agent_path":null}}}`, session)
			}
			rel := filepath.Join(d, "rollout-2026-01-02T03-04-05-"+id+".jsonl")
			files[rel] = fmt.Sprintf(`{"timestamp":"2026-01-02T03:04:05.000Z","type":"session_meta","payload":{"id":%q,"timestamp":"2026-01-02T03:04:05.000Z","cwd":"/workspace","originator":"test","cli_version":"0.173.0","source":%s,"model_provider":"openai"}}
{"timestamp":"2026-01-02T03:04:06.000Z","type":"event_msg","payload":{"type":"user_message","message":"hello","images":[]}}
{"timestamp":"2026-01-02T03:04:07.000Z","type":"event_msg","payload":{"type":"agent_message","message":"hi"}}
`, id, source)
			if _, err = sourceDB.Exec("INSERT INTO threads(id,rollout_path,cwd,archived,created_at_ms,title) VALUES(?,?,?,?,?,?)", id, filepath.Join(scope.CodexHome, rel), scope.CWD, i, 1767323045000, "sample task"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = sourceDB.Exec("INSERT INTO thread_spawn_edges VALUES(?,?,'closed')", session, child); err != nil {
			t.Fatal(err)
		}
		if info, statErr := os.Stat(filepath.Join(src, ".codex/vm-sqlite/state_5.sqlite-wal")); statErr != nil || info.Size() == 0 {
			t.Fatal("missing WAL", statErr)
		}
	}
	for name, data := range files {
		if err = os.MkdirAll(filepath.Join(src, filepath.Dir(name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(src, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	home, err := os.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	frozen, pin, err := native.Capture(home, scope)
	if err != nil {
		t.Fatal(err)
	}
	if sourceDB != nil {
		if err = sourceDB.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err = home.Close(); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(frozen)
	if err != nil {
		t.Fatal(err)
	}
	state := string(encoded)
	var received [2][]byte
	c.taking.set(func(l *linkEnd) { l.received = &received })
	checkout := strings.Repeat("checkout\n", 500)
	inv := workerrelease.Inventory{
		Worker: "w0", Booted: true, Stopped: true, Wake: 4,
		Disk: sha256.Sum256([]byte(state)), Checkouts: []domain.RunID{c.run},
	}
	kept, err := workerrelease.OpenRemovals(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var parks, releases atomic.Int32
	c.lost.set(func(l *linkEnd) {
		l.listed = []*hostpb.VMState{{RunId: c.id, Generation: 1, Booted: true, Exited: true, Wake: inv.Wake}}
		l.admitted[linkMade(c.id, 1)] = record.Admission
		l.export = func(nc ssh.NewChannel, ask linkwire.ExportAsk) {
			if ask.Run != c.id || ask.Generation != 1 || ask.Create != st.CreateID || ask.Finish != inv.Wake {
				_ = nc.Reject(ssh.Prohibited, "unknown export")
				return
			}
			ch, reqs, exportErr := nc.Accept()
			if exportErr != nil {
				return
			}
			defer func() { _ = ch.Close() }()
			go ssh.DiscardRequests(reqs)
			h := linkwire.ExportHeader{
				Kind: ask.Kind, Inventory: inv, Instance: "vm", Clean: true,
				StateName: s.state.Dir, StateTarget: s.state.Target, Size: int64(len(state)),
			}
			body := state
			if ask.Kind == int(fleetsession.ExportParked) {
				h.CheckoutSize, h.CheckoutDigest = int64(len(checkout)), sha256.Sum256([]byte(checkout))
				body += checkout
				switch parks.Add(1) {
				case 1:
					body = body[:len(body)-1]
				case 2:
					body = body[:len(body)-1] + "!"
				case 3:
					body = state[:len(state)-1] + "!" + checkout
				case 4:
					body = state[:len(state)-1]
				}
			}
			if linkwire.WriteFrame(ch, h) != nil {
				return
			}
			lines := bufio.NewReader(ch)
			answer, exportErr := linkwire.ReadExportLine(lines)
			if exportErr == nil && answer.Body {
				if _, exportErr = io.WriteString(ch, body); exportErr != nil || int64(len(body)) < h.Size+h.CheckoutSize {
					return
				}
				answer, exportErr = linkwire.ReadExportLine(lines)
			}
			if exportErr == nil && answer.OK {
				_, _ = ch.Write([]byte{linkwire.ExportEnded})
			}
		}
		l.release = func(nc ssh.NewChannel) {
			releases.Add(1)
			ch, reqs, releaseErr := nc.Accept()
			if releaseErr != nil {
				return
			}
			defer func() { _ = ch.Close() }()
			go ssh.DiscardRequests(reqs)
			var op workerrelease.Operation
			if releaseErr = linkwire.ReadFrame(ch, &op); releaseErr != nil {
				t.Error(releaseErr)
				return
			}
			confirmation, found, releaseErr := kept.Confirmed(op)
			if releaseErr != nil {
				t.Error(releaseErr)
				return
			}
			if found {
				_ = linkwire.WriteFrame(ch, linkwire.ReleaseAnswer{Confirmation: &confirmation})
				return
			}
			if releaseErr = workerrelease.Verify(record, op.Request, inv); releaseErr != nil {
				t.Error(releaseErr)
				return
			}
			if releaseErr = kept.Decide(op, "vm"); releaseErr != nil {
				t.Error(releaseErr)
				return
			}
			l.set(func(l *linkEnd) {
				l.listed, l.admitted, l.export = nil, nil, nil
				delete(l.made, linkMade(c.id, 1))
			})
			// The first reply is lost after the worker has removed the source.
			if releaseErr = os.RemoveAll(src); releaseErr != nil {
				t.Error(releaseErr)
				return
			}
			if _, releaseErr = kept.Removed(op); releaseErr != nil {
				t.Error(releaseErr)
			}
		}
	})
	verify := func(f native.Frozen) error {
		if mode != "acp" {
			return f.Verify(scope, pin, nil)
		}
		data, readErr := os.ReadFile(logPath)
		if readErr != nil {
			return readErr
		}
		return f.Verify(scope, pin, bytes.NewReader(data))
	}
	if mode == "acp" {
		for _, changed := range [][]byte{raw[:bytes.IndexByte(raw, '\n')+1], raw[:len(raw)-1], bytes.Replace(raw, []byte("hi"), []byte("ho"), 1)} {
			if err = os.WriteFile(logPath, changed, 0600); err != nil {
				t.Fatal(err)
			}
			if err = verify(frozen); err == nil {
				t.Fatal("accepted different controller history")
			}
		}
		if err = os.WriteFile(logPath, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err = verify(frozen); err != nil {
		t.Fatal(err)
	}
	for attempt := int32(1); attempt <= 4; attempt++ {
		err = s.lifecycle.End(ctx, c.run)
		for name, want := range files {
			if data, readErr := os.ReadFile(filepath.Join(src, name)); readErr != nil || string(data) != want {
				t.Fatal("source unavailable before release", readErr)
			}
		}
		if err == nil || parks.Load() != attempt || releases.Load() != 0 {
			t.Fatalf("attempt %d: %v, %d exports, %d releases", attempt, err, parks.Load(), releases.Load())
		}
	}
	if err = s.lifecycle.End(ctx, c.run); !errors.Is(err, workerrelease.ErrUnconfirmed) || releases.Load() != 1 {
		t.Fatalf("lost reply: %v, %d releases", err, releases.Load())
	}
	p, err := s.db.WorkerPlacement(ctx, c.run)
	if err != nil || p.State != store.WorkerReleasing || p.Worker != "w0" || p.Generation != 1 {
		t.Fatalf("before confirmation: %+v, %v", p, err)
	}
	if err = s.lifecycle.End(ctx, c.run); err != nil || releases.Load() != 2 || parks.Load() != 5 {
		t.Fatalf("retry: %v, %d exports, %d releases", err, parks.Load(), releases.Load())
	}
	closesWithin(t, "the released session's stream", c.lostEnd)
	if err = c.lost.client.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("source remains", err)
	}
	w1 := "w1"
	c.e.site.selects.Store(&w1)
	if err = c.call("create", 2, c.specAt(2, "A=2")); err != nil {
		t.Fatal(err)
	}
	calls, stages := c.taking.took()
	if calls != "create" || len(stages) != 1 || stages[0].Generation != 2 || stages[0].Run != c.id ||
		stages[0].State == nil || *stages[0].State != *linkwire.ImageOf(int64(len(state)), inv.Disk) ||
		stages[0].Park == nil || *stages[0].Park != *linkwire.ImageOf(int64(len(checkout)), sha256.Sum256([]byte(checkout))) {
		t.Fatalf("return on w1: calls %q, stages %+v", calls, stages)
	}

	if string(received[1]) != checkout {
		t.Fatal("checkout mismatch")
	}
	var got native.Frozen
	if err = json.Unmarshal(received[0], &got); err != nil {
		t.Fatal(err)
	}
	if err = verify(got); err != nil {
		t.Fatal(err)
	}
	fresh, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fresh.Close() }()
	if adapter == "codex" {
		linkThreadDatabase(t, fresh.Name())
	}
	if err = got.Restore(fresh, scope, pin); err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		if data, readErr := fresh.ReadFile(name); readErr != nil || string(data) != want {
			t.Fatal("native history mismatch", readErr)
		}
	}
	if _, newPin, recaptureErr := native.Capture(fresh, scope); recaptureErr != nil || newPin != pin {
		t.Fatal("restored manifest mismatch", recaptureErr)
	}
	if mode != "acp" {
		return
	}
	log, err = acphost.OpenLogReadOnly(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	items, err := log.ReadAfter(0, 3)
	if err != nil || len(items) != 2 || items[0].Message == nil || items[1].Message == nil || items[0].Message.Text != "hello" || items[1].Message.Text != "hi" || items[1].Seq != 2 {
		t.Fatal("ACP recovery", err)
	}
}
