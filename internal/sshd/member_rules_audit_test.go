package sshd

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A member's rule, memory and setup entries in the audit are listed to
// that member only: not to a server admin, nor to the admin of the rule's
// workspace.
func TestMemberRuleAuditListedOnlyToItsMember(t *testing.T) {
	w := newQuestionAuditWorld(t)
	ctx := t.Context()
	if _, err := w.e.db.AddMemberRule(ctx, store.RuleWrite{Member: w.petra.ID, Words: "ask me before messaging sessions in a", Source: "settings",
		SaidAt: time.Now(), Workspace: w.wsA.ID, Actor: store.RuleActor{Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{protocol.MethodAssistantMyMemoryWrite, protocol.MethodAssistantPresent, store.AuditSetupSave} {
		if err := w.e.db.AddAudit(ctx, &store.AuditEntry{At: time.Now(), Member: w.petra.ID, Via: ViaAssistant, Method: method,
			WorkspaceID: string(w.wsA.ID), Target: "mem-1"}); err != nil {
			t.Fatal(err)
		}
	}
	personal := map[string]bool{store.AuditRuleAdd: true, protocol.MethodAssistantMyMemoryWrite: true, protocol.MethodAssistantPresent: true,
		store.AuditSetupSave: true}
	for _, reader := range []*domain.Member{w.ada, w.uma} {
		for _, method := range []string{"", store.AuditRuleAdd} {
			for _, e := range w.auditRows(t, reader.ID, method, false) {
				if personal[e.Method] {
					t.Fatalf("%s (method %q) lists Petra's %+v", reader.DisplayName, method, e)
				}
			}
		}
	}
	got := map[string]bool{}
	for _, e := range w.auditRows(t, w.petra.ID, "", true) {
		got[e.Method] = true
	}
	for method := range personal {
		if !got[method] {
			t.Fatalf("Petra's own audit = %v; want her %s", got, method)
		}
	}
}
