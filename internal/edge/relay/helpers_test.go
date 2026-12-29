package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

type fakeDir struct {
	mu     sync.Mutex
	tokens map[string]tokenEntry
	// owners holds the claimed servers and ownerOf their owners; a
	// claimed server without one is ownerless.
	owners    map[string]bool
	ownerOf   map[string]edgeproto.Principal
	policies  map[string]edgeproto.AccessPolicy
	blocked   map[string]bool
	dirs      map[string][]edgeproto.DirectoryEntry
	dirWrites int
	// admitHook, when set, runs once at the start of the next Admit.
	admitHook func()
	// replaceHook, when set, runs at the start of every ReplaceDirectory
	// and fails it with the error it returns.
	replaceHook func(entries []edgeproto.DirectoryEntry) error
	// admittedErr fails Admit and Admitted for a principal, as a store
	// that cannot be read does.
	admittedErr map[edgeproto.Principal]error
	// admittedHook, when set, runs at the start of every Admitted.
	admittedHook func()
	// admits counts the Admit calls, which record the account's reach.
	admits int
	// admittedCalls counts the Admit and Admitted calls for a principal.
	admittedCalls map[edgeproto.Principal]int
	// authHook, when set, runs once at the start of the next Authenticate.
	authHook func()
	// enrollHook, when set, runs after every Enroll read the claim, with
	// the policy the enrollment announced.
	enrollHook func(policy edgeproto.AccessPolicy, claimed bool)
	// enrollErr, when set, fails every Enroll.
	enrollErr error
	// unenrollHook, when set, runs at the start of every Unenroll and
	// Remove, before the removal.
	unenrollHook func()
	// removedHook, when set, runs at the end of every Unenroll and Remove
	// that removed the server.
	removedHook func()
	unenrolled  []string
	// claimRefusal, when set, is AdmitClaim's answer; claimAddrs are the
	// addresses AdmitClaim was called with.
	claimRefusal error
	claimAddrs   []netip.Addr
	// recordErr, when set, is what recording an owner fails with.
	recordErr error
	// claimsRecorded counts the RecordClaim calls that recorded an owner.
	claimsRecorded                    int
	pending                           map[string][]edgeproto.AccountDeleted
	failDeletionRead, failDeletionAck bool
	// owedAt is when the latest deletion owed to each server was
	// recorded.
	owedAt map[string]time.Time
	// enrollments are "<server id> <relay origin> <agent version>" for
	// each Enroll and RecordClaim, and connectorUses "<server id>
	// <relay origin>" for each ConnectorUsed.
	enrollments   []string
	connectorUses []string
	// signsSince is when each server was recorded as signing its control
	// messages, and signingWrites counts the RecordSigning calls that
	// recorded it.
	signsSince    map[string]time.Time
	signingWrites int
	// signingHook, when set, runs at the start of every RecordSigning, and
	// signingErr, when set, fails it.
	signingHook func()
	signingErr  error
}

type tokenEntry struct {
	account edgeproto.Account
	device  edgeproto.Device
}

func (d *fakeDir) Authenticate(_ context.Context, token string) (edgeproto.Account, edgeproto.Device, error) {
	d.mu.Lock()
	hook := d.authHook
	d.authHook = nil
	d.mu.Unlock()
	if hook != nil {
		hook()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.tokens[token]
	if !ok {
		return edgeproto.Account{}, edgeproto.Device{}, edgeproto.RefusalTokenRevoked
	}
	return e.account, e.device, nil
}

// Admit admits as the edge's service does: the server's owner, and an
// account its stored directory names.
func (d *fakeDir) Admit(ctx context.Context, serverID string, a edgeproto.Account) error {
	d.mu.Lock()
	hook := d.admitHook
	d.admitHook = nil
	d.mu.Unlock()
	if hook != nil {
		hook()
	}
	d.mu.Lock()
	d.admits++
	d.mu.Unlock()
	return d.Admitted(ctx, serverID, a)
}

func (d *fakeDir) Admitted(_ context.Context, serverID string, a edgeproto.Account) error {
	d.mu.Lock()
	hook := d.admittedHook
	d.mu.Unlock()
	if hook != nil {
		hook()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.admittedCalls[edgeproto.AccountPrincipal(a)]++
	if err := d.admittedErr[edgeproto.AccountPrincipal(a)]; err != nil {
		return err
	}
	entries, known := d.dirs[serverID]
	if !known && !d.owners[serverID] {
		return edgeproto.RefusalUnknownServer
	}
	if d.ownerOf[serverID] == edgeproto.AccountPrincipal(a) {
		return nil
	}
	now := time.Now()
	for _, e := range entries {
		if e.Matches(a, now) {
			return nil
		}
	}
	return edgeproto.RefusalNotMember
}

func (d *fakeDir) Known(_ context.Context, serverID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.owners[serverID] {
		return edgeproto.RefusalUnknownServer
	}
	return nil
}

func (d *fakeDir) AdmitClaim(_ context.Context, serverID string, _ edgeproto.Account, addr netip.Addr) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.claimAddrs = append(d.claimAddrs, addr)
	if d.claimRefusal != nil {
		return d.claimRefusal
	}
	if _, ok := d.ownerOf[serverID]; ok {
		return edgeproto.RefusalClaimed
	}
	return nil
}

func (d *fakeDir) Enroll(_ context.Context, serverID, _ string, policy edgeproto.AccessPolicy, origin, agentVersion string, verified bool) (bool, time.Time, error) {
	d.mu.Lock()
	if d.enrollErr != nil {
		d.mu.Unlock()
		return false, time.Time{}, d.enrollErr
	}
	claimed, hook, signs := d.owners[serverID], d.enrollHook, d.signsSince[serverID]
	// Like the store, it records nothing for a server recorded as signing
	// before its connection's first message verified.
	writes := !claimed || signs.IsZero() || verified
	if writes {
		d.enrollments = append(d.enrollments, serverID+" "+origin+" "+agentVersion)
	}
	if d.blocked[serverID] {
		d.mu.Unlock()
		return false, time.Time{}, edgeproto.RefusalServerBlocked
	}
	if claimed && writes {
		d.policies[serverID] = policy
	}
	d.mu.Unlock()
	if hook != nil {
		hook(policy, claimed)
	}
	if !claimed {
		signs = time.Time{}
	}
	return claimed, signs, nil
}

func (d *fakeDir) RecordSigning(_ context.Context, serverID string) (claimed, written bool, err error) {
	d.mu.Lock()
	hook := d.signingHook
	d.mu.Unlock()
	if hook != nil {
		hook()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.signingErr != nil {
		return false, false, d.signingErr
	}
	return d.owners[serverID], d.recordSigningLocked(serverID), nil
}

func (d *fakeDir) recordSigningLocked(serverID string) bool {
	if !d.owners[serverID] || !d.signsSince[serverID].IsZero() {
		return false
	}
	d.signsSince[serverID] = time.Now()
	d.signingWrites++
	return true
}

func (d *fakeDir) ConnectorUsed(_ context.Context, serverID, origin string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.connectorUses = append(d.connectorUses, serverID+" "+origin)
	return nil
}

func (d *fakeDir) RecordClaim(_ context.Context, serverID, _ string, policy edgeproto.AccessPolicy, owner edgeproto.Account, origin, agentVersion string, signs bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.enrollments = append(d.enrollments, serverID+" "+origin+" "+agentVersion)
	if d.recordErr != nil {
		return d.recordErr
	}
	if p, ok := d.ownerOf[serverID]; ok {
		if p != edgeproto.AccountPrincipal(owner) {
			return edgeproto.RefusalClaimed
		}
	} else {
		d.owners[serverID] = true
		d.ownerOf[serverID] = edgeproto.AccountPrincipal(owner)
		d.policies[serverID] = policy
		d.claimsRecorded++
	}
	if signs {
		d.recordSigningLocked(serverID)
	}
	return nil
}

func (d *fakeDir) ClaimedBy(_ context.Context, serverID string, owner edgeproto.Principal) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.ownerOf[serverID]
	return ok && p == owner, nil
}

func (d *fakeDir) TransferOwner(_ context.Context, serverID string, owner edgeproto.Principal) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.recordErr != nil {
		return d.recordErr
	}
	d.ownerOf[serverID] = owner
	return nil
}

func (d *fakeDir) DropOwner(_ context.Context, serverID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.recordErr != nil {
		return d.recordErr
	}
	delete(d.ownerOf, serverID)
	return nil
}

func (d *fakeDir) PendingDeletions(_ context.Context, serverID string) ([]edgeproto.AccountDeleted, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failDeletionRead {
		d.failDeletionRead = false
		return nil, errors.New("deletion read failed")
	}
	pending := d.pending[serverID]
	return slices.Clone(pending[:min(2, len(pending))]), nil
}

func (d *fakeDir) DeletionApplied(_ context.Context, serverID string, del edgeproto.AccountDeleted) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failDeletionAck {
		d.failDeletionAck = false
		return errors.New("acknowledgment write failed")
	}
	d.pending[serverID] = slices.DeleteFunc(d.pending[serverID], func(o edgeproto.AccountDeleted) bool { return o == del })
	return nil
}

func (d *fakeDir) ReplaceRetriedDirectory(ctx context.Context, serverID string, entries []edgeproto.DirectoryEntry, pushed time.Time) error {
	d.mu.Lock()
	at, owed := d.owedAt[serverID]
	d.mu.Unlock()
	if owed && !at.Before(pushed) {
		return ErrDeletionOwed
	}
	return d.ReplaceDirectory(ctx, serverID, entries)
}

// deleteAccount deletes a as an operator's `cloudfield-edge accounts delete`
// does at time at: its devices and its memberships go, and serverID,
// where it was a member, is owed the deletion.
func (d *fakeDir) deleteAccount(serverID string, a edgeproto.Account, at time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for token, e := range d.tokens {
		if e.account.Subject == a.Subject {
			delete(d.tokens, token)
		}
	}
	d.dirs[serverID] = slices.DeleteFunc(d.dirs[serverID], func(e edgeproto.DirectoryEntry) bool {
		return e.Kind == edgeproto.EntryMember && e.Subject == a.Subject
	})
	d.pending[serverID] = append(d.pending[serverID], edgeproto.AccountDeleted{Provider: a.Provider, Subject: a.Subject})
	d.owedAt[serverID] = at
}

func (d *fakeDir) ProvisionedOwner(context.Context, string) (*edgeproto.Account, error) {
	return nil, nil
}

func (d *fakeDir) owner(serverID string) (edgeproto.Principal, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.ownerOf[serverID]
	return p, ok
}

func (d *fakeDir) ReplaceDirectory(_ context.Context, serverID string, entries []edgeproto.DirectoryEntry) error {
	d.mu.Lock()
	hook := d.replaceHook
	d.mu.Unlock()
	if hook != nil {
		if err := hook(entries); err != nil {
			return err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dirs[serverID] = entries
	d.dirWrites++
	return nil
}

func (d *fakeDir) Unenroll(ctx context.Context, serverID string) error {
	return d.remove(ctx, serverID, nil)
}

// Remove removes as the edge's service does: only for the owner.
func (d *fakeDir) Remove(ctx context.Context, serverID string, owner edgeproto.Account) error {
	return d.remove(ctx, serverID, &owner)
}

func (d *fakeDir) remove(ctx context.Context, serverID string, owner *edgeproto.Account) error {
	d.mu.Lock()
	hook := d.unenrollHook
	d.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	if owner != nil && d.ownerOf[serverID] != edgeproto.AccountPrincipal(*owner) {
		d.mu.Unlock()
		return errors.New("only the owner can remove it")
	}
	d.unenrolled = append(d.unenrolled, serverID)
	delete(d.owners, serverID)
	delete(d.ownerOf, serverID)
	removed := d.removedHook
	d.mu.Unlock()
	if removed != nil {
		removed()
	}
	return nil
}

// addMember names a as a member in serverID's stored directory.
func (d *fakeDir) addMember(serverID string, a edgeproto.Account) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dirs[serverID] = append(d.dirs[serverID], edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: a.Provider, Subject: a.Subject, Role: "admin"})
}

type fakeEgress struct {
	mu     sync.Mutex
	months map[string]int64
	// add, when set, runs before each AddEgress and may fail it.
	add func(month string, n int64) error
}

func (f *fakeEgress) Egress(_ context.Context, month string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.months[month], nil
}

func (f *fakeEgress) AddEgress(_ context.Context, month string, n int64) error {
	if f.add != nil {
		if err := f.add(month, n); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.months[month] += n
	return nil
}

type env struct {
	r       *Relay
	dir     *fakeDir
	egress  *fakeEgress
	edgeKey ed25519.PrivateKey
	origin  string
	base    string // http://127.0.0.1:port
	wsBase  string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWith(t, 0, &fakeEgress{months: map[string]int64{}})
}

// newEnvWith is newEnv with an egress budget and store, listing regionals
// as its regional relays.
func newEnvWith(t *testing.T, budget int64, egress *fakeEgress, regionals ...string) *env {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return newEnvKeyed(t, key, budget, egress, regionals...)
}

// newEnvKeyed is newEnvWith with key as the edge key.
func newEnvKeyed(t *testing.T, key ed25519.PrivateKey, budget int64, egress *fakeEgress, regionals ...string) *env {
	t.Helper()
	mux := http.NewServeMux()
	ts := httptest.NewUnstartedServer(mux)
	port := ts.Listener.Addr().(*net.TCPAddr).Port
	e := &env{
		dir: &fakeDir{
			tokens:        map[string]tokenEntry{},
			owners:        map[string]bool{},
			ownerOf:       map[string]edgeproto.Principal{},
			policies:      map[string]edgeproto.AccessPolicy{},
			blocked:       map[string]bool{},
			dirs:          map[string][]edgeproto.DirectoryEntry{},
			admittedCalls: map[edgeproto.Principal]int{},
			pending:       map[string][]edgeproto.AccountDeleted{},
			owedAt:        map[string]time.Time{},
			signsSince:    map[string]time.Time{},
		},
		egress:  egress,
		edgeKey: key,
	}
	e.origin = "http://localhost:" + strconv.Itoa(port)
	var err error
	e.r, err = New(t.Context(), Config{
		Origin:         e.origin,
		EdgeKey:        key,
		Directory:      e.dir,
		Egress:         e.egress,
		Connectors:     e.dir,
		EgressBudget:   budget,
		RegionalRelays: regionals,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.r.Register(mux)
	ts.Start()
	t.Cleanup(ts.Close)
	t.Cleanup(func() {
		if err := e.r.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	e.base = ts.URL
	e.wsBase = "ws" + strings.TrimPrefix(ts.URL, "http")
	return e
}

func newSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// addDevice registers a client install of account and returns its token.
func (e *env) addDevice(t *testing.T, account edgeproto.Account, deviceID string) (edgeproto.Device, string) {
	t.Helper()
	dev := edgeproto.Device{ID: deviceID, Label: "laptop", Key: edgeproto.DeviceKeyLine(newSigner(t).PublicKey())}
	token := edgeproto.NewToken()
	e.dir.mu.Lock()
	e.dir.tokens[token] = tokenEntry{account: account, device: dev}
	e.dir.mu.Unlock()
	return dev, token
}

func account(subject string) edgeproto.Account {
	return edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: subject, Login: "user" + subject}
}

// agent is a fake server holding a control channel. It signs its messages
// with its host key, as a server that signs them does, unless plain is set
// before it sends any.
type agent struct {
	e     *env
	id    string
	ws    *websocket.Conn
	ready edgeproto.Ready
	// hello and transcript are what its messages are signed for; writing
	// holds the write of message seq, so seq order is wire order.
	hello      helloSent
	transcript []byte
	plain      bool
	writing    sync.Mutex
	seq        uint64
	// carried is what followed ready, for a server at
	// edgeproto.VersionRegionalRelay or later.
	carried edgeproto.Carried
	msgs    chan edgeproto.Message
	data    chan net.Conn
	// attach makes run answer every open by attaching a data socket, or,
	// for an open that names a regional relay, by accepting it.
	attach bool
	// err is what ended run, set before msgs closes.
	err error
}

func dialControl(t *testing.T, e *env) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(t.Context(), e.wsBase+edgeproto.PathServerControl, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(edgeproto.MaxControlMessageSize)
	t.Cleanup(func() { _ = ws.CloseNow() })
	return ws
}

func send(t *testing.T, ws *websocket.Conn, m edgeproto.Message) {
	t.Helper()
	if _, err := writeControl(t.Context(), ws, m); err != nil {
		t.Fatal(err)
	}
}

func recv(ctx context.Context, ws *websocket.Conn) (edgeproto.Message, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	m, _, err := readControl(ctx, ws)
	return m, err
}

func challenge(t *testing.T, ws *websocket.Conn) edgeproto.Challenge {
	t.Helper()
	m, err := recv(t.Context(), ws)
	if err != nil {
		t.Fatal(err)
	}
	c, ok := m.(edgeproto.Challenge)
	if !ok {
		t.Fatalf("got %T, want challenge", m)
	}
	return c
}

func helloFor(t *testing.T, signer ssh.Signer, origin string, nonce []byte) edgeproto.Hello {
	t.Helper()
	sig, err := edgeproto.SignEnrollment(signer, origin, nonce)
	if err != nil {
		t.Fatal(err)
	}
	return edgeproto.Hello{Version: edgeproto.Version, HostKey: signer.PublicKey().Marshal(), Signature: sig,
		AgentVersion: "test", Name: "devbox", AccessPolicy: edgeproto.PolicyAccount}
}

// enroll connects a server with signer and waits for ready.
func enroll(t *testing.T, e *env, signer ssh.Signer) *agent {
	t.Helper()
	return enrollAt(t, e, signer, edgeproto.Version)
}

// enrollAt is enroll by a server speaking protocol version. At
// edgeproto.VersionRegionalRelay or later the next message must be
// Carried: the edge sends it before anything else.
func enrollAt(t *testing.T, e *env, signer ssh.Signer, version int) *agent {
	t.Helper()
	return readyAgent(t, e, sendHello(t, e, signer, version, nil), false)
}

// enrollPlain is enroll by a server that signs no message.
func enrollPlain(t *testing.T, e *env, signer ssh.Signer) *agent {
	t.Helper()
	return readyAgent(t, e, sendHello(t, e, signer, edgeproto.Version, nil), true)
}

// helloSent is a hello a server with signer sent at version on ws, with
// the challenge before it as both were on the connection.
type helloSent struct {
	ws                       *websocket.Conn
	signer                   ssh.Signer
	version                  int
	challenge                edgeproto.Challenge
	challengeData, helloData []byte
}

// sendHello dials the edge and sends the hello of a server with signer at
// version, changed by edit when set.
func sendHello(t *testing.T, e *env, signer ssh.Signer, version int, edit func(*edgeproto.Hello)) helloSent {
	t.Helper()
	h := helloSent{ws: dialControl(t, e), signer: signer, version: version}
	m, data, err := readControl(t.Context(), h.ws)
	if err != nil {
		t.Fatal(err)
	}
	h.challenge, h.challengeData = m.(edgeproto.Challenge), data
	hello := helloFor(t, signer, h.challenge.Origin, h.challenge.Nonce)
	hello.Version = version
	if edit != nil {
		edit(&hello)
	}
	if h.helloData, err = writeControl(t.Context(), h.ws, hello); err != nil {
		t.Fatal(err)
	}
	return h
}

// readyAgent waits for ready on h's connection, signing its messages
// unless plain. As a server does, it sends a message at once, a pong the
// edge answers with nothing, and waits until the edge read it.
func readyAgent(t *testing.T, e *env, h helloSent, plain bool) *agent {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m, readyData, err := readControl(ctx, h.ws)
	if err != nil {
		t.Fatal(err)
	}
	ready, ok := m.(edgeproto.Ready)
	if !ok {
		t.Fatalf("got %T, want ready", m)
	}
	a := &agent{e: e, id: ready.ServerID, ws: h.ws, ready: ready, hello: h, plain: plain,
		transcript: edgeproto.ServerFrameTranscript(h.challengeData, h.helloData, readyData),
		msgs:       make(chan edgeproto.Message, 64), data: make(chan net.Conn, 64)}
	_ = a.write(edgeproto.Pong{})
	if h.version >= edgeproto.VersionRegionalRelay {
		if m, err = recv(t.Context(), h.ws); err != nil {
			t.Fatal(err)
		}
		if a.carried, ok = m.(edgeproto.Carried); !ok {
			t.Fatalf("got %T after ready, want carried", m)
		}
	}
	if reg := e.registration(a.id); reg != nil {
		select {
		case <-reg.first:
		case <-reg.ctx.Done():
		case <-ctx.Done():
			t.Fatal("the edge did not read the server's first message within 5s")
		}
	}
	return a
}

// write sends m as the agent's next message.
func (a *agent) write(m edgeproto.Message) error {
	data, err := edgeproto.EncodeControl(m)
	if err != nil {
		return err
	}
	a.writing.Lock()
	defer a.writing.Unlock()
	if !a.plain {
		h := a.hello
		if data, err = edgeproto.SignServerFrame(h.signer, h.challenge.Origin, h.challenge.Nonce, a.transcript, h.version, a.seq, data); err != nil {
			return err
		}
		a.seq++
	}
	return a.ws.Write(context.Background(), websocket.MessageText, data)
}

func (a *agent) send(t *testing.T, m edgeproto.Message) {
	t.Helper()
	if err := a.write(m); err != nil {
		t.Fatal(err)
	}
}

// claimedAgent enrolls a claimed server, owned by account "owner", that
// attaches every open.
func claimedAgent(t *testing.T, e *env) *agent {
	t.Helper()
	return claimedAgentWith(t, e, newSigner(t))
}

// claimedAgentWith is claimedAgent with the host key signer.
func claimedAgentWith(t *testing.T, e *env, signer ssh.Signer) *agent {
	t.Helper()
	id := edgeproto.ServerID(signer.PublicKey())
	e.dir.mu.Lock()
	e.dir.owners[id] = true
	e.dir.ownerOf[id] = edgeproto.AccountPrincipal(account("owner"))
	e.dir.mu.Unlock()
	a := enroll(t, e, signer)
	a.attach = true
	go a.run()
	return a
}

func (a *agent) run() {
	for {
		m, _, err := readControl(context.Background(), a.ws)
		if errors.Is(err, edgeproto.ErrUnknownMessage) {
			continue
		}
		if err != nil {
			a.err = err
			close(a.msgs)
			return
		}
		switch m := m.(type) {
		case edgeproto.Ping:
			_ = a.write(edgeproto.Pong{})
			continue
		case edgeproto.Open:
			if a.attach {
				_ = a.write(edgeproto.OpenResult{ConnID: m.ConnID})
				if m.RegionalRelay != "" {
					break
				}
				if nc, err := a.dialData(m.ConnID, m.Ticket); err == nil {
					a.data <- nc
				}
			}
		}
		a.msgs <- m
	}
}

func (a *agent) dialData(connID, ticket string) (net.Conn, error) {
	ws, resp, err := websocket.Dial(context.Background(), a.e.wsBase+edgeproto.DataPath(connID), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + ticket}},
	})
	if err != nil {
		if resp != nil {
			return nil, errors.New(resp.Status)
		}
		return nil, err
	}
	return websocket.NetConn(context.Background(), ws, websocket.MessageBinary), nil
}

// next returns the next message the agent received that is of type T.
func next[T edgeproto.Message](t *testing.T, a *agent) T {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-a.msgs:
			if !ok {
				t.Fatalf("control channel closed waiting for %T", *new(T))
			}
			if v, ok := m.(T); ok {
				return v
			}
		case <-timeout:
			t.Fatalf("no %T within 5s", *new(T))
		}
	}
}

// closedWith waits for the relay to close the control channel run reads,
// and returns the error that ended it.
func (a *agent) closedWith(t *testing.T) error {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-a.msgs:
			if !ok {
				return a.err
			}
		case <-timeout:
			t.Fatal("control channel still open after 5s")
		}
	}
}

func (a *agent) nextData(t *testing.T) net.Conn {
	t.Helper()
	select {
	case nc := <-a.data:
		t.Cleanup(func() { _ = nc.Close() })
		return nc
	case <-time.After(5 * time.Second):
		t.Fatal("no data socket within 5s")
		return nil
	}
}

// connect opens a relayed ssh connection as a client and returns both
// ends.
func (e *env) connect(t *testing.T, a *agent, token string) (client, server net.Conn) {
	t.Helper()
	return e.connectPath(t, a, edgeproto.ConnectPath(a.id), token)
}

func (e *env) connectPath(t *testing.T, a *agent, path, token string) (client, server net.Conn) {
	t.Helper()
	ws, _, err := websocket.Dial(t.Context(), e.wsBase+path, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatal(err)
	}
	client = websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	t.Cleanup(func() { _ = client.Close() })
	return client, a.nextData(t)
}

// get requests the connect endpoint without upgrading and returns the
// refusal.
func (e *env) get(t *testing.T, serverID string, header http.Header) (int, string) {
	t.Helper()
	return e.getPath(t, edgeproto.ConnectPath(serverID), header)
}

func (e *env) getPath(t *testing.T, path string, header http.Header) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, e.base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = header
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body edgeproto.ErrorBody
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("status %d: decode body: %v", resp.StatusCode, err)
	}
	return resp.StatusCode, body.Error
}

func bearerHeader(token string) http.Header {
	return http.Header{"Authorization": {"Bearer " + token}}
}

// waitClosed reads ws until the relay closes it and returns the error
// that ended it.
func waitClosed(t *testing.T, ws *websocket.Conn) error {
	t.Helper()
	for {
		_, err := recv(t.Context(), ws)
		if errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("control channel still open after 5s")
		}
		if err != nil && !errors.Is(err, edgeproto.ErrUnknownMessage) {
			return err
		}
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	within(t, 5*time.Second, what, cond)
}

func within(t *testing.T, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not true within %s", what, limit)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
