package connection

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type testStore struct {
	mu      sync.Mutex
	configs map[string]domain.Connection
	members map[owner]domain.ConnectionMember
}

func fakeStore(kind string) *testStore {
	s := &testStore{configs: make(map[string]domain.Connection), members: make(map[owner]domain.ConnectionMember)}
	for _, id := range []string{"one", "two"} {
		s.configs[id] = domain.Connection{ID: id, Generation: 1, ConnectionConfig: domain.ConnectionConfig{Transport: "http", Endpoint: testOrigin + "/mcp", AuthKind: kind}}
	}
	return s
}

var errChanged = errors.New("binding changed")

func (s *testStore) GetConnection(ctx context.Context, actor domain.MemberID, id string) (domain.Connection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.configs[id]
	if !ok {
		return c, errChanged
	}
	return c, nil
}

func (s *testStore) GetConnectionMember(ctx context.Context, actor domain.MemberID, id string, g int64) (domain.ConnectionMember, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.members[owner{actor, id}]
	if s.configs[id].Generation != g {
		return m, errChanged
	}
	return m, nil
}

func (s *testStore) SignInConnection(ctx context.Context, actor domain.MemberID, id string, g int64, old, epoch string, tools ...domain.ConnectionTool) (domain.ConnectionMember, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := owner{actor, id}
	m := s.members[k]
	if s.configs[id].Generation != g || s.configs[id].Disabled || m.Epoch != old {
		return m, errChanged
	}
	m = domain.ConnectionMember{MemberID: actor, ConnectionID: id, Generation: g, Epoch: epoch, State: "active", ListRevision: 1}
	s.members[k] = m
	return m, nil
}

func (s *testStore) SignOutConnection(ctx context.Context, actor domain.MemberID, id, old string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := owner{actor, id}
	if s.members[k].Epoch != old {
		return errChanged
	}
	delete(s.members, k)
	return nil
}

func (s *testStore) ConnectionNeedsSignIn(ctx context.Context, actor domain.MemberID, m domain.ConnectionMember) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := owner{actor, m.ConnectionID}
	if s.members[k].Epoch != m.Epoch {
		return errChanged
	}
	m.State = "needs_signin"
	s.members[k] = m
	return nil
}

func (s *testStore) ConnectionFiles(context.Context) ([]domain.Connection, []domain.ConnectionMember, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cs []domain.Connection
	var ms []domain.ConnectionMember
	for _, c := range s.configs {
		cs = append(cs, c)
	}
	for _, m := range s.members {
		ms = append(ms, m)
	}
	return cs, ms, nil
}

func testProbe(context.Context, domain.MemberID, domain.Connection, func(context.Context) error, mcp.Transport) ([]Tool, error) {
	return []Tool{{Name: "read", Pin: "pin"}}, nil
}

func allow(context.Context) error { return nil }

func TestConnectionSecretLifecycle(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	store := fakeStore("bearer")
	open := func() *SignIns {
		s, err := OpenSignIns(ctx, dir, store, testProbe)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s := open()
	if _, err := OpenSignIns(ctx, dir, store, testProbe); err == nil {
		t.Fatal("exclusive owner")
	}
	a := Person{Member: "test-a", Device: "laptop"}
	b := Person{Member: "test-b", Device: "phone"}
	save := func(p Person, id, epoch string) domain.ConnectionMember {
		m, err := s.Token(ctx, p, id, 1, epoch, "test-"+string(p.Member), allow)
		if err != nil || m.State != "active" || m.Epoch == epoch {
			t.Fatal(m, err)
		}
		return m
	}
	for _, token := range []string{"", "a b", "a\r\nb", "a\x00b", "a=b"} {
		if _, err := s.Token(ctx, a, "one", 1, "", token, allow); err == nil {
			t.Fatal("accepted invalid header")
		}
	}
	old := save(a, "one", "")
	m := save(a, "one", old.Epoch)
	if _, err := s.Token(ctx, a, "one", 1, old.Epoch, "sample", allow); err == nil {
		t.Fatal("old epoch")
	}
	save(a, "two", "")
	other := save(b, "one", "")
	if _, err := s.Transport(ctx, old, false); err == nil {
		t.Fatal("old transport")
	}
	if _, err := s.signOut(ctx, a, "one", other.Epoch); err == nil {
		t.Fatal("wrong member")
	}
	if _, err := s.signOut(ctx, a, "one", m.Epoch); err != nil {
		t.Fatal(err)
	}
	count := func(want int) {
		t.Helper()
		files := 0
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path != dir && info.Mode().Perm() != 0700 {
					t.Error(info.Mode())
				}
			} else {
				if info.Mode().Perm() != 0600 {
					t.Error(info.Mode())
				}
				files++
			}
			return nil
		})
		if err != nil || files != want {
			t.Fatal(files, want, err)
		}
	}
	count(2)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "connections", ".interrupted"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	s = open()
	count(2)
	delete(store.members, owner{a.Member, "two"})
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	count(1)
	if _, err := s.Transport(ctx, other, false); err != nil {
		t.Fatal(err)
	}
	c := store.configs["one"]
	c.Disabled = true
	store.configs["one"] = c
	if err := s.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	count(0)
	if _, err := s.signOut(ctx, b, "one", other.Epoch); err != nil {
		t.Fatal(err)
	}
}

type cancelMemberLookup struct {
	*testStore
	cancel context.CancelFunc
}

func (s cancelMemberLookup) GetConnectionMember(ctx context.Context, _ domain.MemberID, _ string, _ int64) (domain.ConnectionMember, error) {
	s.cancel()
	<-ctx.Done()
	return domain.ConnectionMember{}, ctx.Err()
}

func TestConnectionCanceledMemberLookupKeepsGrant(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s, err := OpenSignIns(ctx, t.TempDir(), cancelMemberLookup{fakeStore("none"), cancel}, testProbe)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	_, _, err = s.Operation(ctx, domain.ConnectionMember{ConnectionID: "one", Generation: 1, MemberID: "reader", Epoch: "first"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled operation, got %v", err)
	}
}
