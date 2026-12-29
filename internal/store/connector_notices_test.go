package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestConnectorRenewalAcrossUpgradeAndRestart(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, 226)
	const day = 24 * time.Hour
	start := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at, launch_prompts)
			VALUES ('m1', 'Ada', '', '#e6194b', 'admin', 1, 'ask');
		INSERT INTO connectors (id, member_id, client_id, client_name, redirect_host, resource, created_at,
			access_hash, access_expires_at, refresh_hash, refresh_expires_at)
			VALUES ('con-1', 'm1', 'client', 'Test client', 'example.test', 'https://example.test/mcp', ?1,
			'a', ?2, 'r', ?3)`, start.UnixNano(), start.Add(time.Hour).UnixNano(), start.Add(30*day).UnixNano()); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	pending := func(at time.Time, want int) []*ConnectorNotice {
		t.Helper()
		got, noticeErr := db.PendingConnectorNotices(ctx, at)
		if noticeErr != nil || len(got) != want {
			t.Fatalf("notices at %s = %d, %v, want %d", at, len(got), noticeErr, want)
		}
		return got
	}
	pending(start.Add(23*day-time.Second), 0)
	first := pending(start.Add(23*day), 1)[0]
	if first.SignedOut || first.Member != "m1" || !first.At.Equal(start.Add(30*day)) {
		t.Fatalf("warning = %+v", first)
	}
	for _, push := range []bool{false, true} {
		if ok, claimErr := db.SetConnectorNoticeDone(ctx, first, push, true, start.Add(23*day)); claimErr != nil || !ok {
			t.Fatalf("claim warning = %v, %v", ok, claimErr)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if choice, readErr := db.LaunchPrompts(ctx, "m1"); readErr != nil || choice != domain.PermissionPromptsAsk {
		t.Fatalf("saved launch choice after upgrade and restart = %q, %v", choice, readErr)
	}
	now := start.Add(29 * day)
	pending(now, 0)
	c, err := db.ConnectorByRefresh(ctx, "r", now)
	if err != nil || c.ID != "con-1" {
		t.Fatalf("grant after update and restart = %+v, %v", c, err)
	}
	next := ConnectorTokens{Access: "b", AccessExpiresAt: now.Add(time.Hour), Refresh: "s", RefreshExpiresAt: now.Add(30 * day)}
	if err = db.RotateConnector(ctx, c.ID, "r", next, now); err != nil {
		t.Fatal(err)
	}
	if ok, claimErr := db.SetConnectorNoticeDone(ctx, first, true, true, now); ok || claimErr != nil {
		t.Fatalf("claimed old deadline after renewal = %v, %v", ok, claimErr)
	}
	pending(start.Add(31*day), 0)
	if _, err = db.ConnectorByRefresh(ctx, "s", start.Add(31*day)); err != nil {
		t.Fatalf("renewal unavailable after 30 days: %v", err)
	}
	if got := pending(start.Add(52*day), 1)[0]; got.SignedOut || !got.At.Equal(next.RefreshExpiresAt) || got.PushDone || got.SinkDone {
		t.Fatalf("renewed warning = %+v", got)
	}
	lost := pending(next.RefreshExpiresAt, 1)[0]
	if !lost.SignedOut || lost.ID != c.ID {
		t.Fatalf("sign-out = %+v", lost)
	}
	if _, err = db.GetConnector(ctx, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired grant retained: %v", err)
	}
	var count int
	if err = db.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM connector_rotated_tokens").Scan(&count); err != nil || count != 0 {
		t.Fatalf("retained rotated tokens = %d, %v", count, err)
	}
	pending(next.RefreshExpiresAt.Add(30*day), 0)
	if rows, err := db.ListConnectorSignOuts(ctx, "m1", next.RefreshExpiresAt.Add(30*day)); err != nil || len(rows) != 0 {
		t.Fatalf("sign-out after retention = %+v, %v", rows, err)
	}
}

func TestConnectorNoticeSkipsRevokedDevice(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	m := edgeMemberWithIdentity(t, db, "42")
	device := newDevice(t, m, "42", domain.DeviceRegistered)
	if err := db.RegisterDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	c := &Connector{Member: m.ID, Device: device.ID, CreatedAt: now}
	if err := db.CreateConnector(ctx, c, ConnectorTokens{Access: "a", AccessExpiresAt: now.Add(time.Minute),
		Refresh: "r", RefreshExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	due, err := db.PendingConnectorNotices(ctx, now)
	if err != nil || len(due) != 1 {
		t.Fatalf("before revoke = %+v, %v", due, err)
	}
	if holds, holdErr := db.SleepHolds(ctx, now); holdErr != nil || len(holds) != 1 || holds[0] != "1 connectors" {
		t.Fatalf("sleep holds before revoke = %q, %v", holds, holdErr)
	}
	if err = db.RevokeDevice(ctx, device.ID, ""); err != nil {
		t.Fatal(err)
	}
	if holds, holdErr := db.SleepHolds(ctx, now); holdErr != nil || len(holds) != 0 {
		t.Fatalf("sleep holds after revoke = %q, %v", holds, holdErr)
	}
	if ok, err := db.SetConnectorNoticeDone(ctx, due[0], true, true, now); ok || err != nil {
		t.Fatalf("claimed revoked grant = %v, %v", ok, err)
	}
	if live, err := db.ListConnectors(ctx, m.ID, now); err != nil || len(live) != 0 {
		t.Fatalf("live after revoke = %+v, %v", live, err)
	}
	for _, at := range []time.Time{now, c.RefreshExpiresAt} {
		if notices, err := db.PendingConnectorNotices(ctx, at); err != nil || len(notices) != 0 {
			t.Fatalf("notices after revoke = %+v, %v", notices, err)
		}
	}
}
