package connection

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func activeConnection(t *testing.T) (*SignIns, *store.DB, domain.Connection, domain.ConnectionMember) {
	t.Helper()
	ctx, dir := t.Context(), t.TempDir()
	db, err := storetest.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	admin := &domain.Member{DisplayName: "Test", Role: domain.RoleSuperAdmin}
	if err = db.CreateMember(ctx, admin); err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConnection(ctx, admin.ID, domain.ConnectionConfig{
		Label: "Catalog", Transport: "http", AuthKind: "bearer", Endpoint: testOrigin + "/mcp",
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenSignIns(ctx, dir, db, func(context.Context, domain.MemberID, domain.Connection, func(context.Context) error, mcp.Transport) ([]Tool, error) {
		return []Tool{{Name: "read", Pin: digest("read")}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	m, err := s.Token(ctx, Person{Member: admin.ID, Device: "test"}, c.ID, c.Generation, "", "sample-first", allow)
	if err != nil {
		t.Fatal(err)
	}
	return s, db, c, m
}

func TestConnectionConfigureMissingSecretPreservesGeneration(t *testing.T) {
	s, db, c, m := activeConnection(t)
	ctx := t.Context()
	for _, method := range []string{"client_secret_post", "client_secret_basic"} {
		o := OAuthConfig{
			ClientMode: "registered", ClientID: "sample", AuthMethod: method,
			Issuer: testOrigin, AuthorizationEndpoint: testOrigin + "/authorize", TokenEndpoint: testOrigin + "/token",
		}
		cfg := c.ConnectionConfig
		cfg.AuthKind, cfg.OAuthMode, cfg.OAuthDigest = "oauth", o.ClientMode, OAuthDigest(o)
		_, err := s.Configure(ctx, cfg.Endpoint, o, "", cfg.Disabled, func() (domain.Connection, error) {
			return db.UpdateConnection(ctx, m.MemberID, c.ID, c.Generation, cfg)
		})
		var refusal *AuthError
		if !errors.As(err, &refusal) || refusal.Code != "invalid_client" {
			t.Fatal(method, err)
		}
		if got, err := db.GetConnection(ctx, m.MemberID, c.ID); err != nil || got != c {
			t.Fatal(method, got, err)
		}
		if got, err := db.GetConnectionMember(ctx, m.MemberID, c.ID, c.Generation); err != nil || got != m {
			t.Fatal(method, got, err)
		}
		if r, err := s.credential(ctx, m, ""); err != nil || r.Access != "sample-first" {
			t.Fatal(method, "saved credential", err)
		}
	}
}

func TestConnectionActivationRechecksAccessAfterWait(t *testing.T) {
	ctx := t.Context()
	db := fakeStore("bearer")
	s, err := OpenSignIns(ctx, t.TempDir(), db, testProbe)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	checked := make(chan struct{})
	done := make(chan error, 1)
	var revoked atomic.Bool
	p := Person{Member: "member", Device: "test"}
	go func() {
		checks := 0
		_, err := s.Token(ctx, p, "one", 1, "", "sample", func(context.Context) error {
			if revoked.Load() {
				return errChanged
			}
			checks++
			if checks == 2 {
				s.mu.Lock()
				close(checked)
			}
			return nil
		})
		done <- err
	}()
	select {
	case <-checked:
		revoked.Store(true)
		s.mu.Unlock()
	case err := <-done:
		t.Fatal("expected post-probe check", err)
	case <-time.After(5 * time.Second):
		t.Fatal("post-probe check timed out")
	}
	if err := <-done; !errors.Is(err, errChanged) {
		t.Fatal("activation", err)
	}
	if m, err := db.GetConnectionMember(ctx, p.Member, "one", 1); err != nil || m.Epoch != "" {
		t.Fatal(m, err)
	}
	if entries, err := os.ReadDir(s.directory.Name()); err != nil || len(entries) != 0 {
		t.Fatal("member files", len(entries), err)
	}
}

func TestConnectionActivationPublishFailureReportsCommittedState(t *testing.T) {
	s, db, c, m := activeConnection(t)
	ctx := t.Context()
	p := Person{Member: m.MemberID, Device: "test"}
	params := protocol.ConnectionSignInParams{ConnectionID: c.ID, Generation: c.Generation, Epoch: m.Epoch, Token: "sample-next"}
	s.probe = func(context.Context, domain.MemberID, domain.Connection, func(context.Context) error, mcp.Transport) ([]Tool, error) {
		tool := Tool{Name: "duplicate", Pin: digest("duplicate")}
		return []Tool{tool, tool}, nil
	}
	result, err := s.Handle(ctx, p, protocol.MethodConnectionSignInToken, params, allow)
	if err == nil || result.Epoch != "" || result.Status != "" {
		t.Fatal(result.Status, err)
	}
	if got, err := db.GetConnectionMember(ctx, p.Member, c.ID, c.Generation); err != nil || got != m {
		t.Fatal(got, err)
	}
	if tools, err := db.ListConnectionTools(ctx, p.Member, m); err != nil || len(tools) != 1 || tools[0].Name != "read" {
		t.Fatal(tools, err)
	}
	if r, err := s.credential(ctx, m, ""); err != nil || r.Access != "sample-first" {
		t.Fatal("saved credential", err)
	}
	if files, err := os.ReadDir(s.directory.Name()); err != nil || len(files) != 1 || files[0].Name() != memberFile(m) {
		t.Fatal("member files", len(files), err)
	}
}

func TestConnectionActivationReportsEpochDuringCleanup(t *testing.T) {
	s, db, c, m := activeConnection(t)
	ctx := t.Context()
	old := s.path(memberFile(m))
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(old, "busy"), 0700); err != nil {
		t.Fatal(err)
	}
	params := protocol.ConnectionSignInParams{ConnectionID: c.ID, Generation: c.Generation, Epoch: m.Epoch, Token: "sample-next"}
	result, err := s.Handle(ctx, Person{Member: m.MemberID, Device: "test"}, protocol.MethodConnectionSignInToken, params, allow)
	if err != nil || result.Status != "active" || result.Epoch == "" || result.Epoch == m.Epoch {
		t.Fatal(result.Status, err)
	}
	next, err := db.GetConnectionMember(ctx, m.MemberID, c.ID, c.Generation)
	if err != nil || next.Epoch != result.Epoch || next.State != result.Status {
		t.Fatal(next, err)
	}
	if r, err := s.credential(ctx, next, ""); err != nil || r.Access != "sample-next" {
		t.Fatal("current credential", err)
	}
	if err := os.Remove(filepath.Join(old, "busy")); err != nil {
		t.Fatal(err)
	}
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("retired file", err)
	}
}
