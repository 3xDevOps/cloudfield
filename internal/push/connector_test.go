package push

import (
	"fmt"
	"net/http"
	"testing"
	"time"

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
	warning := "MCP connector sign-in expires on " + c.RefreshExpiresAt.Format("2006-01-02 15:04 UTC")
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
	heard.expect(t, fmt.Sprintf("%s hears %q", h.ada.ID, "MCP connector sign-in expires on "+tokens.RefreshExpiresAt.Format("2006-01-02 15:04 UTC")))
	if owner.tries.Load() != 2 {
		t.Fatal("pushed with device notices off")
	}
	if err := h.db.PutNotifyPrefs(h.ctx, h.ada.ID, store.NotifyPrefs{Push: true, Level: "blockers"}); err != nil {
		t.Fatal(err)
	}
	h.clock.advance(7 * day)
	h.svc.sendConnectorNotices(h.ctx)
	owner.expect(t, notification{Title: "MCP connector", Body: "Signed out. Sign in again", Notice: true})
	heard.expect(t, fmt.Sprintf("%s hears %q", h.ada.ID, "Signed out. Sign in again"))
	h.svc.sendConnectorNotices(h.ctx)
	if owner.tries.Load() != 3 || len(heard.heard) != 0 || other.tries.Load() != 0 {
		t.Fatal("sent duplicate or cross-member notices")
	}
}
