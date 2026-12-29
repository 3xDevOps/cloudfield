package edgestore

import (
	"context"
	"database/sql"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// reads are the exported Store methods that write nothing.
var reads = []string{
	"AccountAccess", "Close", "DeviceAuth", "Devices", "Egress", "HasIdentities", "ListAccounts",
	"ListServers", "OwnedBy", "Pairings", "PendingDeletions", "PendingDeviceAuth", "Ping", "ProvisionedOwner",
	"Recorded", "Server", "ServerAccess", "ServerBlocked", "ServerOwned", "SignInOrigins", "SignInsWithoutOrigin",
}

// writeHelpers take a write; with Close, they are the only code that uses
// the writer database.
var writeHelpers = []string{"writer", "exec", "begin"}

// TestEveryWriteHasAClass reads the package's source: every write helper
// call names one declared write, the write of the function it is in;
// every declared write is used; and every exported Store method is a
// declared write, calls one, or is listed in reads.
func TestEveryWriteHasAClass(t *testing.T) {
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}

	declared := map[string]string{}
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.VAR {
				continue
			}
			for _, spec := range g.Specs {
				v := spec.(*ast.ValueSpec)
				for i, value := range v.Values {
					lit, ok := value.(*ast.CompositeLit)
					if !ok || !isIdent(lit.Type, "write") {
						continue
					}
					declared[v.Names[i].Name] = writeName(t, lit)
				}
			}
		}
	}
	seen := map[string]string{}
	for v, name := range declared {
		if other, ok := seen[name]; ok {
			t.Errorf("%s and %s both declare the write %s", v, other, name)
		}
		seen[name] = v
	}

	used := map[string]bool{}
	writes := map[string]bool{}
	type method struct {
		name  string
		calls []string
	}
	var methods []method
	for _, f := range files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			helper := slices.Contains(writeHelpers, fn.Name.Name)
			usesDB := helper || fn.Name.Name == "Close"
			var calls []string
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.Ident:
					if name, ok := declared[n.Name]; ok {
						used[n.Name] = true
						if name != fn.Name.Name {
							t.Errorf("%s: %s uses %s, the write of %s", fset.Position(n.Pos()), fn.Name.Name, n.Name, name)
						}
					}
				case *ast.SelectorExpr:
					if isIdent(n.X, "s") && n.Sel.Name == "db" && !usesDB {
						t.Errorf("%s: %s uses the writer database outside the write helpers", fset.Position(n.Pos()), fn.Name.Name)
					}
				case *ast.CallExpr:
					sel, ok := n.Fun.(*ast.SelectorExpr)
					if !ok || !isIdent(sel.X, "s") {
						return true
					}
					calls = append(calls, sel.Sel.Name)
					if helper || !slices.Contains(writeHelpers, sel.Sel.Name) {
						return true
					}
					var refs []string
					for _, arg := range n.Args {
						ast.Inspect(arg, func(a ast.Node) bool {
							if id, ok := a.(*ast.Ident); ok && declared[id.Name] != "" {
								refs = append(refs, id.Name)
							}
							return true
						})
					}
					if len(refs) != 1 {
						t.Errorf("%s: %s calls s.%s with declared writes %v, want exactly one", fset.Position(n.Pos()), fn.Name.Name, sel.Sel.Name, refs)
					}
					writes[fn.Name.Name] = true
				}
				return true
			})
			if fn.Recv != nil && fn.Name.IsExported() && receiverIs(fn, "Store") {
				methods = append(methods, method{fn.Name.Name, calls})
			}
		}
	}
	for v := range declared {
		if !used[v] {
			t.Errorf("the write %s is declared and never used", v)
		}
	}
	for _, m := range methods {
		wrote := writes[m.name] || slices.ContainsFunc(m.calls, func(c string) bool { return writes[c] })
		read := slices.Contains(reads, m.name)
		switch {
		case wrote && read:
			t.Errorf("Store.%s writes and is listed in reads", m.name)
		case !wrote && !read:
			t.Errorf("Store.%s is neither a declared write nor listed in reads: declare its write in durability.go or list it in reads", m.name)
		}
	}
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

func receiverIs(fn *ast.FuncDecl, typ string) bool {
	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	return ok && isIdent(star.X, typ)
}

func writeName(t *testing.T, lit *ast.CompositeLit) string {
	t.Helper()
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok || !isIdent(kv.Key, "name") {
			continue
		}
		if b, ok := kv.Value.(*ast.BasicLit); ok {
			name, err := strconv.Unquote(b.Value)
			if err != nil {
				t.Fatal(err)
			}
			return name
		}
	}
	t.Fatalf("a write is declared without a literal name")
	return ""
}

// hold is one hold of the writer connection: the write's name and the
// connection's synchronous level for it, 1 NORMAL or 2 FULL.
type hold struct {
	name  string
	level int
}

// recordHolds makes s record each hold of its writer connection; take
// returns the holds since the last take.
func recordHolds(t *testing.T, s *Store) (take func() []hold) {
	var holds []hold
	s.writeHook = func(c *sql.Conn, name string) {
		var level int
		if err := c.QueryRowContext(context.Background(), `PRAGMA synchronous`).Scan(&level); err != nil {
			t.Errorf("%s: read PRAGMA synchronous: %v", name, err)
		}
		holds = append(holds, hold{name, level})
	}
	return func() []hold {
		h := holds
		holds = nil
		return h
	}
}

func newDeviceAuth(ctx context.Context, s *Store, name string) error {
	return s.CreateDeviceAuth(ctx, DeviceAuth{CodeHash: "code-" + name, UserCodeHash: "user-" + name, Label: "laptop",
		Key: "ssh-ed25519 AAAA", CreatedAt: testNow, ExpiresAt: testNow.Add(time.Hour)})
}

// An ordinary write commits at synchronous NORMAL, without an fsync.
func TestOrdinaryWritesCommitAtNormal(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	a := owner()
	claim(t, s, serverA, "alpha", a)
	id, err := s.SignIn(ctx, a, testNow)
	if err != nil {
		t.Fatal(err)
	}
	take := recordHolds(t, s)
	writes := []struct {
		name  string
		write func() error
	}{
		{"CreateDeviceAuth", func() error { return newDeviceAuth(ctx, s, "approved") }},
		{"DecideDeviceAuth approving", func() error { return s.DecideDeviceAuth(ctx, "user-approved", id, true, testNow) }},
		{"EnrollServer with a new name", func() error {
			_, _, _, err := s.EnrollServer(ctx, serverA, "renamed", edgeproto.PolicyAccount, testEnrollment, false)
			return err
		}},
	}
	for _, w := range writes {
		if err := w.write(); err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		holds := take()
		if len(holds) == 0 {
			t.Errorf("%s took no writer connection", w.name)
		}
		for _, h := range holds {
			if h.level != 1 {
				t.Errorf("%s committed %s at synchronous %d, want 1 (NORMAL)", w.name, h.name, h.level)
			}
		}
	}
}

// A write that takes access away commits at synchronous FULL, which
// fsyncs the WAL and every ordinary write before it.
func TestAccessRemovingWritesCommitAtFull(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	a := owner()
	claim(t, s, serverA, "alpha", a)
	id, err := s.SignIn(ctx, a, testNow)
	if err != nil {
		t.Fatal(err)
	}
	addDevice(t, s, id, "device", "device-token")
	if err := s.CreateSession(ctx, "session", "session-token", id, "", testNow, testNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"denied", "redeemed"} {
		if err := newDeviceAuth(ctx, s, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DecideDeviceAuth(ctx, "user-redeemed", id, true, testNow); err != nil {
		t.Fatal(err)
	}
	take := recordHolds(t, s)
	writes := []struct {
		name  string
		write func() error
	}{
		{"SignIn", func() error { _, err := s.SignIn(ctx, a, testNow.Add(time.Minute)); return err }},
		{"DecideDeviceAuth denying", func() error { return s.DecideDeviceAuth(ctx, "user-denied", id, false, testNow) }},
		{"RedeemDeviceAuth", func() error {
			_, err := s.RedeemDeviceAuth(ctx, "code-redeemed", Device{ID: "redeemed", TokenHash: "redeemed-token"}, true, testNow)
			return err
		}},
		{"DeleteSession", func() error { return s.DeleteSession(ctx, "session") }},
		{"DeleteDevice", func() error { return s.DeleteDevice(ctx, id, "device") }},
		{"EnrollServer with a new access policy", func() error {
			_, _, _, err := s.EnrollServer(ctx, serverA, "alpha", edgeproto.PolicyApprovedDevices, testEnrollment, false)
			return err
		}},
		{"RecordReach", func() error { return s.RecordReach(ctx, serverA, a) }},
		{"BlockServer", func() error { return s.BlockServer(ctx, serverB, testNow) }},
		{"UnblockServer", func() error { return s.UnblockServer(ctx, serverB) }},
		{"RecordSigning", func() error {
			_, err := s.RecordSigning(ctx, serverA, testNow)
			return err
		}},
		{"AcceptUnsigned", func() error { return s.AcceptUnsigned(ctx, serverA) }},
		{"DropOwner", func() error { return s.DropOwner(ctx, serverA) }},
		{"DeleteServer", func() error { return s.DeleteServer(ctx, serverA) }},
	}
	for _, w := range writes {
		if err := w.write(); err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		holds := take()
		if len(holds) == 0 {
			t.Errorf("%s took no writer connection", w.name)
		}
		for _, h := range holds {
			if h.level != 2 {
				t.Errorf("%s committed %s at synchronous %d, want 2 (FULL)", w.name, h.name, h.level)
			}
		}
	}
}

// TestSignInWriterHolds makes the store calls of a first `cloudfield
// login` from a browser with no edge session, in the order the service's
// handlers make them: start (apiDeviceStart), two pending polls and the
// collecting one (apiDeviceToken), GitHub sign-in (startSession), four
// signed-in pages (visitor), and the approval (pages.go). It takes the
// writer 11 times plus once per poll, and commits at synchronous FULL only
// SignIn, which can take a GitHub login from another account, and
// RedeemDeviceAuth, which spends the code. A write added to these, or
// made full, queues every sign-in behind more fsyncs on the one writer
// connection (#1975).
func TestSignInWriterHolds(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	take := recordHolds(t, s)
	now := testNow
	if err := newDeviceAuth(ctx, s, "login"); err != nil {
		t.Fatal(err)
	}
	const pendingPolls = 2
	for range pendingPolls {
		if _, err := s.PollDeviceAuth(ctx, "code-login", now); err != nil {
			t.Fatal(err)
		}
		now = now.Add(5 * time.Second)
	}
	id, err := s.SignIn(ctx, owner(), now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(ctx, "session", "session-token", id, "", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if _, err := s.UseSession(ctx, "session-token", "", now, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DecideDeviceAuth(ctx, "user-login", id, true, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PollDeviceAuth(ctx, "code-login", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemDeviceAuth(ctx, "code-login", Device{ID: "laptop", TokenHash: "laptop-token"}, true, now); err != nil {
		t.Fatal(err)
	}

	holds := take()
	var writes, full []string
	for _, h := range holds {
		writes = append(writes, h.name)
		if h.level == 2 {
			full = append(full, h.name)
		}
	}
	polls := pendingPolls + 1
	if limit := 11 + polls; len(writes) > limit {
		t.Errorf("a sign-in with %d polls took the writer %d times, want at most %d: %v", polls, len(writes), limit, writes)
	}
	if want := []string{"SignIn", "RedeemDeviceAuth"}; !slices.Equal(full, want) {
		t.Errorf("a sign-in committed %v at synchronous FULL, want only %v; all writes: %v", full, want, writes)
	}
}

// A full write leaves the writer connection at synchronous NORMAL.
func TestFullWriteResetsSync(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	if _, err := s.SignIn(ctx, owner(), testNow); err != nil {
		t.Fatal(err)
	}
	var level int
	if err := s.db.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&level); err != nil {
		t.Fatal(err)
	}
	if level != 1 {
		t.Fatalf("PRAGMA synchronous on the writer after SignIn = %d, want 1 (NORMAL)", level)
	}
}
