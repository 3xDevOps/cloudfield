package edgeagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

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
	}
}

// deliverToServer has the server read f, as Agent.serve does, when f came
// on its current connection, and waits for the claim it answers to end.
func (w *claimWalk) deliverToServer(f flight) {
	w.t.Helper()
	if f.s != w.s {
		return
	}
	switch m := f.m.(type) {
	case edgeproto.ClaimResult:
		f.s.claimAnswered(m)
		for _, c := range w.running() {
			if c.s == f.s && c.connID == m.ConnID {
				w.await(c)
			}
		}
		w.takeWritten()
	case edgeproto.OwnerTransferResult:
		f.s.transferAnswered(m)
	}
	w.reap()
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

// transfer runs `server.owner.transfer` to to, an admin's identity, with
// its answer delivered.
func (w *claimWalk) transfer(to edgeproto.Account) {
	w.t.Helper()
	w.members.mu.Lock()
	p := edgeproto.AccountPrincipal(to)
	if _, ok := w.members.bound[p]; !ok {
		w.members.bound[p] = "mem-" + to.Login
	}
	w.members.everAdmitted[p] = true
	w.members.mu.Unlock()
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
	s := w.s
	if w.old {
		// Agent.serve's Unenroll at f2edeecc3: the code stays.
		w.a.closeRelayed()
		if err := errors.Join(w.a.setEdgeState(edgeproto.StateUnclaimed), w.a.state.ClearOwner()); err != nil {
			w.fail("older Unenroll: %v", err)
		}
		w.disconnect("the owner removed this server at the edge")
		return
	}
	w.s = nil
	_ = w.conn.CloseNow()
	w.a.setLive(nil)
	if err := w.a.unenrolled(s); err == nil || !strings.Contains(err.Error(), "the owner removed this server") {
		w.fail("Unenroll: %v", err)
	}
	w.markCancelled()
	w.toEdge, w.toServer = nil, nil
	for _, c := range w.running() {
		w.await(c)
	}
}

// failOwnerWrite delivers the edge's answer to a claim while the server
// cannot write in the pinned key's directory.
func (w *claimWalk) failOwnerWrite() {
	w.t.Helper()
	f := w.toServer[0]
	w.toServer = w.toServer[1:]
	name, err := w.a.state.ownerName()
	if err != nil {
		w.fail("owner file: %v", err)
	}
	dir := w.a.state.path(filepath.Dir(name))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.fail("key directory: %v", err)
	}
	if err := os.Rename(dir, dir+".away"); err != nil {
		w.fail("move the key directory away: %v", err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		w.fail("block the key directory: %v", err)
	}
	m := f.m.(edgeproto.ClaimResult)
	f.s.claimAnswered(m)
	for _, c := range w.running() {
		if c.s == f.s && c.connID == m.ConnID {
			w.await(c)
		}
	}
	if err := errors.Join(os.Remove(dir), os.Rename(dir+".away", dir)); err != nil {
		w.fail("restore the key directory: %v", err)
	}
	w.takeWritten()
	w.reap()
}

// leave is `cloudfield-server edge leave`, whose enrollment displaces the
// running server's connection.
func (w *claimWalk) leave() {
	w.t.Helper()
	w.disconnect("replaced by edge leave")
	w.edge.owner = nil
	w.edge.grants = map[string]edgeproto.Principal{}
	forget := w.a.state.forgetClaim
	if w.old {
		forget = func() error { return errors.Join(w.a.state.ClearOwner(), w.a.state.RemoveClaimCode()) }
	}
	if err := errors.Join(w.a.setEdgeState(edgeproto.StateUnclaimed), forget()); err != nil {
		w.fail("leave: %v", err)
	}
	w.markCancelled()
}

// trustOther pins the key of another edge: `cloudfield-server edge
// trust`, which takes the state lock, after which the server reconnects,
// or, when older is set, the console binary from before the state lock,
// which can do so while a claim waits; the running connection stays until
// it ends. The server's next connection goes to the edge holding the key.
func (w *claimWalk) trustOther(older bool) {
	w.t.Helper()
	key := newWalkKey(w.t)
	var err error
	if older {
		err = w.a.state.write(pinFile, pin{Key: key})
	} else {
		err = trustKey(w.a.state, key)
	}
	if err != nil {
		w.fail("edge trust: %v", err)
	}
	w.edges = append(w.edges, &walkEdge{key: key, confirms: true, grants: map[string]edgeproto.Principal{}})
	if !older {
		w.disconnect("edge trust pinned another key")
	}
}

// restartEdge loses the claim grants the edge keeps in memory and every
// connection to it.
func (w *claimWalk) restartEdge() {
	w.t.Helper()
	w.edge.grants = map[string]edgeproto.Principal{}
	w.disconnect("the edge restarted")
}

// restartServer is a new server process, of the version old names, over
// the same data directory.
func (w *claimWalk) restartServer(old bool) {
	w.t.Helper()
	w.disconnect("the server stopped")
	w.old = old
	w.startServer()
	w.reap()
}

// stop is the server process stopping at this instant, whatever its
// claims are doing: the next process starts over the data directory and
// the members as they are now. The stopped process's connections end
// with it; release lets a claim that waits at a point of
// walkMembers.stopAt go on, against what the stopped process left, which
// the walk no longer looks at.
func (w *claimWalk) stop(release func()) {
	w.t.Helper()
	w.stops++
	dir := filepath.Join(w.root, strconv.Itoa(w.stops))
	if err := os.CopyFS(dir, os.DirFS(w.dir)); err != nil {
		w.fail("copy the data directory: %v", err)
	}
	members := w.members.clone()
	stopped, s := w.a, w.s
	if s != nil {
		_ = w.conn.CloseNow()
		w.s = nil
		stopped.setLive(nil)
		keep := func(fs []flight) []flight {
			var k []flight
			for _, f := range fs {
				if f.s != s {
					k = append(k, f)
				}
			}
			return k
		}
		w.toEdge, w.toServer = keep(w.toEdge), keep(w.toServer)
	}
	release()
	if s != nil {
		s.end(errors.New("the server process stopped"))
	}
	for _, c := range w.running() {
		if c.a == stopped {
			c.crashed = true
			w.await(c)
		}
	}
	for _, c := range w.claims {
		if c.a == stopped {
			c.crashed = true
		}
	}
	w.dir, w.members = dir, members
	w.startServer()
}

// stopAtAnswer delivers the edge's answer at the head of the way to the
// server, as headClaimAnswer finds it, and stops the server process once
// the claim it answers reaches point.
func (w *claimWalk) stopAtAnswer(point string) {
	w.t.Helper()
	if c := w.answerReaches(point); c != nil {
		w.stop(func() { w.members.release <- struct{}{} })
	}
}

// answerReaches delivers the edge's answer at the head of the way to the
// server and returns the claim it answers once that claim waits at point,
// nil when it ended before.
func (w *claimWalk) answerReaches(point string) *walkClaim {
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
	w.members.mu.Lock()
	w.members.stopAt = point
	w.members.mu.Unlock()
	f.s.claimAnswered(m)
	defer func() {
		w.members.mu.Lock()
		w.members.stopAt = ""
		w.members.mu.Unlock()
	}()
	select {
	case <-w.members.reached:
		return c
	case c.err = <-c.done:
		c.ended = true
		w.takeWritten()
		w.reap()
		return nil
	case <-time.After(5 * time.Second):
		w.fail("the claim on %s neither reached %s nor ended", c.connID, point)
	}
	return nil
}

// resume lets the claim c, waiting at a point, go on, and waits for it to
// end.
func (w *claimWalk) resume(c *walkClaim) {
	w.t.Helper()
	w.members.release <- struct{}{}
	w.await(c)
	w.takeWritten()
	w.reap()
}

// survive has the edge open a claim connection for account, then the
// control connection end while that connection lives on, as a claim
// connection outlives an unregistered control connection; with again
// the server connects once more before the claim's SSH authentication
// runs.
func (w *claimWalk) survive(account edgeproto.Account, again bool) {
	w.t.Helper()
	w.lastClaim = nil
	if w.s == nil || w.edge.owner != nil || w.old {
		return
	}
	connID := edgeproto.NewConnID()
	w.edge.grants[connID] = edgeproto.AccountPrincipal(account)
	w.disconnect("the connection dropped")
	if again {
		w.connect()
	}
	w.authenticate(account, w.code, connID, "")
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

// removeMember is member.remove of account's member, or of walkAdmin
// when account is nil. A connected server whose owner it was disowns
// them, as pushDirectory does.
func (w *claimWalk) removeMember(account *edgeproto.Account) {
	w.t.Helper()
	w.members.remove(account)
	o := w.serverOwner()
	if o == nil || w.members.isMember(edgeproto.AccountPrincipal(*o)) || w.s == nil {
		return
	}
	if err := w.a.disown(w.s, *o); err != nil {
		w.fail("disown: %v", err)
	}
	w.takeWritten()
}

func (w *claimWalk) markCancelled() {
	if w.cancelled {
		return
	}
	w.cancelled = true
	w.ownersAtCancel = w.owners
	w.recordedAtCancel = w.recorded()
}

// recorded counts the claims every edge recorded.
func (w *claimWalk) recorded() int {
	n := 0
	for _, e := range w.edges {
		n += len(e.recorded)
	}
	return n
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
	if owner != nil && *owner == carol {
		w.fail("the server is owned by carol, whom it refuses")
	}
	if owner != nil && !w.members.everAdmitted[edgeproto.AccountPrincipal(*owner)] {
		w.fail("the server's owner %s was never admitted", owner.Login)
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
			if p == edgeproto.AccountPrincipal(carol) {
				w.fail("the edge recorded a claim by carol, whom the server refuses")
			}
		}
	}
	w.members.mu.Lock()
	unconfirmed := w.members.unconfirmed
	var twice []string
	for code, ps := range w.members.admitted {
		if len(ps) > 1 {
			twice = append(twice, fmt.Sprintf("%s admitted %v", code[:8], ps))
		}
	}
	w.members.mu.Unlock()
	if unconfirmed != "" {
		w.fail("%s", unconfirmed)
	}
	if len(twice) > 0 {
		w.fail("one claim code admitted more than one account: %s", strings.Join(twice, "; "))
	}
	if w.cancelled {
		if w.owners != w.ownersAtCancel || w.recorded() != w.recordedAtCancel {
			w.fail("the claim code claimed after the server was told it was cancelled")
		}
		if c, ok, err := w.a.state.ClaimCode(); err != nil || ok && c.Usable(time.Now()) {
			w.fail("claim code after the server was told it was cancelled: %+v, %v, %v", c, ok, err)
		}
	}
}

// fork is a copy of the walk, its data directory, its edges and its
// members, with nothing running and no connection: a server restart.
func (w *claimWalk) fork() *claimWalk {
	w.t.Helper()
	dir := filepath.Join(w.root, "rerun")
	if err := os.RemoveAll(dir); err != nil {
		w.fail("clear the copy: %v", err)
	}
	if err := os.CopyFS(dir, os.DirFS(w.dir)); err != nil {
		w.fail("copy the data directory: %v", err)
	}
	c := &claimWalk{t: w.t, seed: w.seed, steps: w.steps, root: w.root, dir: dir, old: w.old, members: w.members.clone(), adminCode: w.adminCode,
		code: w.code, noRerun: true}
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

// checkRerun runs, on a copy, the server connecting again, everything on
// its way delivered, and the claimant of c running the same command
// again: it claims, at the server and at the edge, unless the server's
// admission refuses the claimant now, as when their admin member was
// removed: they then see that refusal.
func (w *claimWalk) checkRerun(c *walkClaim) {
	w.t.Helper()
	f := w.fork()
	f.step("check: %s runs the same command again", c.account.Login)
	f.connect()
	f.settle()
	rec, _, err := f.a.state.ClaimCode()
	if err != nil {
		f.fail("claim code: %v", err)
	}
	refusal := f.members.check(c.account, rec.Admin)
	f.claim(c.account)
	f.settle()
	switch {
	case refusal == nil:
		f.owned(c.account)
	case !errors.Is(f.lastClaimEnded(), refusal) && f.lastClaimEnded().Error() != refusal.Error():
		f.fail("the same command again: %v, want the admission's refusal %v", f.lastClaimEnded(), refusal)
	}
	f.disconnect("done")
}

// owned fails unless the server and the edge both record want.
func (w *claimWalk) owned(want edgeproto.Account) {
	w.t.Helper()
	if o := w.serverOwner(); o == nil || *o != want || w.edge.owner == nil || *w.edge.owner != edgeproto.AccountPrincipal(want) {
		w.fail("owner at the server %+v, at the edge %+v; want %s (claim: %v)", o, w.edge.owner, want.Login, w.lastClaimEnded())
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

// finish settles the live connection and, with no claim waiting, checks
// that the server and the edge it is connected to agree on the owner;
// then it ends every claim with the connection, connects again, settles,
// and checks that again.
func (w *claimWalk) finish() {
	w.t.Helper()
	w.settle()
	if pinned, err := w.a.state.PinnedKey(); err == nil && w.s != nil && !w.old && w.edge.confirms && pinned.Equal(w.edge.key) && idle(w) {
		w.agree("on the live connection")
	}
	w.disconnect("done")
	w.reap()
	w.connect()
	w.settle()
	w.agree("after a reconnect")
	w.disconnect("done")
}

// agree fails unless the server and the edge record the same owner.
func (w *claimWalk) agree(when string) {
	w.t.Helper()
	owner := w.serverOwner()
	var p *edgeproto.Principal
	if owner != nil {
		o := edgeproto.AccountPrincipal(*owner)
		p = &o
	}
	if (p == nil) != (w.edge.owner == nil) || p != nil && *p != *w.edge.owner {
		w.fail("%s the server's owner is %+v and the edge's %+v", when, owner, w.edge.owner)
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
	if w.s == nil || len(w.toServer) == 0 || w.toServer[0].s != w.s {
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

func idle(w *claimWalk) bool { return len(w.running()) == 0 }

var walkSteps = []walkStep{
	{"claim as the claimant", always, func(w *claimWalk) { w.claim(alice); w.step("  %v", w.lastClaim) }},
	{"claim as the claimant; the device approval fails after the account is bound", always, func(w *claimWalk) {
		w.members.mu.Lock()
		w.members.failDevice = true
		w.members.mu.Unlock()
		w.claim(alice)
		w.step("  %v", w.lastClaim)
	}},
	{"claim as an account the server refuses", always, func(w *claimWalk) { w.claim(carol); w.step("  %v", w.lastClaim) }},
	{"claim as a second account", always, func(w *claimWalk) { w.claim(bob); w.step("  %v", w.lastClaim) }},
	{"claim with a wrong code", always, func(w *claimWalk) { w.claimWith(alice, wrongCode(w.code)); w.step("  %v", w.lastClaim) }},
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
	{"lose the edge's answer; the claim's wait ends the connection", func(w *claimWalk) bool { return len(w.toServer) > 0 }, func(w *claimWalk) {
		w.toServer = w.toServer[1:]
		w.disconnect("the edge did not answer the claim within 10s")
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
	{"remove the server at the edge", func(w *claimWalk) bool { return w.edge.owner != nil || len(w.running()) > 0 }, func(w *claimWalk) {
		w.removeAtEdge()
	}},
	{"remove the claimant's member", func(w *claimWalk) bool { return w.members.isMember(edgeproto.AccountPrincipal(alice)) }, func(w *claimWalk) {
		a := alice
		w.removeMember(&a)
	}},
	{"remove the admin member the code names", func(w *claimWalk) bool { return w.adminCode && w.rng.IntN(3) == 0 }, func(w *claimWalk) {
		w.removeMember(nil)
	}},
	{"transfer the owner", func(w *claimWalk) bool {
		return !w.old && w.s != nil && len(w.toEdge)+len(w.toServer) == 0 && w.serverOwner() != nil
	}, func(w *claimWalk) { w.transfer(bob) }},
	{"edge trust pins another key", func(w *claimWalk) bool { return idle(w) && w.rng.IntN(4) == 0 }, func(w *claimWalk) { w.trustOther(false) }},
	{"an older edge trust pins another key without the state lock", func(w *claimWalk) bool { return w.rng.IntN(4) == 0 }, func(w *claimWalk) {
		w.trustOther(true)
	}},
	{"edge leave", func(w *claimWalk) bool { return w.rng.IntN(4) == 0 }, func(w *claimWalk) { w.leave() }},
	{"the claim code expires", func(w *claimWalk) bool { return w.rng.IntN(4) == 0 }, func(w *claimWalk) { w.expire() }},
	{"issue a new claim code", func(w *claimWalk) bool { return idle(w) && w.rng.IntN(3) == 0 }, func(w *claimWalk) { w.issue() }},
	{"roll the edge back to a version that does not confirm claims", func(w *claimWalk) bool { return w.edge.confirms && w.rng.IntN(4) == 0 }, func(w *claimWalk) {
		w.edge.confirms = false
		w.restartEdge()
	}},
	{"a claim connection outlives its control connection", canSurvive, func(w *claimWalk) {
		w.survive(alice, false)
		w.step("  %v", w.lastClaim)
	}},
	{"a claim connection outlives its control connection, and the server connects again", canSurvive, func(w *claimWalk) {
		w.survive(alice, true)
		w.step("  %v", w.lastClaim)
	}},
	{"the server process stops before a claim reports", func(w *claimWalk) bool {
		return w.s != nil && !w.old && w.edge.owner == nil && idle(w)
	}, func(w *claimWalk) {
		connID := edgeproto.NewConnID()
		w.edge.grants[connID] = edgeproto.AccountPrincipal(alice)
		if c := w.authenticate(alice, w.code, connID, "check"); !c.ended {
			w.stop(func() { w.members.release <- struct{}{} })
		}
	}},
	{"the server process stops while a claim waits", func(w *claimWalk) bool { return !idle(w) }, func(w *claimWalk) { w.stop(func() {}) }},
	{"the server process stops as the edge's answer arrives, before the admission writes", headClaimAnswer, func(w *claimWalk) {
		w.stopAtAnswer("admit")
	}},
	{"the server process stops after the admission bound the account", headClaimAnswer, func(w *claimWalk) { w.stopAtAnswer("bound") }},
	{"the server process stops after the admission approved the device", headClaimAnswer, func(w *claimWalk) { w.stopAtAnswer("admitted") }},
	{"the server process stops after the owner write, before the code is destroyed", headClaimAnswer, func(w *claimWalk) {
		w.stopAtAnswer("owner")
	}},
}

func canSurvive(w *claimWalk) bool { return w.s != nil && !w.old && w.edge.owner == nil && idle(w) }

// walk runs one seed.
func walk(t testing.TB, seed uint64, dir string) {
	w := newClaimWalk(t, seed, dir, seed%3 == 0)
	w.step("codes for --admin: %v", w.adminCode)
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
		t.Logf("seeds %d to %d", base, base+uint64(*claimSeeds)-1)
		for i := range *claimSeeds {
			seeds = append(seeds, base+uint64(i))
		}
	}
	root := walkRoot(t)
	for _, seed := range seeds {
		dir := filepath.Join(root, strconv.FormatUint(seed, 10))
		walk(t, seed, dir)
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
}
