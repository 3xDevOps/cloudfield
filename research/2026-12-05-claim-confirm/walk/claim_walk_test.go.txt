package edgeagent

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

// The claim walk runs the server's claim, the real State and the agent's
// claim, reconcile and removal code, through seeded random interleavings
// of what can happen to a claim, against a scripted edge that answers as
// internal/edge/relay does, a model of the server's admission, and the
// binary from before this change over the same data directory. A failing
// seed is printed; run it alone with -claim-seed=<seed>, or
// CLAIM_SEED=<seed>.
var (
	claimSeeds = flag.Int("claim-seeds", 3000, "seeds TestClaimWalk runs")
	claimSeed  = flag.Uint64("claim-seed", 0, "the one seed TestClaimWalk runs, when not 0")
)

var (
	alice = testOwner
	bob   = edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "3003", Login: "bob"}
	// carol is an account the server refuses to admit.
	carol = edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "4004", Login: "carol"}
)

// rerunAdvice is in every text that tells the claimant to run the same
// command again; newCodeAdvice in every one that tells them to get a new
// code.
const (
	rerunAdvice   = "Run the same command again"
	newCodeAdvice = "edge claim-code --admin <member id>"
)

// The admin member a code from `edge claim-code --admin` names.
const walkAdmin = "mem-admin"

// scriptConn is a control connection the walk runs: what the server
// writes is decoded and kept, in order.
type scriptConn struct {
	mu     sync.Mutex
	out    []edgeproto.Message
	closed bool
	wrote  chan struct{}
}

func newScriptConn() *scriptConn { return &scriptConn{wrote: make(chan struct{}, 64)} }

func (c *scriptConn) Write(_ context.Context, _ websocket.MessageType, p []byte) error {
	m, err := edgeproto.DecodeControl(p)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("scriptConn: closed")
	}
	c.out = append(c.out, m)
	select {
	case c.wrote <- struct{}{}:
	default:
	}
	return nil
}

func (c *scriptConn) CloseNow() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return nil
}

func (c *scriptConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// drain forgets that earlier writes happened, before one the walk waits for.
func (c *scriptConn) drain() {
	for {
		select {
		case <-c.wrote:
		default:
			return
		}
	}
}

func (c *scriptConn) take() []edgeproto.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.out
	c.out = nil
	return out
}

// walkEdge is the edge holding key, as the walk scripts it: the server's
// row (its owner), the claim grants it keeps in memory, and each owner a
// claim recorded.
type walkEdge struct {
	key      ed25519.PublicKey
	confirms bool
	owner    *edgeproto.Principal
	grants   map[string]edgeproto.Principal
	recorded []edgeproto.Principal
}

func (e *walkEdge) clone() *walkEdge {
	c := *e
	if e.owner != nil {
		o := *e.owner
		c.owner = &o
	}
	c.grants = make(map[string]edgeproto.Principal, len(e.grants))
	for k, v := range e.grants {
		c.grants[k] = v
	}
	c.recorded = append([]edgeproto.Principal(nil), e.recorded...)
	return &c
}

// walkMembers models the server's members as sshd's claim admission
// sees them: the account each member's identity is, the admin member a
// code issued with --admin names, and each account a claim admitted, by
// the code it presented.
type walkMembers struct {
	mu sync.Mutex
	// bound holds, by account, the member it is an identity of.
	bound map[edgeproto.Principal]string
	// admin is set while walkAdmin is a member.
	admin bool
	// failDevice makes the next admission fail at its device approval,
	// after it bound the account.
	failDevice bool
	// admitted holds, by claim code, the accounts it admitted after an
	// edge confirmed the claim. A claim through an edge that does not
	// confirm claims, or by the binary from before this change, admits
	// before it reports, and an --admin code whose admission failed after
	// binding the account stays usable there, as before.
	admitted map[string][]edgeproto.Principal
	// everAdmitted are the accounts any claim admitted.
	everAdmitted map[edgeproto.Principal]bool
	// unconfirmed is set when an admission ran before the edge recorded
	// the claim.
	unconfirmed string
	// stopAt names the point of a claim where the walk stops it next:
	// "check", before its report; "admit", before the admission's first
	// write; "bound", after the account is bound; "admitted", after the
	// device approval; "owner", after the owner write. The claim sends the
	// point on reached and waits for release.
	stopAt  string
	reached chan string
	release chan struct{}
}

func newWalkMembers(admin bool) *walkMembers {
	return &walkMembers{bound: map[edgeproto.Principal]string{}, admin: admin, admitted: map[string][]edgeproto.Principal{},
		everAdmitted: map[edgeproto.Principal]bool{}, reached: make(chan string, 1), release: make(chan struct{})}
}

// pause stops the claim at point when the walk asked for it there.
func (m *walkMembers) pause(point string) {
	m.mu.Lock()
	stop := m.stopAt == point
	if stop {
		m.stopAt = ""
	}
	m.mu.Unlock()
	if stop {
		m.reached <- point
		<-m.release
	}
}

func (m *walkMembers) clone() *walkMembers {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := newWalkMembers(m.admin)
	c.unconfirmed = m.unconfirmed
	for k, v := range m.bound {
		c.bound[k] = v
	}
	for k, v := range m.admitted {
		c.admitted[k] = append([]edgeproto.Principal(nil), v...)
	}
	for k, v := range m.everAdmitted {
		c.everAdmitted[k] = v
	}
	return c
}

var errClaimRefusedHere = errors.New("sshd: claim refused: the account is not this server's admin")

// check is sshd's checkClaim in the model: it writes nothing.
func (m *walkMembers) check(account edgeproto.Account, admin string) error {
	m.pause("check")
	m.mu.Lock()
	defer m.mu.Unlock()
	p := edgeproto.AccountPrincipal(account)
	if account == carol {
		return errClaimRefusedHere
	}
	member, isBound := m.bound[p]
	switch {
	case admin != "" && !m.admin:
		return errors.New("sshd: claim for member " + admin + ": not found")
	case admin != "" && isBound && member != admin:
		return errors.New("sshd: claim for member " + admin + " by an account of member " + member)
	case admin != "":
		return nil
	case isBound:
		return nil
	case len(m.bound) > 0 || m.admin:
		return edgeproto.RefusalClaimed
	}
	return nil
}

// admit is sshd's claimServer in the model: it binds the account, then
// approves the device, two writes a stopped process can fall between.
// recorded is whether the edge holds account as the owner as it runs;
// legacy is set when the live control connection's edge, as it runs,
// declared it does not confirm claims, or for the binary from before this
// change: only then may it admit a claim the edge has not recorded.
func (m *walkMembers) admit(account edgeproto.Account, admin, code string, recorded, legacy bool) error {
	m.mu.Lock()
	if !legacy && !recorded && m.unconfirmed == "" {
		m.unconfirmed = fmt.Sprintf("%s was admitted before the edge recorded the claim", account.Login)
	}
	m.mu.Unlock()
	m.pause("admit")
	if err := m.bind(account, admin, code, legacy); err != nil {
		return err
	}
	m.pause("bound")
	m.mu.Lock()
	failed := m.failDevice
	m.failDevice = false
	m.mu.Unlock()
	if failed {
		return errors.New("sshd: claim: approve device: database is locked")
	}
	m.pause("admitted")
	return nil
}

// bind is the admission's first write: the account bound to its member.
func (m *walkMembers) bind(account edgeproto.Account, admin, code string, legacy bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := edgeproto.AccountPrincipal(account)
	if account == carol {
		return errClaimRefusedHere
	}
	member, isBound := m.bound[p]
	switch {
	case admin != "" && !m.admin:
		return errors.New("sshd: claim for member " + admin + ": not found")
	case admin != "" && isBound && member != admin:
		return errors.New("sshd: claim for member " + admin + " by an account of member " + member)
	case admin != "":
		m.bound[p] = admin
	case isBound:
	case len(m.bound) > 0 || m.admin:
		return edgeproto.RefusalClaimed
	default:
		m.bound[p] = "mem-" + account.Login
	}
	if !legacy {
		m.admitted[code] = appendOnce(m.admitted[code], p)
	}
	m.everAdmitted[p] = true
	return nil
}

func appendOnce(ps []edgeproto.Principal, p edgeproto.Principal) []edgeproto.Principal {
	for _, q := range ps {
		if q == p {
			return ps
		}
	}
	return append(ps, p)
}

// remove is member.remove of the member account is an identity of, or of
// walkAdmin when account is nil.
func (m *walkMembers) remove(account *edgeproto.Account) {
	m.mu.Lock()
	defer m.mu.Unlock()
	member := walkAdmin
	if account != nil {
		member = m.bound[edgeproto.AccountPrincipal(*account)]
	}
	if member == walkAdmin {
		m.admin = false
	}
	for p, b := range m.bound {
		if b == member {
			delete(m.bound, p)
		}
	}
}

func (m *walkMembers) isMember(p edgeproto.Principal) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.bound[p]
	return ok
}

// flight is a message on the control connection s.
type flight struct {
	s *session
	m edgeproto.Message
}

// walkClaim is a claim connection's claim, running in the agent a.
type walkClaim struct {
	a       *Agent
	s       *session
	connID  string
	code    string
	account edgeproto.Account
	done    chan error
	err     error
	ended   bool
	checked bool
	// crashed is set when the server process stopped under the claim:
	// its claimant saw the connection end, not the claim's error.
	crashed bool
}

type claimWalk struct {
	t     testing.TB
	seed  uint64
	rng   *rand.Rand
	steps []string
	// dir is the data directory, under root, which holds one for each
	// server process a stop left behind.
	root, dir string
	stops     int
	a         *Agent
	// old is set while the server runs the binary from before this
	// change.
	old     bool
	members *walkMembers
	// adminCode is set when codes are issued with --admin walkAdmin.
	adminCode bool
	code      string
	edges     []*walkEdge
	edge      *walkEdge
	s         *session
	conn      *scriptConn
	// toEdge and toServer are the messages on their way, in order: one
	// connection delivers what it carries in the order it was written.
	toEdge, toServer []flight
	claims           []*walkClaim
	lastClaim        error

	// cancelled is set once the server was told the current code is
	// cancelled: removed at the edge while connected, or left. owners
	// counts the server's owner going from none to one with this code;
	// ownersAtCancel and recordedAtCancel hold the counts then.
	cancelled        bool
	owners           int
	hadOwner         bool
	ownersAtCancel   int
	recordedAtCancel int
	// noRerun is set on the copy a rerun check runs on.
	noRerun bool
}

func (w *claimWalk) fail(format string, args ...any) {
	w.t.Helper()
	w.t.Fatalf("seed %d (rerun with -claim-seed=%d): %s\nsteps:\n  %s", w.seed, w.seed, fmt.Sprintf(format, args...), strings.Join(w.steps, "\n  "))
}

func (w *claimWalk) step(format string, args ...any) {
	w.steps = append(w.steps, fmt.Sprintf(format, args...))
}

// newClaimWalk is a server with a pinned edge key, connected to that
// edge, which confirms claims, and an issued claim code: one for the
// admin member walkAdmin when adminCode is set. Its data directories are
// under root.
func newClaimWalk(t testing.TB, seed uint64, root string, adminCode bool) *claimWalk {
	t.Helper()
	w := &claimWalk{t: t, seed: seed, rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), root: root, dir: filepath.Join(root, "0"),
		members: newWalkMembers(adminCode), adminCode: adminCode}
	dir := w.dir
	key := newWalkKey(t)
	if err := trustKey(OpenState(dir), key); err != nil {
		t.Fatal(err)
	}
	w.edge = &walkEdge{key: key, confirms: true, grants: map[string]edgeproto.Principal{}}
	w.edges = []*walkEdge{w.edge}
	w.startServer()
	w.issue()
	w.connect()
	w.settle()
	return w
}

func newWalkKey(t testing.TB) ed25519.PublicKey {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

var walkHostKey = func() ssh.Signer {
	_, k, err := ed25519.GenerateKey(nil)
	if err != nil {
		panic(err)
	}
	s, err := ssh.NewSignerFromKey(k)
	if err != nil {
		panic(err)
	}
	return s
}()

// startServer starts a server process over the walk's data directory.
// Its claims wait for the edge until the walk ends their connection.
func (w *claimWalk) startServer() {
	a, err := New(Config{EdgeURL: "https://edge.invalid", DataDir: w.dir, SSH: newFakeSSH(), HostKey: walkHostKey})
	if err != nil {
		w.t.Fatal(err)
	}
	a.claimWait = time.Hour
	members := w.members
	a.state.afterOwner = func() { members.pause("owner") }
	w.a = a
}

// issue is `cloudfield-server edge claim-code`; a new code starts the
// model of the code again.
func (w *claimWalk) issue() {
	w.t.Helper()
	admin := ""
	if w.adminCode {
		admin = walkAdmin
	}
	code, _, err := w.a.state.IssueClaimCode(w.a.serverID, admin, time.Now())
	if err != nil {
		w.step("  claim-code refused: %v", err)
		return
	}
	w.code = code
	w.cancelled, w.owners = false, 0
}

// await waits for the claim c to end.
func (w *claimWalk) await(c *walkClaim) {
	w.t.Helper()
	if c.ended {
		return
	}
	select {
	case c.err = <-c.done:
		c.ended = true
	case <-time.After(5 * time.Second):
		w.fail("the claim on %s did not end", c.connID)
	}
}

// running are the claims that have not ended.
func (w *claimWalk) running() []*walkClaim {
	var r []*walkClaim
	for _, c := range w.claims {
		if !c.ended {
			r = append(r, c)
		}
	}
	return r
}

// takeWritten moves what the server wrote on the live connection onto
// the way to the edge.
func (w *claimWalk) takeWritten() {
	if w.conn == nil {
		return
	}
	for _, m := range w.conn.take() {
		if c, ok := m.(edgeproto.Claimed); ok && !c.Confirm && !w.old && w.s != nil && w.s.confirmsClaims {
			w.fail("a claim on %s was reported unconfirmed to an edge that confirms claims", c.ConnID)
		}
		w.toEdge = append(w.toEdge, flight{w.s, m})
	}
}

// connect enrolls the server with the edge holding the pinned key, as
// Agent.session does up to going live.
func (w *claimWalk) connect() {
	w.t.Helper()
	if w.s != nil {
		return
	}
	pinned, err := w.a.state.PinnedKey()
	if err != nil {
		w.fail("pinned key: %v", err)
	}
	for _, e := range w.edges {
		if e.key.Equal(pinned) {
			w.edge = e
		}
	}
	state := edgeproto.StateUnclaimed
	if w.edge.owner != nil {
		state = edgeproto.StateClaimed
	}
	w.conn = newScriptConn()
	s := &session{c: w.conn, edgeKey: w.edge.key, confirmsClaims: w.edge.confirms, since: time.Now(), beats: make(chan time.Time, 1),
		transfers: map[string]chan edgeproto.OwnerTransferResult{}, claims: map[string]chan edgeproto.ClaimResult{}, ended: make(chan struct{})}
	w.s = s
	if err := w.a.setEdgeState(state); err != nil {
		w.fail("record the edge state at enrollment: %v", err)
	}
	if err := w.a.reconcileOwner(s, state); err != nil {
		w.fail("reconcile at enrollment: %v", err)
	}
	w.a.setLive(s)
	w.takeWritten()
}

// disconnect ends the live control connection with cause, as
// Agent.session does: what is on its way on it is lost, and each claim
// that waited on it has finished.
func (w *claimWalk) disconnect(cause string) {
	w.t.Helper()
	if w.s == nil {
		return
	}
	old := w.s
	_ = w.conn.CloseNow()
	w.s = nil
	w.a.setLive(nil)
	ended := make(chan struct{})
	go func() {
		old.end(errors.New(cause))
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		w.fail("the claims on the connection that ended did not finish")
	}
	keep := func(fs []flight) []flight {
		var k []flight
		for _, f := range fs {
			if f.s != old {
				k = append(k, f)
			}
		}
		return k
	}
	w.toEdge, w.toServer = keep(w.toEdge), keep(w.toServer)
	for _, c := range w.running() {
		if c.s == old {
			w.await(c)
		}
	}
}

// reap ends a connection the server closed and checks each claim that
// ended.
func (w *claimWalk) reap() {
	w.t.Helper()
	if w.s != nil && w.conn.isClosed() {
		w.disconnect("the server closed the control connection")
	}
	for _, c := range w.running() {
		select {
		case c.err = <-c.done:
			c.ended = true
		default:
		}
	}
	for _, c := range w.claims {
		if c.ended && !c.checked {
			c.checked = true
			w.claimEnded(c)
		}
	}
}

// claimEnded checks what the claimant of c was told: the real cause, and
// one line on what to do next. Told to run the same command again, that
// command claims once the server reconnected, unless the code was
// cancelled or replaced since.
func (w *claimWalk) claimEnded(c *walkClaim) {
	w.t.Helper()
	if c.err == nil || c.crashed {
		return
	}
	msg := c.err.Error()
	rerun, newCode := strings.Contains(msg, rerunAdvice), strings.Contains(msg, newCodeAdvice)
	if rerun && newCode {
		w.fail("the claim on %s was told both to run the same command again and to get a new code: %q", c.connID, msg)
	}
	if !rerun || w.noRerun || w.old || w.cancelled || c.code != w.code {
		return
	}
	w.checkRerun(c)
}

// claim opens a claim connection for account and presents the code, as
// the client does; the edge admits it only while it records no owner.
func (w *claimWalk) claim(account edgeproto.Account) {
	w.t.Helper()
	w.claimWith(account, w.code)
}

// claimWith is claim presenting code.
func (w *claimWalk) claimWith(account edgeproto.Account, code string) {
	w.t.Helper()
	w.lastClaim = nil
	if w.s == nil {
		w.lastClaim = errors.New("server is not connected to the edge")
		return
	}
	if w.edge.owner != nil {
		w.lastClaim = edgeproto.RefusalClaimed
		return
	}
	connID := edgeproto.NewConnID()
	w.edge.grants[connID] = edgeproto.AccountPrincipal(account)
	if w.old {
		w.lastClaim = w.oldClaim(account, connID, code)
		w.takeWritten()
		return
	}
	w.authenticate(account, code, connID, "")
}

// authenticate runs the SSH authentication of the claim connection
// connID, which the edge opened for account, presenting code, on the
// control connection live now, if any. With stopAt it returns once the
// claim reached that point, which it waits at (see walkMembers.stopAt).
func (w *claimWalk) authenticate(account edgeproto.Account, code, connID, stopAt string) *walkClaim {
	w.t.Helper()
	before := w.attemptsLeft()
	grant := edgeproto.Grant{ConnID: connID, Account: account, DeviceID: "dev-1", Kind: edgeproto.KindClaim}
	c := &walkClaim{a: w.a, s: w.s, connID: connID, code: code, account: account, done: make(chan error, 1)}
	a, edge, members := w.a, w.edge, w.members
	check := func(admin string) error { return members.check(account, admin) }
	admit := func(admin string) error {
		recorded := edge.owner != nil && *edge.owner == edgeproto.AccountPrincipal(account)
		a.mu.Lock()
		legacy := a.live != nil && !a.live.confirmsClaims
		a.mu.Unlock()
		return members.admit(account, admin, code, recorded, legacy)
	}
	var wrote chan struct{}
	if w.s != nil {
		w.conn.drain()
		wrote = w.conn.wrote
	}
	members.mu.Lock()
	members.stopAt = stopAt
	members.mu.Unlock()
	attempt := w.a.claimAttempt(grant)
	go func() { c.done <- attempt(code, check, admit) }()
	w.claims = append(w.claims, c)
	select {
	case <-members.reached:
	case <-wrote:
		if !w.s.confirmsClaims {
			w.await(c)
			w.lastClaim = c.err
		}
	case c.err = <-c.done:
		c.ended = true
		w.lastClaim = c.err
		if errors.Is(c.err, errClaimWaits) && w.attemptsLeft() != before {
			w.fail("a claim refused while another waits spent an attempt: %d left, %d before", w.attemptsLeft(), before)
		}
	case <-time.After(5 * time.Second):
		w.fail("the claim on %s neither reported nor ended", connID)
	}
	members.mu.Lock()
	members.stopAt = ""
	members.mu.Unlock()
	w.takeWritten()
	return c
}

// attemptsLeft is what is left of the claim code, -1 when there is none.
func (w *claimWalk) attemptsLeft() int {
	w.t.Helper()
	c, ok, err := w.a.state.ClaimCode()
	if err != nil {
		w.fail("claim code: %v", err)
	}
	if !ok {
		return -1
	}
	return c.AttemptsLeft
}

// oldClaim is a claim as the binary from before this change runs it
// (Agent.claimAttempt at f2edeecc3): it admits the claimant, records the
// owner once its report is written, and asks no edge to confirm.
func (w *claimWalk) oldClaim(account edgeproto.Account, connID, presented string) error {
	return w.a.state.attemptClaim(presented, account, time.Now(), asClaim(w.a.state, func(admin string) error {
		if err := w.members.admit(account, admin, presented, false, true); err != nil {
			return err
		}
		if w.s == nil {
			return errors.New("not connected")
		}
		return w.s.send(edgeproto.Claimed{ConnID: connID, Owner: edgeproto.AccountPrincipal(account)})
	}))
}
