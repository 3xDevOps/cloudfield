package assistant

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func TestObserveInstallTurn(t *testing.T) {
	ctx := t.Context()
	db, err := storetest.OpenDurable(filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	actor := &domain.Member{DisplayName: "Editor", TailnetLogin: "editor@", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, actor); err != nil {
		t.Fatal(err)
	}
	if err = db.PutAssistantSession(ctx, &store.AssistantSession{MemberID: actor.ID, Agent: "claude", HarnessSessionID: "chat"}); err != nil {
		t.Fatal(err)
	}
	ref := contextlevel.Ref{Member: actor.ID, Kind: contextlevel.KindConversation}
	if err = db.Open(ctx, ref, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	var tx *sql.Tx
	if err = db.AttachDraftJournal(ctx, func(raw *sql.DB) error {
		tx, err = raw.BeginTx(ctx, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	s := New(Config{Sandbox: true, Access: true, Store: db, Contexts: db, Levels: &contextlevel.Resolver{}})
	defer s.BeginClose()
	m := s.member(actor.ID)
	m.origin, m.running = Door(protocol.AssistantDoorPhone), "turn"
	authority := InstallAuthority{Member: actor.ID, Session: "editor", PermissionRevision: 3}
	check := func(trusted, outside bool) {
		t.Helper()
		got := InstallAccess{InstallAuthority: authority, Granted: true, TrustedTurn: true, Door: "supplied", Turn: "supplied", OutsideRead: !outside}
		if observeErr := s.ObserveInstallTurn(ctx, tx, actor.ID, &got); observeErr != nil {
			t.Fatal(observeErr)
		}
		want := InstallAccess{InstallAuthority: authority, Granted: true, TrustedTurn: trusted, OutsideRead: outside}
		if trusted {
			want.Turn, want.Door = "turn", protocol.AssistantDoorPhone
		}
		if got != want {
			t.Fatalf("observed %+v, want %+v", got, want)
		}
	}
	check(false, true)
	m.fresh = m.conv
	check(true, false)
	m.origin = ConnectorOrigin("client", "connector", "grant", nil)
	check(false, false)
	m.origin = Door(protocol.AssistantDoorPhone)
	m.connectorShell = true
	check(false, false)
	m.connectorShell = false
	m.read = m.conv
	check(false, true)
	m.read = nil
	m.origin, m.running = Origin{}, ""
	check(false, false)
	s.cfg.Access = false
	if _, err = tx.ExecContext(ctx, "UPDATE assistant_sessions SET outside_read=1 WHERE member_id=?", actor.ID); err != nil {
		t.Fatal(err)
	}
	check(false, true)
	if _, err = tx.ExecContext(ctx, "UPDATE assistant_sessions SET outside_read=0 WHERE member_id=?", actor.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE assistant_contexts SET level=? WHERE member_id=?", contextlevel.Outside, actor.ID); err != nil {
		t.Fatal(err)
	}
	check(false, true)
}
