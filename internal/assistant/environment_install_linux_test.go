package assistant

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/mcpbridge"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func TestEnvironmentInstallSocket(t *testing.T) {
	ctx := t.Context()
	if !slices.Contains(coordtransport.ConfirmedMethods, tools.MethodInstall) {
		t.Fatal("install transport timeout does not cover approval")
	}
	w := newIdleWorldWithStore(t, storetest.OpenDurable)
	var installs *EnvironmentInstalls
	current := func(ctx context.Context, tx *sql.Tx, actor domain.MemberID) (InstallAccess, error) {
		a := InstallAccess{InstallAuthority: InstallAuthority{"cluster", "team", "editor", w.member, 4, 3, 2}, Granted: true}
		err := w.svc.ObserveInstallTurn(ctx, tx, actor, &a)
		return a, err
	}
	if err := w.db.AttachDraftJournal(ctx, func(db *sql.DB) error {
		var err error
		installs, err = NewEnvironmentInstalls(ctx, db, current)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.configure = func(c *Config) {
		c.Installs, c.Sandbox, c.Contexts = installs, true, w.db
		c.Levels = &contextlevel.Resolver{Trees: w.db, Logins: w.db}
	}
	var adapter atomic.Pointer[string]
	w.host.onRequest = func(_ string, raw json.RawMessage) {
		var params struct {
			Servers []acp.McpServerStdio `json:"mcpServers"`
		}
		if json.Unmarshal(raw, &params) == nil && len(params.Servers) == 1 {
			for _, e := range params.Servers[0].Env {
				if e.Name == coordtransport.AssistantInstallEnv {
					adapter.Store(&e.Value)
				}
			}
		}
	}
	w.start()
	first := adapter.Load()
	if first == nil || *first == "" {
		t.Fatal("missing adapter")
	}
	sock := filepath.Join(scheduler.AssistantSocketDir(w.dir, w.member), scheduler.AssistantToolSocket)
	request := InstallRequest{Persistent: true, Draft: "draft", Package: "example", Version: "1", Digest: strings.Repeat("a", 64)}
	propose := func(key string) error {
		return coordtransport.Call(ctx, sock, tools.MethodInstall, tools.InstallProposal{InstallRequest: request, Adapter: key}, nil)
	}
	if propose(*first) == nil {
		t.Fatal("proposal without a turn")
	}
	entry := w.running("one", Door(protocol.AssistantDoorPhone))
	if propose("") == nil {
		t.Fatal("proposal without an adapter")
	}
	t.Setenv(coordtransport.AssistantInstallEnv, *first)
	toBridge, fromClient := io.Pipe()
	toClient, fromBridge := io.Pipe()
	go func() {
		_ = mcpbridge.Run(ctx, mcpbridge.Config{Socket: sock, Assistant: true, In: toBridge, Out: fromBridge})
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	session, err := client.Connect(ctx, &mcp.IOTransport{Reader: toClient, Writer: fromClient}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	decide := func(approve bool, state string) string {
		t.Helper()
		var result *mcp.CallToolResult
		done := make(chan error, 1)
		go func() {
			var callErr error
			result, callErr = session.CallTool(ctx, &mcp.CallToolParams{Name: "cloudfield_environment_install", Arguments: request})
			done <- callErr
		}()
		id := pendingCards(t, w.svc, w.svc.member(w.member))[0].ID
		if jobs, err := installs.Pending(ctx); err != nil || len(jobs) != 0 {
			t.Fatal("work before approval", err)
		}
		select {
		case err := <-done:
			t.Fatal("install returned before the member decided", err)
		default:
		}
		if err := w.svc.Confirm(ctx, w.member, id, approve); err != nil {
			t.Fatal(err)
		}
		if err := wait(t, done); err != nil || result.IsError {
			t.Fatal("missing decision", err)
		}
		reply, ok := result.StructuredContent.(map[string]any)
		if !ok || len(reply) != 2 || reply["state"] != state || reply["id"] != id {
			t.Fatalf("expected the %s card in the install reply", state)
		}
		return id
	}
	decide(false, protocol.AssistantCardDeclined)
	id := decide(true, protocol.AssistantCardRunning)
	if jobs, err := installs.Pending(ctx); err != nil || len(jobs) != 1 || jobs[0].Operation != id {
		t.Fatal("missing approved edit", err)
	}
	if err := w.svc.Cancel(ctx, w.member); err != nil {
		t.Fatal(err)
	}
	w.until(entry.ID, protocol.AssistantQueueFailed)
	w.running("two", Door(protocol.AssistantDoorPhone))
	if *adapter.Load() == *first || propose(*first) == nil {
		t.Fatal("proposal from an earlier adapter")
	}
	if err := w.db.MarkAssistantOutsideRead(ctx, w.member); err != nil {
		t.Fatal(err)
	}
	if propose(*adapter.Load()) == nil {
		t.Fatal("proposal after an outside read")
	}
}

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
	if _, err = s.requestInstall(ctx, m.id, "earlier", request); !errors.Is(err, ErrInstallDenied) {
		t.Fatal("proposal from an earlier turn", err)
	}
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
	if jobs, listErr := installs.Pending(ctx); listErr != nil || len(jobs) != 0 {
		t.Fatal("job before approval", listErr)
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
	live.WorkerEditor = true
	live.PermissionRevision++
	if _, issueErr := propose(); !errors.Is(issueErr, ErrInstallDenied) {
		t.Fatal("expected a new worker session for the next proposal", issueErr)
	}
	live.PermissionRevision--
	live.WorkerEditor = false
	stale := issue()
	if out, staleErr := installs.Decide(ctx, m.id, stale, true); staleErr != nil || out.Failure != "stale" {
		t.Fatal("expected a stale revision", staleErr)
	}
	pending := issue()
	if jobs, listErr := installs.Pending(ctx); listErr != nil || len(jobs) != 1 || jobs[0].Operation != id || jobs[0].Generation != 1 {
		t.Fatal("expected only the approved edit", listErr)
	}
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
