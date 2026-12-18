package sshd

import (
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestPeerFYIAuditListsOwnEvents(t *testing.T) {
	w := newQuestionAuditWorld(t)
	_, sender := addMember(t, w.e, "Sam", domain.RoleSuperAdmin, false)
	_, recipient := addMember(t, w.e, "Lee", domain.RoleSuperAdmin, false)
	const (
		pending = "assistant.peer.fyi.pending"
		read    = "assistant.peer.fyi.read"
		closed  = "assistant.peer.fyi.unavailable"
	)
	add := func(member domain.MemberID, via, method, target string) *store.AuditEntry {
		t.Helper()
		e := &store.AuditEntry{At: time.Now(), Member: member, Via: via, Method: method, Target: target}
		if err := w.e.db.AddAudit(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	first := add(sender.ID, ViaAssistant, pending, "prq-first")
	firstRead := add(w.uma.ID, ViaAssistant, read, "prq-first")
	second := add(w.petra.ID, ViaAssistant, pending, "prq-second")
	secondRead := add(recipient.ID, ViaAssistant, read, "prq-second")
	third := add(sender.ID, ViaAssistant, pending, "prq-third")
	add("", "server", closed, "prq-third")
	setup := add(recipient.ID, ViaDashboard, store.AuditSetupSave, "")

	for _, tc := range []struct {
		reader *domain.Member
		own    []*store.AuditEntry
	}{
		{sender, []*store.AuditEntry{third, first}},
		{w.uma, []*store.AuditEntry{firstRead}},
		{w.petra, []*store.AuditEntry{second}},
		{recipient, []*store.AuditEntry{setup, secondRead}},
		{w.e.member, nil},
	} {
		for _, method := range []string{"", pending, read, closed, store.AuditSetupSave} {
			var want []int64
			for _, e := range tc.own {
				if method == "" || e.Method == method {
					want = append(want, e.Seq)
				}
			}
			for _, mine := range []bool{false, true} {
				var got []int64
				for _, row := range w.auditRows(t, tc.reader.ID, method, mine) {
					got = append(got, row.Seq)
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s audit.list method=%q mine=%t sequences = %v, want %v", tc.reader.DisplayName, method, mine, got, want)
				}
			}
		}
	}

	attempt := add(w.petra.ID, ViaAssistant, "assistant.peer.pending", "prq-other")
	outcome := add(w.petra.ID, "server", "assistant.peer.unavailable", "prq-other")
	rows := w.auditRows(t, w.e.member.ID, "", false)
	if len(rows) != 2 || rows[0].Seq != outcome.Seq || rows[1].Seq != attempt.Seq {
		t.Errorf("super admin audit.list = %+v, want the two general peer events", rows)
	}
}
