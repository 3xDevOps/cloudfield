package assistant

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestEnvironmentInstallDecision(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "install.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	if _, err = NewEnvironmentInstalls(ctx, db, nil); err == nil {
		t.Fatal("missing authority resolver")
	}
	live := InstallAccess{InstallAuthority: InstallAuthority{"cluster", "team", "editor", "member", 4, 3, 2},
		Turn: "turn", Door: protocol.AssistantDoorPhone, Granted: true, TrustedTurn: true}
	var reads int
	installs, err := NewEnvironmentInstalls(ctx, db, func(_ context.Context, tx *sql.Tx, actor domain.MemberID) (InstallAccess, error) {
		if tx == nil || actor != live.Member {
			return InstallAccess{}, ErrInstallDenied
		}
		reads++
		return live, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	store := newMemStore()
	s := New(Config{Store: store, Sandbox: true})
	defer s.BeginClose()
	m := s.member(live.Member)
	m.origin, m.running = Door(live.Door), live.Turn
	changes, stop := s.Changes(m.id)
	defer stop()
	s.cfg.Installs = installs
	request := InstallRequest{Draft: "draft", Package: "example", Version: "1", Digest: strings.Repeat("a", 64)}
	propose := func() (*protocol.AssistantConfirmation, error) {
		return s.RequestInstall(ctx, m.id, request)
	}
	if card, localErr := propose(); localErr != nil || card != nil || reads != 0 {
		t.Fatal("session-only install used persistent state", localErr)
	}
	request.Persistent = true
	s.cfg.Installs = nil
	if _, err = s.RequestInstall(ctx, m.id, request); err == nil {
		t.Fatal("unconfigured install")
	}
	s.cfg.Installs = installs
	deny := func() {
		t.Helper()
		if _, turnErr := propose(); !errors.Is(turnErr, ErrInstallDenied) {
			t.Fatal("accepted an untrusted turn", turnErr)
		}
	}
	s.cfg.Sandbox = false
	deny()
	s.cfg.Sandbox = true
	m.origin = ConnectorOrigin("client", "connector", "grant", nil)
	deny()
	m.origin = Door(live.Door)
	m.connectorShell = true
	deny()
	m.connectorShell = false
	m.read = m.conv
	deny()
	m.read = nil
	m.running = "another-turn"
	deny()
	m.running = live.Turn
	live.TrustedTurn = false
	deny()
	live.TrustedTurn = true
	live.Granted = false
	deny()
	live.Granted = true
	if cards, listErr := installs.Cards(ctx, m.id); listErr != nil || len(cards) != 0 {
		t.Fatal("unexpected persistent state", listErr)
	}
	issue := func() string {
		t.Helper()
		card, issueErr := propose()
		if issueErr != nil {
			t.Fatal(issueErr)
		}
		var op environmentOperation
		if !strings.HasPrefix(card.ID, InstallCardPrefix) || card.State != protocol.AssistantCardPending ||
			card.Origin.Door != live.Door || json.Unmarshal(card.Params, &op) != nil ||
			op.ID != card.ID || op.InstallAuthority != live.InstallAuthority || op.ArgumentDigest != op.argumentDigest() {
			t.Fatal("unexpected proposal")
		}
		select {
		case <-changes:
		default:
			t.Fatal("missing status change")
		}
		return card.ID
	}
	id := issue()
	if _, err = s.ApproveAlways(ctx, m.id, id); !errors.Is(err, ErrNoConfirmation) {
		t.Fatal("persistent rule for one-time install", err)
	}
	if err = s.Confirm(ctx, "other", id, true); !errors.Is(err, ErrNoConfirmation) {
		t.Fatal("wrong actor")
	}
	live.MembershipRevision++
	if _, err = installs.Decide(ctx, m.id, id, true); err == nil {
		t.Fatal("changed authority")
	}
	live.MembershipRevision--
	installs.records.now = func() time.Time { return time.Now().Add(time.Hour) }
	if _, err = installs.Decide(ctx, m.id, id, true); err == nil {
		t.Fatal("expired decision")
	}
	installs.records.now = time.Now
	if out, declineErr := installs.Decide(ctx, m.id, id, false); declineErr != nil || out != (draft.Result{}) {
		t.Fatal("decline", declineErr)
	}
	if _, err = installs.Decide(ctx, m.id, id, true); err == nil {
		t.Fatal("replaced a decline")
	}
	id = issue()
	if _, err = db.Exec("CREATE TRIGGER unavailable BEFORE INSERT ON install_jobs BEGIN SELECT RAISE(ABORT,'busy'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = installs.Decide(ctx, m.id, id, true); err == nil {
		t.Fatal("missing job")
	}
	if card, cardErr := installs.Card(ctx, m.id, id); cardErr != nil || card.State != protocol.AssistantCardPending {
		t.Fatal("decision survived rollback", cardErr)
	}
	if _, err = db.Exec("DROP TRIGGER unavailable"); err != nil {
		t.Fatal(err)
	}
	s.cfg.Sandbox = false
	if cards, listErr := s.openCards(ctx, m.id); listErr != nil || len(cards) != 0 {
		t.Fatal("install visible without sandbox", listErr)
	}
	if err = s.Confirm(ctx, m.id, id, true); !errors.Is(err, ErrNoConfirmation) {
		t.Fatal("approved without sandbox", err)
	}
	s.cfg.Sandbox = true
	settings := store.settings[m.id]
	settings.Off = true
	store.settings[m.id] = settings
	if err = s.Confirm(ctx, m.id, id, true); !errors.Is(err, ErrOff) {
		t.Fatal("approved while off", err)
	}
	settings.Off = false
	store.settings[m.id] = settings
	if err = s.Confirm(ctx, m.id, id, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changes:
	default:
		t.Fatal("missing status change after approval")
	}
	if err = s.Confirm(ctx, m.id, id, true); !errors.Is(err, ErrNoConfirmation) {
		t.Fatal("duplicate approval")
	}
	stale := issue()
	if out, staleErr := installs.Decide(ctx, m.id, stale, true); staleErr != nil || out.Failure != "stale" {
		t.Fatal("expected a stale revision", staleErr)
	}
	pending := issue()
	cards, err := s.openCards(ctx, m.id)
	if err != nil || len(cards) != 3 || cards[0].ID != id || cards[0].State != protocol.AssistantCardRunning ||
		cards[1].ID != stale || cards[1].EnvironmentResult == nil || cards[1].EnvironmentResult.Failure != "stale" ||
		cards[2].ID != pending || cards[2].State != protocol.AssistantCardPending {
		t.Fatal("expected active installs and one closed result", err)
	}
	if cards, err = s.openCards(ctx, "other"); err != nil || len(cards) != 0 {
		t.Fatal("exposed another member's result", err)
	}
	if _, err = s.enqueue(ctx, m, "next", "next", nil, Door(live.Door), ""); err != nil {
		t.Fatal(err)
	}
	if cards, err = s.openCards(ctx, m.id); err != nil || len(cards) != 2 || cards[0].ID != id {
		t.Fatal("next turn must keep only active cards", err)
	}
	if card, readErr := installs.Card(ctx, m.id, stale); readErr != nil || card.State != protocol.AssistantCardFailed {
		t.Fatal("stored result was lost", readErr)
	}
	live.Granted = false
	if cards, err = installs.Cards(ctx, m.id); err != nil || len(cards) != 0 {
		t.Fatal("exposed a revoked result", err)
	}
}
