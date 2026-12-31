package assistant

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestInstallReadFailureLeavesOrdinaryApprovalsInStatus(t *testing.T) {
	ctx, w := t.Context(), newIdleWorld(t)
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "install.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	op := environmentOperation{
		InstallAuthority: InstallAuthority{"cluster", "team", "editor", w.member, 4, 3, 2},
		ID:               InstallCardPrefix + "pending", Draft: "draft", Action: "install", Package: "example",
		Version: "1", Digest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix(),
	}
	op.ArgumentDigest = op.argumentDigest()
	records, _ := installFixture(t, db, op)
	var unavailable bool
	const private = "private provider response"
	installs, err := NewEnvironmentInstalls(ctx, db, func(ctx context.Context, tx *sql.Tx, actor domain.MemberID) (InstallAccess, error) {
		if unavailable {
			return InstallAccess{}, errors.New(private)
		}
		return records.current(ctx, tx, actor)
	})
	if err != nil {
		t.Fatal(err)
	}
	w.configure = func(cfg *Config) { cfg.Sandbox, cfg.Installs = true, installs }
	w.boot()
	card := protocol.AssistantConfirmation{Method: protocol.MethodRunKill, Params: json.RawMessage(`{"run_id":"run-1"}`), Summary: "Stop session run-1"}
	if _, _, err = w.svc.raise(ctx, w.svc.member(w.member), &card, Door(""), true); err != nil {
		t.Fatal(err)
	}
	unavailable = true
	var logs bytes.Buffer
	var mu sync.Mutex
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(lockedWriter{&mu, &logs}, nil)))
	status, err := w.svc.Status(ctx, w.member)
	slog.SetDefault(prev)
	if err != nil || len(status.Confirmations) != 1 || status.Confirmations[0].ID != card.ID ||
		status.Confirmations[0].State != protocol.AssistantCardPending || status.Error != "" {
		t.Fatalf("expected the ordinary pending approval alone, got %d cards, %v", len(status.Confirmations), err)
	}
	mu.Lock()
	logged := logs.String()
	mu.Unlock()
	if !strings.Contains(logged, "environment install cards unavailable") || strings.Contains(logged, private) {
		t.Fatal("missing or unsafe install diagnostic")
	}
	unavailable = false
	status, err = w.svc.Status(ctx, w.member)
	if err != nil || len(status.Confirmations) != 2 || status.Confirmations[0].ID != card.ID || status.Confirmations[1].ID != op.ID {
		t.Fatalf("expected both approvals after recovery, got %d cards, %v", len(status.Confirmations), err)
	}
}
