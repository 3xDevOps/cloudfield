package push

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestConnectorNoticesFollowMemberPreferencesAndRenewal(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	heard := &sink{heard: make(chan string, 8)}
	h.sink = heard
	h.start()
	owner, other := h.subscribe(h.ada), h.subscribe(h.bob)
	now := h.clock.now().UTC()
	const day = 24 * time.Hour
	c := &store.Connector{Member: h.ada.ID, ClientName: "Test client", CreatedAt: now}
	if err := h.db.CreateConnector(h.ctx, c, store.ConnectorTokens{Access: "a", AccessExpiresAt: now.Add(time.Hour),
		Refresh: "r", RefreshExpiresAt: now.Add(30 * day)}); err != nil {
		t.Fatal(err)
	}
	h.clock.advance(23 * day)
	quiet := store.NotifyPrefs{Push: true, Level: "batched", QuietStart: now.Add(-time.Hour).Format("15:04"),
		QuietEnd: now.Add(time.Hour).Format("15:04"), QuietTZ: "UTC"}
	if err := h.db.PutNotifyPrefs(h.ctx, h.ada.ID, quiet); err != nil {
		t.Fatal(err)
	}
	h.svc.sendConnectorNotices(h.ctx)
	h.clock.advance(2 * time.Hour)
	h.svc.Active(h.ada.ID)
	h.svc.sendConnectorNotices(h.ctx)
	if len(heard.heard) != 0 || owner.tries.Load() != 0 {
		t.Fatal("sent during quiet hours or with a dashboard active")
	}
	h.clock.advance(time.Minute)
	owner.answer.Store(http.StatusServiceUnavailable)
	h.svc.sendConnectorNotices(h.ctx)
	warning := "One MCP connection expires on " + c.RefreshExpiresAt.Format("2006-01-02 15:04 UTC") + "."
	heard.expect(t, fmt.Sprintf("%s hears %q", h.ada.ID, warning))
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	h.start()
	owner.answer.Store(http.StatusCreated)
	h.svc.sendConnectorNotices(h.ctx)
	owner.expect(t, notification{Title: "Cloudfield", Body: warning, Notice: true})
	if owner.url.Load() != ConnectorsLink {
		t.Fatalf("notice opens %v", owner.url.Load())
	}
	h.svc.sendConnectorNotices(h.ctx)
	next := h.clock.now().UTC()
	tokens := store.ConnectorTokens{Access: "b", Refresh: "s", AccessExpiresAt: next.Add(time.Hour), RefreshExpiresAt: next.Add(30 * day)}
	if err := h.db.RotateConnector(h.ctx, c.ID, "r", tokens, next); err != nil {
		t.Fatal(err)
	}
	h.clock.advance(7 * day)
	h.svc.sendConnectorNotices(h.ctx)
	if owner.tries.Load() != 2 || len(heard.heard) != 0 {
		t.Fatal("repeated warning or reported the old deadline after renewal")
	}
	if err := h.db.PutNotifyPrefs(h.ctx, h.ada.ID, store.NotifyPrefs{Push: false, Level: "all"}); err != nil {
		t.Fatal(err)
	}
	h.clock.advance(16 * day)
	h.svc.sendConnectorNotices(h.ctx)
	heard.expect(t, fmt.Sprintf("%s hears %q", h.ada.ID, "One MCP connection expires on "+tokens.RefreshExpiresAt.Format("2006-01-02 15:04 UTC")+"."))
	if owner.tries.Load() != 2 {
		t.Fatal("pushed with device notices off")
	}
	if err := h.db.PutNotifyPrefs(h.ctx, h.ada.ID, store.NotifyPrefs{Push: true, Level: "blockers"}); err != nil {
		t.Fatal(err)
	}
	reconnected := h.clock.now()
	newer := &store.Connector{Member: c.Member, ClientID: c.ClientID, ClientName: c.ClientName, CreatedAt: reconnected}
	if err := h.db.CreateConnector(h.ctx, newer, store.ConnectorTokens{
		Access: "b2", AccessExpiresAt: reconnected.Add(time.Hour), Refresh: "s2", RefreshExpiresAt: reconnected.Add(30 * day),
	}); err != nil {
		t.Fatal(err)
	}
	h.clock.advance(7 * day)
	h.svc.sendConnectorNotices(h.ctx)
	owner.expect(t, notification{Title: "MCP connector", Body: "One MCP connection signed out. Check MCP connectors.", Notice: true})
	heard.expect(t, fmt.Sprintf("%s hears %q", h.ada.ID, "One MCP connection signed out. Check MCP connectors."))
	h.svc.sendConnectorNotices(h.ctx)
	if owner.tries.Load() != 3 || len(heard.heard) != 0 || other.tries.Load() != 0 {
		t.Fatal("sent duplicate or cross-member notices")
	}
	if live, err := h.db.ListConnectors(h.ctx, h.ada.ID, h.clock.now()); err != nil || len(live) != 1 || live[0].ID != newer.ID {
		t.Fatalf("expected the newer connection to remain active, got %d connections, %v", len(live), err)
	}
}

type interruptedSink struct {
	noSink
	started chan struct{}
}

func (s interruptedSink) Notice(ctx context.Context, _ domain.MemberID, _ Notice) error {
	close(s.started)
	<-ctx.Done()
	return ctx.Err()
}

func TestConnectorNoticeInterruptedBeforeSendRetriesAfterRestart(t *testing.T) {
	h := newHarness(t)
	blocked := interruptedSink{started: make(chan struct{})}
	h.sink = blocked
	h.restart()
	phone := h.subscribe(h.ada)
	now := h.clock.now()
	if err := h.db.CreateConnector(h.ctx, &store.Connector{Member: h.ada.ID, CreatedAt: now}, store.ConnectorTokens{
		Access: "a", AccessExpiresAt: now.Add(time.Hour), Refresh: "r", RefreshExpiresAt: now.Add(30 * 24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	h.clock.advance(30 * 24 * time.Hour)
	svc := h.svc
	svc.wg.Go(func() { svc.sendConnectorNotices(svc.loop) })
	select {
	case <-blocked.started:
	case <-time.After(testWait):
		t.Fatal("the sink did not receive the notice")
	}
	heard := &sink{heard: make(chan string, 2)}
	h.sink = heard
	h.restart()
	h.svc.sendConnectorNotices(h.ctx)
	h.svc.sendConnectorNotices(h.ctx)
	if len(heard.heard) != 1 || phone.tries.Load() != 1 {
		t.Fatalf("after restart: %d sink deliveries, %d device attempts, want one each", len(heard.heard), phone.tries.Load())
	}
	heard.expect(t, fmt.Sprintf("%s hears %q", h.ada.ID, "One MCP connection signed out. Check MCP connectors."))
}
