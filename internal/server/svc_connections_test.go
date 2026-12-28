package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/connection"
	"github.com/cloudfield-ai/cloudfield/internal/connection/connectiontest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func TestConnectionServicePurgesExpiredReviewText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, dir := t.Context(), t.TempDir()
		path := filepath.Join(dir, "state.db")
		db, err := storetest.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		raw, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = raw.Close() })
		admin := &domain.Member{DisplayName: "Reviewer", Role: domain.RoleSuperAdmin}
		if err = db.CreateMember(ctx, admin); err != nil {
			t.Fatal(err)
		}
		c, err := db.CreateConnection(ctx, admin.ID, domain.ConnectionConfig{
			Label: "Catalog", Transport: "http", Endpoint: "https://catalog.example/mcp", AuthKind: "none",
		})
		if err != nil {
			t.Fatal(err)
		}
		m, err := db.SignInConnection(ctx, admin.ID, c.ID, c.Generation, "", "test-epoch")
		if err != nil {
			t.Fatal(err)
		}
		var tools []domain.ConnectionTool
		for _, name := range []string{"first", "second", "third"} {
			pin := fmt.Sprintf("%x", sha256.Sum256([]byte(`{"name":"`+name+`"}`)))
			tools = append(tools, domain.ConnectionTool{Name: name, Pin: pin})
		}
		m, err = db.ReplaceConnectionTools(ctx, admin.ID, m, tools)
		if err != nil {
			t.Fatal(err)
		}
		targets, err := db.ListConnectionTools(ctx, admin.ID, m)
		if err != nil || len(targets) != 3 {
			t.Fatalf("listed %d tools: %v", len(targets), err)
		}
		var requested chan<- struct{}
		share := func(target domain.ConnectionTarget) {
			t.Helper()
			descriptor := []byte(`{"name":"` + target.Name + `"}`)
			if _, err := db.RequestConnectionReview(ctx, admin.ID, m, target, descriptor, []domain.MemberID{admin.ID}); err != nil {
				t.Fatal(err)
			}
			if requested != nil {
				requested <- struct{}{}
				synctest.Wait()
			}
		}
		for _, target := range targets {
			share(target)
			time.Sleep(time.Minute)
		}
		stored := func(want int) {
			t.Helper()
			var count int
			if err := raw.QueryRow(`SELECT count(descriptor) FROM connection_review_requests`).Scan(&count); err != nil || count != want {
				t.Fatalf("stored %d descriptors, want %d: %v", count, want, err)
			}
		}
		start := func() Service {
			t.Helper()
			for _, b := range serviceBuilders {
				if b.name != "connections" {
					continue
				}
				ssh := &sshd.Config{}
				svc, err := b.build(Deps{Config: Config{AssistantConnections: true}, DataDir: dir, Store: db, Runtime: struct{ runtime.Runtime }{}, SSH: ssh})
				if err != nil || svc == nil {
					t.Fatalf("build service: %v", err)
				}
				t.Cleanup(func() { _ = svc.Close() })
				requested = ssh.Services.Connections.ReviewRequested
				if cap(requested) != 1 {
					t.Fatal("expected a single pending expiry signal")
				}
				setup, cancel := context.WithCancel(ctx)
				defer cancel()
				if err := svc.Start(setup); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				return svc
			}
			t.Fatal("expected the connections service")
			return nil
		}
		time.Sleep(24*time.Hour - 3*time.Minute)
		stored(3)
		svc := start()
		stored(2)
		time.Sleep(time.Minute)
		synctest.Wait()
		stored(1)
		if err := svc.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		stored(1)
		svc = start()
		stored(0)
		time.Sleep(24*time.Hour + 7*time.Second)
		stored(0)
		for _, target := range targets[:2] {
			share(target)
			time.Sleep(24*time.Hour - time.Nanosecond)
			stored(1)
			time.Sleep(time.Nanosecond)
			synctest.Wait()
			stored(0)
			time.Sleep(13 * time.Second)
		}
		share(targets[2])
		if err := svc.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(24 * time.Hour)
		stored(1)
		start()
		stored(0)
	})
}

func TestConnectionProbeChecksAdmissionAndListsOneAccount(t *testing.T) {
	catalog := connectiontest.NewCatalog()
	srv := httptest.NewTLSServer(catalog)
	defer srv.Close()
	runtime := &connectionRuntime{}
	c := domain.Connection{ConnectionConfig: domain.ConnectionConfig{Transport: "http", Endpoint: srv.URL}}
	transport := &mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: srv.Client(), DisableStandaloneSSE: true, MaxRetries: -1}
	denied := errors.New("inactive member")
	_, err := runtime.probe(t.Context(), "reader", c, func(context.Context) error { return denied }, transport)
	if !errors.Is(err, denied) || catalog.Count("", "initialize") != 0 {
		t.Fatalf("admission: %v", err)
	}
	tools, err := runtime.probe(t.Context(), "reader", c, func(context.Context) error { return nil }, transport)
	if err != nil || len(tools) != 2 || tools[0].Name != "list_books" || tools[1].Name != "reserve_book" || catalog.Count("", "tools/list") != 1 {
		t.Fatalf("tools: %+v %v", tools, err)
	}
}

type cleanupRuntime struct {
	runtime.Runtime
	owners []string
}

func (r *cleanupRuntime) SweepConnections(_ context.Context, owner string) error {
	r.owners = append(r.owners, owner)
	return nil
}

func TestConnectionsDisabledCleansPriorRuntimeOnly(t *testing.T) {
	dir := t.TempDir()
	db, err := storetest.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	live, err := connection.OpenSignIns(t.Context(), dir, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close() }()
	rt := &cleanupRuntime{}
	ssh := &sshd.Config{}
	for _, b := range serviceBuilders {
		if b.name != "connections" {
			continue
		}
		busy, err := b.build(Deps{DataDir: dir, Runtime: rt, SSH: ssh})
		if err != nil {
			t.Fatal(err)
		}
		if busy != nil {
			if err = busy.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err = busy.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if len(rt.owners) != 0 {
			t.Fatal("cleanup requires exclusive directory ownership")
		}
		if err = live.Close(); err != nil {
			t.Fatal(err)
		}
		svc, err := b.build(Deps{DataDir: dir, Runtime: rt, SSH: ssh})
		if err != nil || svc == nil {
			t.Fatalf("expected cleanup, got %T, %v", svc, err)
		}
		if err := svc.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := svc.Close(); err != nil {
			t.Fatal(err)
		}
		if len(rt.owners) != 1 || rt.owners[0] == "" || ssh.Services.Connections != nil || ssh.ConnectionSignIn != nil {
			t.Fatalf("expected one cleanup for the previous runtime, owners %v", rt.owners)
		}
		return
	}
	t.Fatal("expected a connections builder")
}

func TestConnectionsOptionDefaultsOff(t *testing.T) {
	dir := t.TempDir()
	ssh := &sshd.Config{}
	for _, b := range serviceBuilders {
		if b.name != "connections" {
			continue
		}
		svc, err := b.build(Deps{DataDir: dir, Runtime: struct{ runtime.Runtime }{}, SSH: ssh})
		if err != nil || svc != nil || ssh.Services.Connections != nil || ssh.ConnectionSignIn != nil || ssh.ConnectionAccess != nil {
			t.Fatalf("expected no connection service or handlers, got %T, %v", svc, err)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatalf("expected an empty directory, got %v, %v", entries, err)
		}
		return
	}
	t.Fatal("expected a connections builder")
}
