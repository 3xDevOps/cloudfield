package edgetest

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
)

// stormServer is one claimed server of a restart storm: its key, its
// owner and the directory it pushes, as the edge stores them.
type stormServer struct {
	signer  ssh.Signer
	id      string
	name    string
	owner   edgeproto.Account
	entries []edgeproto.DirectoryEntry
}

// seedStorm writes n claimed servers, each with an owner and five member
// entries, straight into the edge's database in one transaction: through
// the store's methods it would take 3n commits.
func seedStorm(t *testing.T, path string, n int) []stormServer {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck // test seed
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	out := make([]stormServer, n)
	for i := range out {
		seed := sha256.Sum256([]byte("storm-server-" + strconv.Itoa(i)))
		signer, err := ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(seed[:]))
		if err != nil {
			t.Fatal(err)
		}
		s := stormServer{signer: signer, id: edgeproto.ServerID(signer.PublicKey()), name: "storm-" + strconv.Itoa(i),
			owner: edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: strconv.Itoa(5_000_000 + i), Login: "storm" + strconv.Itoa(i)}}
		s.entries = []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryMember, Provider: s.owner.Provider, Subject: s.owner.Subject, Role: "admin"}}
		for j := range 4 {
			s.entries = append(s.entries, edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: edgeproto.ProviderGitHub,
				Subject: strconv.Itoa(6_000_000 + 4*i + j), Role: "collaborator"})
		}
		var account int64
		if err := tx.QueryRow(`INSERT INTO accounts (public_id, provider, subject, email, login, name, created_at, identity_at)
			VALUES (?, ?, ?, '', ?, '', 0, 0) RETURNING id`, "storm-account-"+strconv.Itoa(i), s.owner.Provider, s.owner.Subject, s.owner.Login).
			Scan(&account); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO servers (id, name, kind, access_policy, owner_type, owner_account_id, claimed_at)
			VALUES (?, ?, 'self-hosted', ?, 'account', ?, 0)`, s.id, s.name, edgeproto.PolicyAccount, account); err != nil {
			t.Fatal(err)
		}
		for _, e := range s.entries {
			if _, err := tx.Exec(`INSERT INTO directory_entries (server_id, kind, provider, subject, login, email, role, expires_at)
				VALUES (?, ?, ?, ?, ?, '', ?, 0)`, s.id, e.Kind, e.Provider, e.Subject, e.Login, e.Role); err != nil {
				t.Fatal(err)
			}
		}
		out[i] = s
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return out
}

// stormSession is s's control connection as the agent holds it
// (internal/edge/agent/session.go): the challenge, a signed hello, ready,
// then its owner (OwnerTransferred, answered by the edge) and its
// directory. It reports on enrolled once the owner's answer came, then
// answers pings until the edge drains it, and counts in closed a control
// channel that ends any other way.
func stormSession(ctx context.Context, h *harness, s stormServer, enrolled chan<- error, closed *atomic.Int32) {
	host := strings.TrimPrefix(h.relayURL, "http://")
	c, _, err := websocket.Dial(ctx, "ws://"+h.backAddr+edgeproto.PathServerControl, &websocket.DialOptions{Host: host})
	if err != nil {
		enrolled <- fmt.Errorf("%s: dial: %w", s.name, err)
		return
	}
	defer c.CloseNow() //nolint:errcheck // the session's end
	c.SetReadLimit(edgeproto.MaxControlMessageSize)
	read := func() (edgeproto.Message, error) {
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return nil, err
			}
			m, err := edgeproto.DecodeControl(data)
			if !errors.Is(err, edgeproto.ErrUnknownMessage) {
				return m, err
			}
		}
	}
	send := func(m edgeproto.Message) error {
		data, err := edgeproto.EncodeControl(m)
		if err != nil {
			return err
		}
		return c.Write(ctx, websocket.MessageText, data)
	}
	handshake := func() error {
		m, err := read()
		if err != nil {
			return fmt.Errorf("read challenge: %w", err)
		}
		ch, ok := m.(edgeproto.Challenge)
		if !ok {
			return fmt.Errorf("edge sent %T, want a challenge", m)
		}
		sig, err := edgeproto.SignEnrollment(s.signer, h.relayURL, ch.Nonce)
		if err != nil {
			return err
		}
		if err = send(edgeproto.Hello{Version: min(edgeproto.Version, ch.Version), HostKey: s.signer.PublicKey().Marshal(), Signature: sig,
			AgentVersion: "v0.0.0-storm", Name: s.name, AccessPolicy: edgeproto.PolicyAccount, NoticeNonce: make([]byte, edgeproto.NonceSize)}); err != nil {
			return err
		}
		if m, err = read(); err != nil {
			return fmt.Errorf("read ready: %w", err)
		}
		if ready, ok := m.(edgeproto.Ready); !ok || ready.State != edgeproto.StateClaimed {
			return fmt.Errorf("edge sent %T %+v, want ready and claimed", m, m)
		}
		transfer := edgeproto.OwnerTransferred{ID: edgeproto.NewConnID(), Owner: edgeproto.AccountPrincipal(s.owner)}
		if err = send(transfer); err != nil {
			return err
		}
		if err = send(edgeproto.Directory{Entries: s.entries}); err != nil {
			return err
		}
		for {
			if m, err = read(); err != nil {
				return fmt.Errorf("read the owner's answer: %w", err)
			}
			if res, ok := m.(edgeproto.OwnerTransferResult); ok && res.ID == transfer.ID {
				if res.Error != "" {
					return fmt.Errorf("owner refused: %s", res.Error)
				}
				return nil
			}
		}
	}
	if err := handshake(); err != nil {
		enrolled <- fmt.Errorf("%s: %w", s.name, err)
		return
	}
	enrolled <- nil
	for {
		m, err := read()
		if err != nil {
			if ctx.Err() == nil {
				closed.Add(1)
			}
			return
		}
		switch m.(type) {
		case edgeproto.Ping:
			_ = send(edgeproto.Pong{})
		case edgeproto.Drain:
			return
		}
	}
}

// storedDirectories is the relay's view of the edge's account service,
// telling stored the id of every server whose directory push it stored.
type storedDirectories struct {
	relay.Directory
	stored chan<- string
}

func (d storedDirectories) ReplaceDirectory(ctx context.Context, serverID string, entries []edgeproto.DirectoryEntry) error {
	err := d.Directory.ReplaceDirectory(ctx, serverID, entries)
	if err == nil {
		select {
		case d.stored <- serverID:
		default:
		}
	}
	return err
}

// TestStormUnchangedReconnects restarts the edge under 400 claimed servers
// that changed nothing, and holds the database's write lock from outside
// while they all reconnect at once, sending what the agent sends, the
// directory in the order it was stored: every one is back and has its
// directory push stored while the lock is still held, no control channel
// closes, and the edge commits nothing. A reconnect that needed a write
// would wait for the lock and fail at the 5 s busy timeout, so none would
// be back.
func TestStormUnchangedReconnects(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.edgeDir, "edge.db")
	servers := seedStorm(t, path, 400)
	stored := make(chan string, 2*len(servers))
	h.directory = func(d relay.Directory) relay.Directory { return storedDirectories{d, stored} }
	h.stopEdge()
	h.startEdge()

	watch, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close() //nolint:errcheck // test handle
	watchConn, err := watch.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer watchConn.Close() //nolint:errcheck // test handle
	dataVersion := func() int64 {
		var v int64
		if verr := watchConn.QueryRowContext(context.Background(), `PRAGMA data_version`).Scan(&v); verr != nil {
			t.Fatal(verr)
		}
		return v
	}
	before := dataVersion()

	lockDB, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer lockDB.Close() //nolint:errcheck // test handle
	lock, err := lockDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close() //nolint:errcheck // test handle
	if _, err := lock.ExecContext(context.Background(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	held := true
	release := func() {
		if held {
			held = false
			if _, err := lock.ExecContext(context.Background(), `ROLLBACK`); err != nil {
				t.Error(err)
			}
		}
	}
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	enrolled := make(chan error, len(servers))
	var closed atomic.Int32
	var sessions sync.WaitGroup
	gate := time.Now()
	for _, s := range servers {
		sessions.Go(func() { stormSession(ctx, h, s, enrolled, &closed) })
	}
	deadline := time.NewTimer(waitTimeout)
	defer deadline.Stop()
	back, failed := 0, 0
	for back+failed < len(servers) {
		select {
		case err := <-enrolled:
			if err != nil {
				if failed++; failed <= 3 {
					t.Error(err)
				}
				continue
			}
			back++
		case <-deadline.C:
			t.Fatalf("%d of %d servers back within %v of reconnecting while the write lock was held, %d failed", back, len(servers), waitTimeout, failed)
		}
	}
	if failed > 0 {
		t.Fatalf("%d of %d servers failed to reconnect while the write lock was held", failed, len(servers))
	}
	t.Logf("%d servers back in %v", back, time.Since(gate))

	want := make(map[string]bool, len(servers))
	for _, s := range servers {
		want[s.id] = true
	}
	for len(want) > 0 {
		select {
		case id := <-stored:
			delete(want, id)
		case <-deadline.C:
			t.Fatalf("%d of %d directory pushes stored within %v while the write lock was held", len(servers)-len(want), len(servers), waitTimeout)
		}
	}
	t.Logf("%d directory pushes stored in %v", len(servers), time.Since(gate))
	if n := closed.Load(); n != 0 {
		t.Fatalf("%d control channels closed while the write lock was held", n)
	}
	release()
	// Stopping the edge drains every server and closes its store, which
	// waits for every write in progress, so any write the reconnects
	// caused is committed by now.
	h.stopEdge()
	sessions.Wait()
	if n := closed.Load(); n != 0 {
		t.Errorf("%d control channels closed before the edge drained them", n)
	}
	if after := dataVersion(); after != before {
		t.Errorf("the reconnects committed to the edge's database (data_version %d, then %d)", before, after)
	}
}
