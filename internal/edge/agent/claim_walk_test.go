package edgeagent

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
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
)

// The claim walk runs the server's claim state, the real State and the
// agent's claim, reconcile and removal code, through seeded random
// interleavings of what can happen to a claim, against a scripted edge
// that answers as internal/edge/relay does, and an older server binary
// over the same data directory. A failing seed is printed; run it alone
// with -claim-seed=<seed>, or CLAIM_SEED=<seed>.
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
// command again.
const rerunAdvice = "run the same command again"

var (
	errAdmissionRefused = errors.New("sshd: claim for member m1 by an account of member m2")
	errCrash            = errors.New("the server stopped during admission")
	errDiskFull         = errors.New("write owner.json: no space left on device")
)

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
}

// admission is what the server's admission of the latest claim did.
type admission struct {
	mu     sync.Mutex
	called bool
	err    error
}

func (d *admission) set(err error) {
	d.mu.Lock()
	d.called, d.err = true, err
	d.mu.Unlock()
}

func (d *admission) take() (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	called, err := d.called, d.err
	d.called, d.err = false, nil
	return called, err
}

type claimWalk struct {
	t     testing.TB
	seed  uint64
	rng   *rand.Rand
	steps []string
	dir   string
	sshd  *fakeSSH
	a     *Agent
	stop  context.CancelFunc
	// old is set while the server runs the binary from before this
	// change, which reads the claim record's older fields only.
	old   bool
	code  string
	edges []*walkEdge
	edge  *walkEdge
	s     *session
	conn  *scriptConn
	// toEdge and toServer are the messages on their way, in order: one
	// connection delivers what it carries in the order it was written.
	toEdge, toServer []flight
	claims           []*walkClaim
	admitted         admission
	diskFull         atomic.Bool

	// The model of the current claim code. cancelled is set once a
	// server of this version was told the code is cancelled: removed at
	// the edge while connected, left, or another edge key pinned.
	// reservedBy and reservedVia are the account a claim this version
	// admitted reserved the code for, and the edge key it came through.
	// owners counts the server's owner going from none to one with this
	// code; ownersAtCancel and recordedAtCancel hold the counts then.
	cancelled        bool
	reservedBy       *edgeproto.Principal
	reservedVia      ed25519.PublicKey
	owners           int
	hadOwner         bool
	ownersAtCancel   int
	recordedAtCancel int
	// legacy is set once a claim was recorded without the edge's
	// confirmation: the older binary's, or one through an edge rolled
	// back to a version that does not confirm claims.
	legacy    bool
	noRerun   bool
	lastClaim error
}

func (w *claimWalk) fail(format string, args ...any) {
	w.t.Helper()
	w.t.Fatalf("seed %d (rerun with -claim-seed=%d): %s\nsteps:\n  %s", w.seed, w.seed, fmt.Sprintf(format, args...), strings.Join(w.steps, "\n  "))
}

func (w *claimWalk) step(format string, args ...any) {
	w.steps = append(w.steps, fmt.Sprintf(format, args...))
}

// newClaimWalk is a server with a pinned edge key, connected to that
// edge, which confirms claims, and an issued claim code.
func newClaimWalk(t testing.TB, seed uint64, dir string) *claimWalk {
	t.Helper()
	w := &claimWalk{t: t, seed: seed, rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), dir: dir, sshd: newFakeSSH()}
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
func (w *claimWalk) startServer() {
	a, err := New(Config{EdgeURL: "https://edge.invalid", DataDir: w.dir, SSH: w.sshd, HostKey: walkHostKey})
	if err != nil {
		w.t.Fatal(err)
	}
	a.state.failWrite = func(name string) error {
		if w.diskFull.Load() && filepath.Base(name) == ownerFile {
			return errDiskFull
		}
		return nil
	}
	// A lost claim waits for the walk's next connection, or the stop.
	a.retryWait = time.Hour
	ctx, stop := context.WithCancel(context.Background())
	a.runCtx = ctx
	w.a, w.stop = a, stop
}

// issue is `cloudfield-server edge claim-code`; a new code starts the
// model again.
func (w *claimWalk) issue() {
	w.t.Helper()
	code, _, err := w.a.state.IssueClaimCode(w.a.serverID, "", time.Now())
	if err != nil {
		w.step("  claim-code refused: %v", err)
		return
	}
	w.code = code
	w.cancelled, w.reservedBy, w.reservedVia, w.owners = false, nil, nil, 0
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

// poll notes whether the claim c ended, without waiting.
func (w *claimWalk) poll(c *walkClaim) {
	if c.ended {
		return
	}
	select {
	case c.err = <-c.done:
		c.ended = true
	default:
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
	state := edgeproto.StateUnclaimed
	if w.edge.owner != nil {
		state = edgeproto.StateClaimed
	}
	w.conn = newScriptConn()
	s := &session{c: w.conn, edgeKey: w.edge.key, confirmsClaims: w.edge.confirms && !w.old, since: time.Now(), beats: make(chan time.Time, 1),
		transfers: map[string]chan edgeproto.OwnerTransferResult{}, claims: map[string]chan edgeproto.ClaimResult{}, settled: make(chan struct{})}
	w.s = s
	if w.old {
		w.oldReconcile(s, state)
	} else if err := reconcile(w, s, state); err != nil {
		w.fail("reconcile at enrollment: %v", err)
	}
	w.a.setLive(s)
	w.takeWritten()
}

// disconnect ends the live control connection with cause: what is on its
// way on it is lost. Each claim waiting on it has stopped waiting once
// the record no longer holds it.
func (w *claimWalk) disconnect(cause string) {
	w.t.Helper()
	if w.s == nil {
		return
	}
	old := w.s
	_ = w.conn.CloseNow()
	w.s = nil
	endSession(w, old, errors.New(cause))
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
			w.untilNotPending(c)
		}
	}
}

// untilNotPending waits until the claim record no longer holds c as the
// claim waiting for the edge.
func (w *claimWalk) untilNotPending(c *walkClaim) {
	w.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec, _, err := w.a.state.ClaimCode()
		if err != nil {
			w.fail("claim record: %v", err)
		}
		if rec.Pending == nil || rec.Pending.ConnID != c.connID || c.a != w.a {
			return
		}
		if time.Now().After(deadline) {
			w.fail("the claim on %s still waits after its connection ended", c.connID)
		}
		time.Sleep(time.Millisecond)
	}
}

// shouldEnd reports whether the claim c has nothing left to wait for:
// its server stopped, or its connection ended and the edge acknowledged
// what a later connection reconciled.
func (w *claimWalk) shouldEnd(c *walkClaim) bool {
	switch {
	case c.a != w.a:
		return true
	case c.s == w.s:
		return false
	}
	return w.s != nil && !w.old && sessionSettled(w.s)
}

// reap ends a connection the server closed, waits for each claim with
// nothing left to wait for, and checks each claim that ended.
func (w *claimWalk) reap() {
	w.t.Helper()
	if w.s != nil && w.conn.isClosed() {
		w.disconnect("the server closed the control connection")
	}
	for _, c := range w.running() {
		switch {
		case c.a != w.a:
			// Its server stopped, and its claimant's connection with it.
			w.await(c)
			c.checked = true
		case w.shouldEnd(c):
			w.await(c)
		default:
			w.poll(c)
		}
	}
	for _, c := range w.claims {
		if c.ended && !c.checked {
			c.checked = true
			w.claimEnded(c)
		}
	}
}

// claimEnded checks what the claimant of c was told: told to run the
// same command again, that command must be able to claim now.
func (w *claimWalk) claimEnded(c *walkClaim) {
	w.t.Helper()
	if c.err == nil || !strings.Contains(c.err.Error(), rerunAdvice) {
		return
	}
	principal := edgeproto.AccountPrincipal(c.account)
	why := ""
	switch {
	case w.s == nil:
		why = "the server is not connected to the edge"
	case w.old:
		why = "the server runs the older binary"
	case w.edge.owner != nil:
		why = fmt.Sprintf("the edge records the owner %v, so it refuses the claim connection", *w.edge.owner)
	case c.code != w.code:
		why = "the claim code was replaced"
	case !w.codeLiveFor(principal):
		why = "the claim code cannot claim for this account"
	}
	if why != "" {
		w.fail("the claim on %s was told %q, but running the same command again cannot claim: %s", c.connID, c.err, why)
	}
}

// codeLiveFor reports whether the model holds the current claim code
// usable for account through the pinned key.
func (w *claimWalk) codeLiveFor(account edgeproto.Principal) bool {
	w.t.Helper()
	rec, ok, err := w.a.state.ClaimCode()
	if err != nil {
		w.fail("claim record: %v", err)
	}
	pin, err := w.a.state.PinnedKey()
	if err != nil {
		w.fail("pinned key: %v", err)
	}
	return !w.cancelled && ok && rec.AttemptsLeft > 0 && time.Now().Before(rec.ExpiresAt) &&
		(w.reservedBy == nil || *w.reservedBy == account && w.reservedVia.Equal(pin))
}

// codeRefusesFor reports whether the model holds the current claim code
// unable to claim for account by any server: cancelled, or reserved for
// another account or through another edge key.
func (w *claimWalk) codeRefusesFor(account edgeproto.Principal) bool {
	w.t.Helper()
	pin, err := w.a.state.PinnedKey()
	if err != nil {
		w.fail("pinned key: %v", err)
	}
	return w.cancelled || w.reservedBy != nil && (*w.reservedBy != account || !w.reservedVia.Equal(pin))
}

// claim opens a claim connection for account and presents the code, as
// the client does; the edge admits it only while it records no owner.
func (w *claimWalk) claim(account edgeproto.Account) {
	w.t.Helper()
	w.claimWith(account, w.code, claimOK)
}

// claimWith is claim presenting code, with admit as the server's
// admission of the claimant.
func (w *claimWalk) claimWith(account edgeproto.Account, code string, admit func(string) error) {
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
	admitting := func(admin string) error {
		err := admit(admin)
		w.admitted.set(err)
		return err
	}
	if w.old {
		w.lastClaim = w.oldClaim(account, connID, code, admitting)
		if called, err := w.admitted.take(); called && err == nil {
			w.legacy = true
		}
		w.takeWritten()
		return
	}
	grant := edgeproto.Grant{ConnID: connID, Account: account, DeviceID: "dev-1", Kind: edgeproto.KindClaim}
	c := &walkClaim{a: w.a, s: w.s, connID: connID, code: code, account: account, done: make(chan error, 1)}
	w.conn.drain()
	attempt := w.a.claimAttempt(w.s, grant)
	go func() { c.done <- attempt(code, admitting) }()
	conn := w.conn
	select {
	case <-conn.wrote:
		w.claims = append(w.claims, c)
		if !w.s.confirmsClaims {
			w.legacy = true
			w.await(c)
			w.lastClaim = c.err
		}
	case c.err = <-c.done:
		c.ended = true
		w.lastClaim = c.err
	case <-time.After(5 * time.Second):
		w.fail("the claim on %s neither reported nor ended", connID)
	}
	called, err := w.admitted.take()
	switch {
	case !called:
	case err == nil || errors.Is(err, errCrash):
		p := edgeproto.AccountPrincipal(account)
		w.reservedBy, w.reservedVia = &p, w.s.edgeKey
	}
	w.takeWritten()
}

// claimAndCrash is a claim by account during whose admission the server
// stops: the data directory is left as it was then.
func (w *claimWalk) claimAndCrash(account edgeproto.Account) {
	w.t.Helper()
	crashed := w.dir + "-crashed"
	if err := os.RemoveAll(crashed); err != nil {
		w.fail("clear the crash copy: %v", err)
	}
	took := false
	w.claimWith(account, w.code, func(string) error {
		took = true
		if err := os.CopyFS(crashed, os.DirFS(w.dir)); err != nil {
			return err
		}
		return errCrash
	})
	if !took {
		w.step("  %v", w.lastClaim)
		return
	}
	w.disconnect("the server stopped")
	w.stop()
	if err := os.RemoveAll(w.dir); err != nil {
		w.fail("remove the data directory: %v", err)
	}
	if err := os.Rename(crashed, w.dir); err != nil {
		w.fail("restore the data directory as the crash left it: %v", err)
	}
	for _, c := range w.running() {
		c.ended, c.checked = true, true
	}
	w.startServer()
}

// oldClaimCode is the claim record as the binary from before this
// change reads and writes it.
type oldClaimCode struct {
	Hash         string    `json:"hash"`
	ExpiresAt    time.Time `json:"expires_at"`
	AttemptsLeft int       `json:"attempts_left"`
	Admin        string    `json:"admin,omitempty"`
}

// oldClaim is a claim as the binary from before this change runs it
// (State.attemptClaim and Agent.claimAttempt at ab325649c): it records
// the owner once its report is written.
func (w *claimWalk) oldClaim(account edgeproto.Account, connID, presented string, admit func(string) error) error {
	st := w.a.state
	unlock, err := st.lock()
	if err != nil {
		return err
	}
	defer unlock()
	o, err := st.Owner()
	if err != nil || o != nil {
		return cmpErr(err, edgeproto.RefusalClaimed)
	}
	var c oldClaimCode
	ok, err := st.read(claimFile, &c)
	switch {
	case err != nil:
		return err
	case !ok:
		return edgeproto.RefusalClaimWrong
	case time.Now().After(c.ExpiresAt):
		if c.Hash != "" {
			c.Hash = ""
			if err = st.write(claimFile, c); err != nil {
				return err
			}
		}
		return edgeproto.RefusalClaimExpired
	case c.Hash == "" || c.AttemptsLeft <= 0:
		return edgeproto.RefusalClaimExhausted
	}
	normalized, _, err := edgeproto.ParseClaimCode(presented)
	match := err == nil && subtle.ConstantTimeCompare([]byte(edgeproto.HashToken(normalized)), []byte(c.Hash)) == 1
	c.AttemptsLeft--
	if !match {
		refusal := edgeproto.RefusalClaimWrong
		if c.AttemptsLeft == 0 {
			c.Hash = ""
			refusal = edgeproto.RefusalClaimExhausted
		}
		return errors.Join(refusal, st.write(claimFile, c))
	}
	if err := admit(c.Admin); err != nil {
		return errors.Join(err, st.write(claimFile, c))
	}
	if err := w.s.send(edgeproto.Claimed{ConnID: connID, Owner: edgeproto.AccountPrincipal(account)}); err != nil {
		return errors.Join(err, st.write(claimFile, c))
	}
	return errors.Join(st.writeOwner(account), st.remove(claimFile))
}

func cmpErr(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}

// oldReconcile is reconcileOwner of the binary from before this change.
func (w *claimWalk) oldReconcile(s *session, state string) {
	w.t.Helper()
	owner, err := w.a.state.Owner()
	if err != nil {
		w.fail("owner: %v", err)
	}
	switch {
	case state == edgeproto.StateUnclaimed && owner != nil:
		err = w.a.state.ClearOwner()
	case state == edgeproto.StateUnclaimed:
	case owner != nil:
		err = s.send(edgeproto.OwnerTransferred{ID: edgeproto.NewConnID(), Owner: edgeproto.AccountPrincipal(*owner)})
	default:
		err = s.send(edgeproto.Ownerless{})
	}
	if err != nil {
		w.fail("older reconcile: %v", err)
	}
}

// deliverToEdge has the edge read f, as internal/edge/relay does, when f
// came on the server's current connection.
func (w *claimWalk) deliverToEdge(f flight) {
	if f.s != w.s {
		return
	}
	e := w.edge
	switch m := f.m.(type) {
	case edgeproto.Claimed:
		g, ok := e.grants[m.ConnID]
		if !m.Confirm {
			if ok && g == m.Owner && e.owner == nil {
				e.owner, e.recorded = &g, append(e.recorded, g)
			}
			delete(e.grants, m.ConnID)
			return
		}
		res := edgeproto.ClaimResult{ConnID: m.ConnID, Owner: m.Owner}
		switch {
		case ok && g != m.Owner:
			delete(e.grants, m.ConnID)
			res.Error = "ownership report refused: the owner is not the account connection " + m.ConnID + " was opened for"
		case !ok && (e.owner == nil || *e.owner != m.Owner):
			res.Error = "ownership report refused: no claim grant remains for connection " + m.ConnID + "; the owner was not recorded"
		case !ok:
		case e.owner != nil && *e.owner != g:
			delete(e.grants, m.ConnID)
			res.Error = "ownership report refused: " + string(edgeproto.RefusalClaimed)
		default:
			delete(e.grants, m.ConnID)
			if e.owner == nil {
				e.owner, e.recorded = &g, append(e.recorded, g)
			}
		}
		w.toServer = append(w.toServer, flight{f.s, res})
	case edgeproto.OwnerTransferred:
		res := edgeproto.OwnerTransferResult{ID: m.ID, Owner: m.Owner}
		if e.owner == nil {
			res.Error = "ownership report refused: this server was never claimed at this edge"
		} else {
			o := m.Owner
			e.owner = &o
		}
		w.toServer = append(w.toServer, flight{f.s, res})
	case edgeproto.Ownerless:
		e.owner = nil
	case edgeproto.Ping:
		w.toServer = append(w.toServer, flight{f.s, edgeproto.Pong{}})
	}
}

// deliverToServer has the server read f, as Agent.serve does, when f came
// on its current connection, and waits for what it ends.
func (w *claimWalk) deliverToServer(f flight) {
	w.t.Helper()
	if f.s != w.s {
		return
	}
	switch m := f.m.(type) {
	case edgeproto.ClaimResult:
		f.s.claimAnswerArrived(m)
		w.untilAnswerApplied(f.s, m.ConnID)
		w.takeWritten()
	case edgeproto.Pong:
		serverReadsPong(w, f.s)
	case edgeproto.OwnerTransferResult:
		f.s.transferAnswered(m)
	}
	w.reap()
}

// untilAnswerApplied waits until the claim on connID that waited on s
// ended, or closed s.
func (w *claimWalk) untilAnswerApplied(s *session, connID string) {
	w.t.Helper()
	for _, c := range w.running() {
		if c.s != s || c.connID != connID {
			continue
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			w.poll(c)
			if c.ended || w.conn.isClosed() {
				return
			}
			if time.Now().After(deadline) {
				w.fail("the claim on %s neither ended nor closed its connection after its answer", connID)
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// settle delivers everything on its way, both ways, until nothing is.
func (w *claimWalk) settle() {
	w.t.Helper()
	for i := 0; len(w.toEdge)+len(w.toServer) > 0; i++ {
		if i > 100 {
			w.fail("messages kept coming: %d to the edge, %d to the server", len(w.toEdge), len(w.toServer))
		}
		for len(w.toEdge) > 0 {
			f := w.toEdge[0]
			w.toEdge = w.toEdge[1:]
			w.deliverToEdge(f)
		}
		for len(w.toServer) > 0 {
			f := w.toServer[0]
			w.toServer = w.toServer[1:]
			w.deliverToServer(f)
		}
	}
	w.reap()
}

// transfer runs `server.owner.transfer` to to, with its answer delivered.
func (w *claimWalk) transfer(to edgeproto.Account) {
	w.t.Helper()
	done := make(chan error, 1)
	w.conn.drain()
	go func() { done <- w.a.TransferOwner(to) }()
	select {
	case <-w.conn.wrote:
	case err := <-done:
		w.step("  transfer refused: %v", err)
		return
	case <-time.After(5 * time.Second):
		w.fail("the transfer neither reported nor ended")
	}
	w.takeWritten()
	// The transfer holds the state lock until its answer: deliver only
	// its report and its answer.
	var report flight
	for i := len(w.toEdge) - 1; i >= 0; i-- {
		f := w.toEdge[i]
		if m, ok := f.m.(edgeproto.OwnerTransferred); ok && m.Owner == edgeproto.AccountPrincipal(to) {
			report = f
			w.toEdge = append(w.toEdge[:i:i], w.toEdge[i+1:]...)
			break
		}
	}
	n := len(w.toServer)
	w.deliverToEdge(report)
	answer := w.toServer[n]
	w.toServer = w.toServer[:n]
	answer.s.transferAnswered(answer.m.(edgeproto.OwnerTransferResult))
	select {
	case err := <-done:
		w.step("  transfer: %v", err)
	case <-time.After(5 * time.Second):
		w.fail("the transfer did not end")
	}
}

// removeAtEdge is the owner removing the server on the edge's Servers
// page: the row and the claim grants go, and a connected server is told.
func (w *claimWalk) removeAtEdge() {
	w.t.Helper()
	w.edge.owner = nil
	w.edge.grants = map[string]edgeproto.Principal{}
	if w.s == nil {
		return
	}
	if w.old {
		if err := w.a.state.ClearOwner(); err != nil {
			w.fail("older Unenroll: %v", err)
		}
	} else {
		if err := w.a.unenrolled(w.s.edgeKey); err == nil {
			w.fail("unenrolled did not end the session")
		}
		w.markCancelled()
	}
	w.disconnect("the owner removed this server at the edge")
}

// removeWhileApplied is the owner removing the server while the server
// applies the edge's answer to a claim: Unenroll runs after the answer
// recorded the owner and before the claim records the edge's state.
func (w *claimWalk) removeWhileApplied() {
	w.t.Helper()
	f := w.toServer[0]
	w.toServer = w.toServer[1:]
	m := f.m.(edgeproto.ClaimResult)
	var c *walkClaim
	for _, r := range w.running() {
		if r.s == f.s && r.connID == m.ConnID {
			c = r
		}
	}
	a := w.a
	a.edgeStateMu.Lock()
	f.s.claimAnswerArrived(m)
	deadline := time.Now().Add(5 * time.Second)
	for {
		w.poll(c)
		if c.ended || w.serverOwner() != nil {
			break
		}
		if time.Now().After(deadline) {
			a.edgeStateMu.Unlock()
			w.fail("the answer to the claim on %s was not applied", m.ConnID)
		}
		time.Sleep(time.Millisecond)
	}
	// What unenrolled does, with the edge-state lock the claim waits for.
	a.closeRelayed()
	err := a.state.forgetClaim(f.s.edgeKey, false)
	a.mu.Lock()
	a.edgeReports++
	a.edgeState = edgeproto.StateUnclaimed
	a.mu.Unlock()
	err = errors.Join(err, a.state.writeEdgeState(a.serverID, edgeproto.StateUnclaimed))
	a.edgeStateMu.Unlock()
	if err != nil {
		w.fail("unenroll: %v", err)
	}
	w.await(c)
	w.step("  claim: %v", c.err)
	if got := a.EdgeState(); got != edgeproto.StateUnclaimed {
		w.fail("edge state %q after the owner removed the server as the claim was applied, want %q", got, edgeproto.StateUnclaimed)
	}
	w.edge.owner = nil
	w.edge.grants = map[string]edgeproto.Principal{}
	w.markCancelled()
	w.disconnect("the owner removed this server at the edge")
}

// failOwnerWrite delivers the edge's answer to a claim while the server
// cannot write the owner.
func (w *claimWalk) failOwnerWrite() {
	w.t.Helper()
	f := w.toServer[0]
	w.toServer = w.toServer[1:]
	w.diskFull.Store(true)
	f.s.claimAnswerArrived(f.m.(edgeproto.ClaimResult))
	w.untilAnswerApplied(f.s, f.m.(edgeproto.ClaimResult).ConnID)
	w.diskFull.Store(false)
	w.takeWritten()
}

// leave is `cloudfield-server edge leave`, whose enrollment displaces the
// running server's connection.
func (w *claimWalk) leave() {
	w.t.Helper()
	w.disconnect("replaced by edge leave")
	w.edge.owner = nil
	w.edge.grants = map[string]edgeproto.Principal{}
	if err := errors.Join(w.a.setEdgeState(edgeproto.StateUnclaimed), w.a.state.forgetClaim(w.edge.key, true)); err != nil {
		w.fail("leave: %v", err)
	}
	w.markCancelled()
}

// trustOther is `cloudfield-server edge trust` pinning the key of another
// edge, which the server then connects to; older is the console binary
// from before this change, which leaves the claim record.
func (w *claimWalk) trustOther(older bool) {
	w.t.Helper()
	key := newWalkKey(w.t)
	var kept []byte
	if older {
		data, err := os.ReadFile(w.a.state.path(claimFile))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			w.fail("read the claim record: %v", err)
		}
		kept = data
	}
	if err := trustKey(w.a.state, key); err != nil {
		w.fail("edge trust: %v", err)
	}
	if kept != nil {
		if err := os.WriteFile(w.a.state.path(claimFile), kept, 0o600); err != nil {
			w.fail("keep the claim record: %v", err)
		}
	} else {
		w.markCancelled()
	}
	w.disconnect("edge trust pinned another key")
	w.edge = &walkEdge{key: key, confirms: true, grants: map[string]edgeproto.Principal{}}
	w.edges = append(w.edges, w.edge)
	w.recordedAtCancel = 0
}

// restartEdge loses the claim grants the edge keeps in memory and every
// connection to it.
func (w *claimWalk) restartEdge() {
	w.t.Helper()
	w.edge.grants = map[string]edgeproto.Principal{}
	w.disconnect("the edge restarted")
}

// restartServer is a new server process, of the version old names, over
// the same data directory: what the old one waited for is gone with it.
func (w *claimWalk) restartServer(old bool) {
	w.t.Helper()
	w.disconnect("the server stopped")
	w.stop()
	w.old = old
	w.startServer()
	w.reap()
}

// expire makes the claim code's time run out.
func (w *claimWalk) expire() {
	w.t.Helper()
	path := w.a.state.path(claimFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var rec map[string]any
	if err == nil {
		err = json.Unmarshal(data, &rec)
	}
	if err == nil {
		rec["expires_at"] = time.Now().Add(-time.Second)
		data, err = json.Marshal(rec)
	}
	if err == nil {
		err = os.WriteFile(path, data, 0o600)
	}
	if err != nil {
		w.fail("expire the claim code: %v", err)
	}
}

func (w *claimWalk) markCancelled() {
	if w.cancelled {
		return
	}
	w.cancelled = true
	w.ownersAtCancel = w.owners
	w.recordedAtCancel = len(w.edge.recorded)
}

func (w *claimWalk) serverOwner() *edgeproto.Account {
	w.t.Helper()
	o, err := w.a.state.Owner()
	if err != nil {
		w.fail("owner: %v", err)
	}
	return o
}

// check holds after every step.
func (w *claimWalk) check() {
	w.t.Helper()
	owner := w.serverOwner()
	if owner != nil && (*owner == mallory || *owner == carol) {
		w.fail("the server is owned by %s, an account the code was not for", owner.Login)
	}
	if owner != nil && !w.hadOwner {
		w.owners++
	}
	w.hadOwner = owner != nil
	if w.owners > 1 {
		w.fail("the server was claimed twice with one code")
	}
	for _, e := range w.edges {
		for _, p := range e.recorded {
			if p == edgeproto.AccountPrincipal(mallory) || p == edgeproto.AccountPrincipal(carol) {
				w.fail("the edge recorded a claim by %v", p)
			}
		}
	}
	if w.cancelled {
		if w.owners != w.ownersAtCancel || len(w.edge.recorded) != w.recordedAtCancel {
			w.fail("the claim code claimed after the server was told it was cancelled")
		}
		if c, ok, err := w.a.state.ClaimCode(); err != nil || ok && c.Usable(time.Now()) {
			w.fail("claim code after the server was told it was cancelled: %+v, %v, %v", c, ok, err)
		}
	}
	w.checkRerun()
}

// fork is a copy of the walk, its data directory and its edges, with
// nothing running: a server restart.
func (w *claimWalk) fork() *claimWalk {
	w.t.Helper()
	dir := w.dir + "-rerun"
	if err := os.RemoveAll(dir); err != nil {
		w.fail("clear the copy: %v", err)
	}
	if err := os.CopyFS(dir, os.DirFS(w.dir)); err != nil {
		w.fail("copy the data directory: %v", err)
	}
	c := &claimWalk{t: w.t, seed: w.seed, steps: w.steps, dir: dir, sshd: w.sshd, old: w.old, code: w.code, cancelled: w.cancelled,
		reservedBy: w.reservedBy, reservedVia: w.reservedVia, legacy: w.legacy, noRerun: true}
	for _, e := range w.edges {
		ce := e.clone()
		c.edges = append(c.edges, ce)
		if e == w.edge {
			c.edge = ce
		}
	}
	c.startServer()
	return c
}

// checkRerun runs, on a copy, a server restart, everything on its way
// delivered, and the claimant running the same command again. It ends
// with the claimant as the owner at the server and at the edge while the
// code is usable for them, and claims nothing once the code was
// cancelled or bound to another edge key.
func (w *claimWalk) checkRerun() {
	w.t.Helper()
	if w.noRerun {
		return
	}
	c := w.fork()
	defer c.stop()
	c.connect()
	c.settle()
	owner := c.serverOwner()
	if owner != nil {
		if c.edge.owner == nil || *c.edge.owner != edgeproto.AccountPrincipal(*owner) {
			c.fail("after a restart and settling, the server's owner is %+v and the edge's %+v", owner, c.edge.owner)
		}
		c.disconnect("done")
		return
	}
	principal := edgeproto.AccountPrincipal(alice)
	live := !c.old && c.codeLiveFor(principal)
	refuse := c.codeRefusesFor(principal)
	c.step("check: the same command again")
	c.claim(alice)
	c.settle()
	c.reap()
	owner = c.serverOwner()
	claimed := owner != nil && *owner == alice && c.edge.owner != nil && *c.edge.owner == principal
	switch {
	case live && !claimed:
		c.fail("the same command again ended with %v; owner at the server %+v, at the edge %+v", c.lastClaimEnded(), owner, c.edge.owner)
	case refuse && owner != nil:
		c.fail("the same command again claimed with a code that was cancelled or reserved through another edge key")
	}
	c.disconnect("done")
	for _, r := range c.running() {
		c.await(r)
	}
}

// lastClaimEnded is the error the latest claim ended with.
func (w *claimWalk) lastClaimEnded() error {
	w.t.Helper()
	if len(w.claims) == 0 {
		return w.lastClaim
	}
	c := w.claims[len(w.claims)-1]
	w.await(c)
	return c.err
}

// finish settles the live connection and checks that the server and the
// edge agree on the owner without a new connection, then stops the
// server and waits for every claim.
func (w *claimWalk) finish() {
	w.t.Helper()
	w.settle()
	if w.s != nil && !w.old && !w.legacy && w.edge.confirms && len(w.running()) == 0 {
		owner := w.serverOwner()
		var p *edgeproto.Principal
		if owner != nil {
			o := edgeproto.AccountPrincipal(*owner)
			p = &o
		}
		if (p == nil) != (w.edge.owner == nil) || p != nil && *p != *w.edge.owner {
			w.fail("on the live connection the server's owner is %+v and the edge's %+v", owner, w.edge.owner)
		}
	}
	w.disconnect("done")
	w.stop()
	for _, c := range w.running() {
		w.await(c)
	}
}

// walkStep is one thing that can happen, when it can.
type walkStep struct {
	name string
	can  func(w *claimWalk) bool
	do   func(w *claimWalk)
}

func always(*claimWalk) bool { return true }

// headClaimAnswer reports whether the next message to the server is the
// edge recording a claim that waits for it on the live connection.
func headClaimAnswer(w *claimWalk) bool {
	if w.old || w.s == nil || len(w.toServer) == 0 || w.toServer[0].s != w.s {
		return false
	}
	m, ok := w.toServer[0].m.(edgeproto.ClaimResult)
	if !ok || m.Error != "" {
		return false
	}
	for _, c := range w.running() {
		if c.s == w.s && c.connID == m.ConnID {
			return true
		}
	}
	return false
}

func newOnly(w *claimWalk) bool { return !w.old }

var walkSteps = []walkStep{
	{"claim as the claimant", always, func(w *claimWalk) { w.claim(alice); w.step("  %v", w.lastClaim) }},
	{"claim as the claimant, the server refuses the admission", always, func(w *claimWalk) {
		w.claimWith(alice, w.code, func(string) error { return errAdmissionRefused })
		w.step("  %v", w.lastClaim)
	}},
	{"claim as the claimant, the server stops during the admission", newOnly, func(w *claimWalk) { w.claimAndCrash(alice) }},
	{"claim as an account the server refuses", always, func(w *claimWalk) {
		w.claimWith(carol, w.code, func(string) error { return errAdmissionRefused })
		w.step("  %v", w.lastClaim)
	}},
	{"claim as a second account", func(w *claimWalk) bool { return w.reservedBy != nil }, func(w *claimWalk) {
		w.claim(mallory)
		w.step("  %v", w.lastClaim)
	}},
	{"claim with a wrong code", always, func(w *claimWalk) {
		w.claimWith(alice, wrongCode(w.code), claimOK)
		w.step("  %v", w.lastClaim)
	}},
	{"deliver to the edge", func(w *claimWalk) bool { return len(w.toEdge) > 0 }, func(w *claimWalk) {
		f := w.toEdge[0]
		w.toEdge = w.toEdge[1:]
		w.step("  %T", f.m)
		w.deliverToEdge(f)
	}},
	{"deliver to the server", func(w *claimWalk) bool { return len(w.toServer) > 0 }, func(w *claimWalk) {
		f := w.toServer[0]
		w.toServer = w.toServer[1:]
		w.step("  %T", f.m)
		w.deliverToServer(f)
	}},
	{"the owner write fails as the edge's answer arrives", headClaimAnswer, func(w *claimWalk) { w.failOwnerWrite() }},
	{"the owner removes the server as the edge's answer is applied", headClaimAnswer, func(w *claimWalk) { w.removeWhileApplied() }},
	{"lose the edge's answer; the claim's wait ends the connection", func(w *claimWalk) bool { return len(w.toServer) > 0 }, func(w *claimWalk) {
		w.toServer = w.toServer[1:]
		w.disconnect("the edge did not answer the claim")
	}},
	{"the edge closes the connection on a database fault", func(w *claimWalk) bool { return w.s != nil }, func(w *claimWalk) {
		w.disconnect("ownership report refused: internal error")
	}},
	{"replace the connection", func(w *claimWalk) bool { return w.s != nil }, func(w *claimWalk) {
		w.disconnect("replaced by a move probe")
		w.connect()
	}},
	{"disconnect", func(w *claimWalk) bool { return w.s != nil }, func(w *claimWalk) { w.disconnect("the connection dropped") }},
	{"connect", func(w *claimWalk) bool { return w.s == nil }, func(w *claimWalk) { w.connect() }},
	{"restart the edge", always, func(w *claimWalk) { w.restartEdge() }},
	{"restart the server", always, func(w *claimWalk) { w.restartServer(w.old) }},
	{"roll the server back to the binary from before this change", func(w *claimWalk) bool { return !w.old && w.rng.IntN(3) == 0 }, func(w *claimWalk) {
		w.restartServer(true)
	}},
	{"upgrade the server again", func(w *claimWalk) bool { return w.old }, func(w *claimWalk) { w.restartServer(false) }},
	{"remove the server at the edge", func(w *claimWalk) bool { return w.edge.owner != nil }, func(w *claimWalk) { w.removeAtEdge() }},
	{"transfer the owner", func(w *claimWalk) bool {
		return !w.old && w.s != nil && len(w.toEdge)+len(w.toServer) == 0 && w.serverOwner() != nil
	}, func(w *claimWalk) { w.transfer(bob) }},
	{"edge trust pins another key", func(w *claimWalk) bool { return w.rng.IntN(4) == 0 }, func(w *claimWalk) { w.trustOther(false) }},
	{"edge trust of the binary from before this change pins another key", func(w *claimWalk) bool { return w.rng.IntN(4) == 0 }, func(w *claimWalk) {
		w.trustOther(true)
	}},
	{"edge leave", func(w *claimWalk) bool { return w.rng.IntN(4) == 0 }, func(w *claimWalk) { w.leave() }},
	{"the claim code expires", func(w *claimWalk) bool { return w.rng.IntN(4) == 0 }, func(w *claimWalk) { w.expire() }},
	{"issue a new claim code", func(w *claimWalk) bool { return w.rng.IntN(3) == 0 }, func(w *claimWalk) { w.issue() }},
	{"roll the edge back to a version that does not confirm claims", func(w *claimWalk) bool { return w.edge.confirms && w.rng.IntN(4) == 0 }, func(w *claimWalk) {
		w.edge.confirms = false
		w.disconnect("the edge restarted")
	}},
}

// walk runs one seed.
func walk(t testing.TB, seed uint64, dir string) {
	w := newClaimWalk(t, seed, dir)
	for range 8 + w.rng.IntN(24) {
		var can []walkStep
		for _, s := range walkSteps {
			if s.can(w) {
				can = append(can, s)
			}
		}
		s := can[w.rng.IntN(len(can))]
		w.step("%s", s.name)
		s.do(w)
		w.reap()
		w.check()
	}
	w.finish()
}

// walkRoot is where the walk keeps its data directories: in memory when
// /dev/shm is there, since the state syncs every write and a walk writes
// thousands of times.
func walkRoot(t *testing.T) string {
	if fi, err := os.Stat("/dev/shm"); err == nil && fi.IsDir() {
		root, err := os.MkdirTemp("/dev/shm", "claim-walk-")
		if err == nil {
			t.Cleanup(func() { _ = os.RemoveAll(root) })
			return root
		}
	}
	return t.TempDir()
}

func quietLogs(t *testing.T) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

// TestClaimWalk runs -claim-seeds seeds of the claim walk, or the one
// -claim-seed (or CLAIM_SEED) names.
func TestClaimWalk(t *testing.T) {
	quietLogs(t)
	seeds := make([]uint64, 0, *claimSeeds)
	switch env := os.Getenv("CLAIM_SEED"); {
	case *claimSeed != 0:
		seeds = append(seeds, *claimSeed)
	case env != "":
		seed, err := strconv.ParseUint(env, 10, 64)
		if err != nil {
			t.Fatalf("CLAIM_SEED: %v", err)
		}
		seeds = append(seeds, seed)
	default:
		base := uint64(time.Now().UnixNano())
		for i := range *claimSeeds {
			seeds = append(seeds, base+uint64(i))
		}
	}
	root := walkRoot(t)
	for _, seed := range seeds {
		dir := filepath.Join(root, strconv.FormatUint(seed, 10))
		walk(t, seed, dir)
		if err := errors.Join(os.RemoveAll(dir), os.RemoveAll(dir+"-rerun"), os.RemoveAll(dir+"-crashed")); err != nil {
			t.Fatal(err)
		}
	}
}

// deliverNext delivers the first message on its way to the edge.
func (w *claimWalk) deliverNext() {
	w.t.Helper()
	if len(w.toEdge) == 0 {
		w.fail("nothing on its way to the edge")
	}
	f := w.toEdge[0]
	w.toEdge = w.toEdge[1:]
	w.deliverToEdge(f)
}

// deliverToEdgeUntil delivers the messages on their way to the edge up to
// and including the first of type T.
func deliverToEdgeUntil[T edgeproto.Message](w *claimWalk) {
	w.t.Helper()
	for len(w.toEdge) > 0 {
		f := w.toEdge[0]
		w.toEdge = w.toEdge[1:]
		w.deliverToEdge(f)
		if _, ok := f.m.(T); ok {
			return
		}
	}
	var zero T
	w.fail("no %T on its way to the edge", zero)
}

// owned fails unless the server and the edge both record want.
func (w *claimWalk) owned(want edgeproto.Account) {
	w.t.Helper()
	if o := w.serverOwner(); o == nil || *o != want || w.edge.owner == nil || *w.edge.owner != edgeproto.AccountPrincipal(want) {
		w.fail("owner at the server %+v, at the edge %+v; want %s", o, w.edge.owner, want.Login)
	}
}

// claimRecord is the claim record, which must be there.
func (w *claimWalk) claimRecord() ClaimCode {
	w.t.Helper()
	rec, ok, err := w.a.state.ClaimCode()
	if err != nil || !ok {
		w.fail("claim record: %+v, %v, %v", rec, ok, err)
	}
	return rec
}

// setAttemptsLeft sets the claim code's attempts left.
func (w *claimWalk) setAttemptsLeft(n int) {
	w.t.Helper()
	rec := w.claimRecord()
	rec.AttemptsLeft = n
	if err := w.a.state.write(claimFile, rec); err != nil {
		w.fail("write the claim record: %v", err)
	}
}

// claimEndedWith is the error of the claim that reported last, once it
// ended.
func (w *claimWalk) claimEndedWith() error {
	w.t.Helper()
	w.reap()
	if len(w.claims) == 0 {
		w.fail("no claim reported")
	}
	c := w.claims[len(w.claims)-1]
	if !c.ended {
		w.fail("the claim on %s has not ended", c.connID)
	}
	return c.err
}

// stillWaits fails if the claim that reported last has ended.
func (w *claimWalk) stillWaits(when string) {
	w.t.Helper()
	w.reap()
	c := w.claims[len(w.claims)-1]
	if c.ended {
		w.fail("the claim on %s ended %s, with %v", c.connID, when, c.err)
	}
}

// TestClaimWalkCases runs the claim walk's scripted cases: the narrowed
// rules of #2017, and each point of its round-1 reviews the model can
// express.
func TestClaimWalkCases(t *testing.T) {
	quietLogs(t)
	root := walkRoot(t)
	for i, tc := range []struct {
		name string
		run  func(w *claimWalk)
	}{
		{"the edge records the claim, its answer is lost, and the same command claims", func(w *claimWalk) {
			w.claim(alice)
			w.deliverNext()
			w.disconnect("the connection dropped")
			w.check()
			w.connect()
			w.settle()
			err := w.claimEndedWith()
			if err == nil || !strings.Contains(err.Error(), rerunAdvice) {
				w.fail("claim whose answer was lost: %v, want it to say to run the same command again", err)
			}
			if w.edge.owner != nil {
				w.fail("the edge still records %v after the server connected again", *w.edge.owner)
			}
			w.claim(alice)
			w.settle()
			w.check()
			w.owned(alice)
			if _, ok, err := w.a.state.ClaimCode(); err != nil || ok {
				w.fail("claim code after the claim: %v, %v", ok, err)
			}
		}},
		{"Opus 1: a refused admission leaves the code for another account; a crash keeps it reserved", func(w *claimWalk) {
			w.claimWith(carol, w.code, func(string) error { return errAdmissionRefused })
			if !errors.Is(w.lastClaim, errAdmissionRefused) {
				w.fail("claim whose admission was refused: %v", w.lastClaim)
			}
			w.check()
			w.claimAndCrash(alice)
			w.connect()
			w.settle()
			w.check()
			w.claim(mallory)
			if w.lastClaim == nil || !strings.Contains(w.lastClaim.Error(), "already used by github account 1001") {
				w.fail("another account after a crash during the claimant's admission: %v", w.lastClaim)
			}
			w.claim(alice)
			w.settle()
			w.check()
			w.owned(alice)
		}},
		{"omp 1: a removal while the server is offline does not cancel the code; the claimant claims again", func(w *claimWalk) {
			w.claim(alice)
			w.deliverNext()
			w.disconnect("the connection dropped")
			w.removeAtEdge()
			w.connect()
			w.settle()
			w.check()
			if o := w.serverOwner(); o != nil || w.edge.owner != nil {
				w.fail("owner at the server %+v, at the edge %+v, after the removal; want none", o, w.edge.owner)
			}
			w.claim(alice)
			w.settle()
			w.owned(alice)
		}},
		{"omp 2: a rolled-back server binary cannot use a reserved code", func(w *claimWalk) {
			w.claim(alice)
			w.disconnect("the connection dropped")
			w.restartServer(true)
			w.connect()
			w.settle()
			w.claim(mallory)
			w.settle()
			w.check()
			if o := w.serverOwner(); o != nil {
				w.fail("the older binary recorded %+v with a code reserved for alice", o)
			}
			if !errors.Is(w.lastClaim, edgeproto.RefusalClaimExhausted) {
				w.fail("another account on the older binary: %v, want %v", w.lastClaim, edgeproto.RefusalClaimExhausted)
			}
			w.restartServer(false)
			w.connect()
			w.claim(alice)
			w.settle()
			w.owned(alice)
		}},
		{"omp 3: after an older edge trust kept the record, the reserved code does not claim through the new edge", func(w *claimWalk) {
			w.claim(alice)
			w.disconnect("the connection dropped")
			w.trustOther(true)
			w.connect()
			w.settle()
			w.claim(alice)
			err := w.lastClaim
			w.settle()
			if o := w.serverOwner(); o != nil {
				w.fail("the code reserved through the old edge key claimed through the new one: owner %+v", o)
			}
			if err == nil || !strings.Contains(err.Error(), "new code") || !strings.Contains(err.Error(), "--admin") {
				w.fail("claim through the new edge key: %v; want a new code from `edge claim-code --admin`", err)
			}
		}},
		{"omp 4: a failed owner write closes the connection, and the next one reconciles", func(w *claimWalk) {
			w.claim(alice)
			w.deliverNext()
			w.failOwnerWrite()
			if !w.conn.isClosed() {
				w.fail("the control connection stays open after the owner write failed")
			}
			w.reap()
			w.connect()
			w.settle()
			err := w.claimEndedWith()
			if err == nil || !strings.Contains(err.Error(), errDiskFull.Error()) || !strings.Contains(err.Error(), rerunAdvice) {
				w.fail("claim whose owner write failed: %v", err)
			}
			w.check()
			w.claim(alice)
			w.settle()
			w.owned(alice)
		}},
		{"omp 5: the rerun advice waits for the edge to acknowledge the owner drop", func(w *claimWalk) {
			w.claim(alice)
			w.deliverNext()
			w.disconnect("the connection dropped")
			w.stillWaits("before the server connected again")
			w.connect()
			w.stillWaits("on connecting, before the edge dropped the owner")
			deliverToEdgeUntil[edgeproto.Ownerless](w)
			if w.edge.owner != nil {
				w.fail("the edge kept the owner after Ownerless")
			}
			w.stillWaits("before the server knew the edge dropped the owner")
			w.settle()
			if err := w.claimEndedWith(); err == nil || !strings.Contains(err.Error(), rerunAdvice) {
				w.fail("claim once the edge dropped the owner: %v", err)
			}
		}},
		{"omp 5: without a new connection in time, the claimant is not told to run the command again", func(w *claimWalk) {
			w.a.retryWait = time.Millisecond
			w.claim(alice)
			w.deliverNext()
			w.disconnect("the connection dropped")
			err := w.lastClaimEnded()
			if err == nil || !strings.HasSuffix(err.Error(), claimNotReconnected) || strings.Contains(err.Error(), rerunAdvice) {
				w.fail("claim whose answer was lost, with no new connection: %v; want it to end with %q", err, claimNotReconnected)
			}
			w.reap()
			w.connect()
			w.settle()
			w.claim(alice)
			w.settle()
			w.owned(alice)
		}},
		{"omp 6: a removal as the answer is applied leaves the edge state unclaimed", func(w *claimWalk) {
			w.claim(alice)
			w.deliverNext()
			w.removeWhileApplied()
			w.check()
		}},
		{"omp 7: the claimant gets the real close cause before the advice", func(w *claimWalk) {
			w.claim(alice)
			w.disconnect("ownership report refused: internal error")
			w.connect()
			w.settle()
			err := w.claimEndedWith()
			if err == nil {
				w.fail("claim whose connection the edge closed ended without an error")
			}
			msg := err.Error()
			cause, advice := strings.Index(msg, "ownership report refused: internal error"), strings.Index(msg, rerunAdvice)
			if cause < 0 || advice < 0 || cause > advice {
				w.fail("claim whose connection the edge closed: %q; want the close cause, then the advice", msg)
			}
		}},
		{"omp 8: a lost answer with the last attempt spent says to get a new code", func(w *claimWalk) {
			w.setAttemptsLeft(1)
			w.claim(alice)
			w.disconnect("the connection dropped")
			w.connect()
			w.settle()
			err := w.claimEndedWith()
			if err == nil || strings.Contains(err.Error(), rerunAdvice) || !strings.Contains(err.Error(), "edge claim-code --admin <member id>") {
				w.fail("claim that spent the last attempt, its answer lost: %v; want a new code from `edge claim-code --admin`", err)
			}
		}},
		{"omp 8: a lost answer after the code expired says to get a new code", func(w *claimWalk) {
			w.claim(alice)
			w.expire()
			w.disconnect("the connection dropped")
			w.connect()
			w.settle()
			err := w.claimEndedWith()
			if err == nil || strings.Contains(err.Error(), rerunAdvice) || !strings.Contains(err.Error(), "edge claim-code --admin <member id>") {
				w.fail("claim whose code expired, its answer lost: %v; want a new code from `edge claim-code --admin`", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newClaimWalk(t, uint64(i+1), filepath.Join(root, strconv.Itoa(i)))
			w.step("case: %s", tc.name)
			tc.run(w)
			w.finish()
		})
	}
}

// The helpers below do what the agent's session does at that point.

// reconcile is what Agent.session runs as the server enrolls on s.
func reconcile(w *claimWalk, s *session, state string) error { return w.a.reconcile(s, state) }

// endSession is what Agent.session does once s ends with cause.
func endSession(w *claimWalk, s *session, cause error) {
	s.end(cause)
	w.a.setLive(nil)
}

// serverReadsPong is what Agent.serve does with a pong on s.
func serverReadsPong(_ *claimWalk, s *session) { s.settle() }

// sessionSettled reports whether the edge applied what the server sent
// as s enrolled.
func sessionSettled(s *session) bool {
	select {
	case <-s.settled:
		return true
	default:
		return false
	}
}
