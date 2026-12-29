package server

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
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
	c := newRunningLinkCase(t)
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
	if err = os.MkdirAll(filepath.Join(src, dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(src, file), []byte(history), 0600); err != nil {
		t.Fatal(err)
	}
	home, err := os.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	scope := native.Scope{Run: c.run, Team: st.Team, Worker: st.Worker, ControllerRevision: st.Epoch, Attempt: 1, Generation: st.Generation, Wake: 4, Image: sha256.Sum256([]byte("fixture image")), Adapter: "pi", Schema: 3, Mode: "acp", NativeID: session, CWD: "/workspace", ACPHistory: sha256.Sum256(raw)}
	frozen, pin, err := native.Capture(home, scope)
	if err != nil {
		t.Fatal(err)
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
	for attempt := int32(1); attempt <= 4; attempt++ {
		err = s.lifecycle.End(ctx, c.run)
		if data, readErr := os.ReadFile(filepath.Join(src, file)); readErr != nil || string(data) != history {
			t.Fatal("source unavailable before release", readErr)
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
	fresh, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fresh.Close() }()
	raw, err = os.ReadFile(logPath)
	if err != nil || sha256.Sum256(raw) != scope.ACPHistory {
		t.Fatal("controller history mismatch", err)
	}
	if err = got.Restore(fresh, scope, pin); err != nil {
		t.Fatal(err)
	}
	data, err := fresh.ReadFile(file)
	if err != nil || string(data) != history {
		t.Fatal("native history mismatch", err)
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
