package sshd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func TestAssistantRememberWritesAPendingAuditFirst(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	list := func() []*store.AuditEntry {
		t.Helper()
		entries, err := e.db.ListAudit(ctx, store.AuditQuery{Member: e.member.ID, Method: protocol.MethodAssistantRemember, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	var during []*store.AuditEntry
	if _, perr := e.srv.AuditAssistantWrite(ctx, e.member.ID, protocol.MethodAssistantRemember, json.RawMessage(`{"text":"use tabs"}`),
		func() (json.RawMessage, *protocol.Error) {
			during = list()
			return json.RawMessage(`{"id":"pref-1"}`), nil
		}); perr != nil {
		t.Fatal(perr)
	}
	if len(during) != 1 || !during[0].Pending || during[0].Via != ViaAssistant {
		t.Fatalf("entries while the write ran = %+v; want one pending entry by the Assistant", during)
	}
	if after := list(); len(after) != 1 || after[0].Seq != during[0].Seq || after[0].Pending || after[0].Code != 0 {
		t.Fatalf("entries after the write = %+v; want its one entry recorded as done", after)
	}
}

func TestAssistantForgetRefusedWithoutItsAuditEntry(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Store = failingAudit{c.Store.(storetest.Unscoped)} })
	ran := false
	_, perr := e.srv.AuditAssistantWrite(t.Context(), e.member.ID, protocol.MethodAssistantForget, json.RawMessage(`{"id":"pref-1"}`),
		func() (json.RawMessage, *protocol.Error) { ran = true; return nil, nil })
	if perr == nil || ran {
		t.Fatalf("with no audit entry written the forget ran = %v, error %v; want refused before it runs", ran, perr)
	}
}

// The writes the Assistant service answers itself are audited as remember
// is: one entry, pending while the write runs and recorded after, naming
// the method and member and holding none of the written text.
func TestAssistantOwnWritesWriteAPendingAuditFirst(t *testing.T) {
	t.Parallel()
	const words = "prefers small pull requests"
	for method, params := range map[string]string{
		protocol.MethodAssistantMyMemoryWrite:  `{"path":"notes/style.md","kind":"fact","body":"` + words + `"}`,
		protocol.MethodAssistantMyMemoryRetire: `{"path":"notes/style.md","reason":"` + words + `"}`,
		protocol.MethodAssistantPresent:        `{"v":1,"kind":"note","key":"k","reason":"` + words + `"}`,
	} {
		e := newTestEnv(t, nil)
		ctx := t.Context()
		list := func() []*store.AuditEntry {
			t.Helper()
			entries, err := e.db.ListAudit(ctx, store.AuditQuery{Member: e.member.ID, Method: method, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			return entries
		}
		var during []*store.AuditEntry
		if _, perr := e.srv.AuditAssistantWrite(ctx, e.member.ID, method, json.RawMessage(params), func() (json.RawMessage, *protocol.Error) {
			during = list()
			return json.RawMessage(`{}`), nil
		}); perr != nil {
			t.Fatal(perr)
		}
		if len(during) != 1 || !during[0].Pending || during[0].Via != ViaAssistant {
			t.Fatalf("%s: entries while the write ran = %+v; want one pending entry by the Assistant", method, during)
		}
		after := list()
		if len(after) != 1 || after[0].Seq != during[0].Seq || after[0].Pending || after[0].Code != 0 {
			t.Fatalf("%s: entries after the write = %+v; want its one entry recorded as done", method, after)
		}
		if strings.Contains(fmt.Sprintf("%+v", *after[0]), words) {
			t.Fatalf("%s: entry %+v holds the written text", method, *after[0])
		}
	}
}
