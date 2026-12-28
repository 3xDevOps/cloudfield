package relay

import (
	"context"
	"crypto/ed25519"
	"errors"
	"maps"
	"math/rand/v2"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"testing"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"golang.org/x/crypto/ssh"
)

// TestConnectionPathsReadTheIndex puts a full server's connections in
// Relay.conns and in neither index. Admitting, closing for a revocation,
// enrolling and unregistering read the indexes and never see them; a
// relay that scans Relay.conns there counts them toward the server's and
// the device's limits, cancels and checks them, and lists them as
// carried.
func TestConnectionPathsReadTheIndex(t *testing.T) {
	e, g := indexEnv(t)
	signer := newSigner(t)
	a := claimedAgentWith(t, e, signer)
	go drain(a)
	a.choose(t, g.url)
	planted := account("planted")
	var others []*relayConn
	add := func(kind, deviceID, carrier string) {
		c := &relayConn{id: edgeproto.NewConnID(), kind: kind, serverID: a.id, account: planted, deviceID: deviceID, carrier: carrier}
		c.ctx, c.cancel = context.WithCancelCause(context.Background())
		others = append(others, c)
	}
	for range edgeproto.MaxSSHConnsPerServer {
		add(edgeproto.KindSSH, "dev-1", g.url)
	}
	for range edgeproto.MaxHTTPConnsPerServer {
		add(edgeproto.KindHTTP, "", "")
	}
	e.r.mu.Lock()
	for _, c := range others {
		e.r.conns[c.id] = c
	}
	e.r.mu.Unlock()
	t.Cleanup(func() {
		e.r.mu.Lock()
		for _, c := range others {
			delete(e.r.conns, c.id)
		}
		e.r.mu.Unlock()
	})
	untouched := func(what string) {
		t.Helper()
		for _, c := range others {
			if err := context.Cause(c.ctx); err != nil {
				t.Fatalf("%s cancelled a connection in neither index: %v", what, err)
			}
		}
	}

	dev, _ := a.member(t, "1")
	for _, kind := range []string{edgeproto.KindSSH, edgeproto.KindHTTP} {
		c, _, err := e.r.register(kind, a.id, account("1"), dev, netip.AddrPort{}, false)
		if err != nil {
			t.Fatalf("open of kind %s: %v", kind, err)
		}
		e.r.drop(c)
	}
	e.r.CloseServer(a.id)
	untouched("closing the server's connections")
	e.r.RevokeDevice("dev-1")
	untouched("revoking the device")
	e.r.revoke(a.id)
	untouched("checking the server's connections")
	e.dir.mu.Lock()
	checked := e.dir.admittedCalls[edgeproto.AccountPrincipal(planted)]
	e.dir.mu.Unlock()
	if checked != 0 {
		t.Fatalf("revoke checked %d connections in neither index", checked)
	}

	again := claimedAgentWith(t, e, signer)
	go drain(again)
	if n := len(again.carried.Conns); n != 0 {
		t.Fatalf("enrollment listed %d connections as carried", n)
	}
	_ = again.ws.CloseNow()
	eventually(t, "the edge dropping the server", func() bool {
		e.r.mu.Lock()
		defer e.r.mu.Unlock()
		return e.r.servers[a.id] == nil
	})
	e.r.mu.Lock()
	timer := e.r.carriedDrops[a.id]
	e.r.mu.Unlock()
	if timer != nil {
		t.Fatal("the edge waits to end carried connections of a server that carries none")
	}
}

// TestConnIndexMatchesScan runs random opens, hand-offs to a regional
// relay, drops, reported and timed-out ends of carried connections,
// revocations and re-enrollments, and after each step compares the
// indexes with a scan of Relay.conns, and every open's admission and every
// revocation's closes with the scan the edge did before it kept indexes.
func TestConnIndexMatchesScan(t *testing.T) {
	const seeds = 3
	refused, ran := map[string]int{}, 0
	for seed := range uint64(seeds) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			ran++
			connIndexRun(t, seed, refused)
		})
	}
	// -run can select only some seeds, or none.
	if ran < seeds {
		return
	}
	for _, limit := range []string{"server", "device", "http"} {
		if refused[limit] == 0 {
			t.Errorf("no open was refused for the %s limit: %v", limit, refused)
		}
	}
}

// connIndexRun counts in refused the opens refused for each limit.
func connIndexRun(t *testing.T, seed uint64, refused map[string]int) {
	e, g := indexEnv(t)
	rng := rand.New(rand.NewPCG(seed, 0))
	var signers []ssh.Signer
	var servers []string
	for i := range 3 {
		s := newSigner(t)
		a := claimedAgentWith(t, e, s)
		go drain(a)
		if i > 0 {
			a.choose(t, g.url)
		}
		signers, servers = append(signers, s), append(servers, a.id)
	}
	var devices []edgeproto.Device
	for i := range 6 {
		dev, _ := e.addDevice(t, account(strconv.Itoa(i)), "dev-"+strconv.Itoa(i))
		devices = append(devices, dev)
	}

	// live is every connection the steps opened and did not end, in the
	// order they opened, so a seed picks the same ones every run.
	var live []*relayConn
	pick := func(ok func(*relayConn) bool) *relayConn {
		var cs []*relayConn
		for _, c := range live {
			if ok(c) {
				cs = append(cs, c)
			}
		}
		if len(cs) == 0 {
			return nil
		}
		return cs[rng.IntN(len(cs))]
	}
	forget := func(c *relayConn) { live = slices.DeleteFunc(live, func(o *relayConn) bool { return o == c }) }
	end := func(c *relayConn) {
		if c.carrier != "" {
			e.r.endCarried(c)
		} else {
			e.r.drop(c)
		}
		forget(c)
	}
	scanCancelled := func(match func(*relayConn) bool) map[*relayConn]bool {
		want := map[*relayConn]bool{}
		e.r.mu.Lock()
		for _, c := range e.r.conns {
			if match(c) && c.ctx.Err() == nil {
				want[c] = true
			}
		}
		e.r.mu.Unlock()
		return want
	}
	checkCancelled := func(what string, want map[*relayConn]bool, before map[*relayConn]bool) {
		t.Helper()
		got := map[*relayConn]bool{}
		for _, c := range live {
			if c.ctx.Err() != nil && !before[c] {
				got[c] = true
			}
		}
		if !maps.Equal(got, want) {
			t.Fatalf("%s cancelled %d connections, a scan selects %d", what, len(got), len(want))
		}
	}
	cancelled := func() map[*relayConn]bool {
		m := map[*relayConn]bool{}
		for _, c := range live {
			if c.ctx.Err() != nil {
				m[c] = true
			}
		}
		return m
	}

	for step := range 1500 {
		switch op := rng.IntN(100); {
		case op < 60:
			kind := edgeproto.KindSSH
			switch k := rng.IntN(10); {
			case k < 2:
				kind = edgeproto.KindHTTP
			case k < 3:
				kind = edgeproto.KindClaim
			}
			// Most opens go to one server with a regional relay, so its
			// carried connections can fill it.
			server := servers[1]
			if rng.IntN(10) < 3 {
				server = servers[rng.IntN(len(servers))]
			}
			var acct edgeproto.Account
			var dev edgeproto.Device
			if kind != edgeproto.KindHTTP {
				i := rng.IntN(len(devices))
				acct, dev = account(strconv.Itoa(i)), devices[i]
			}
			regional := kind == edgeproto.KindSSH && rng.IntN(10) < 7
			e.r.mu.Lock()
			limit, want := scanAdmit(e.r, kind, server, dev.ID)
			e.r.mu.Unlock()
			c, _, err := e.r.register(kind, server, acct, dev, netip.AddrPort{}, regional)
			if !errors.Is(err, want) {
				t.Fatalf("step %d: open of %s to %s by %q: %v, a scan says %v", step, kind, server, dev.ID, err, want)
			}
			if err != nil {
				refused[limit]++
				break
			}
			live = append(live, c)
		case op < 70:
			// A failed attach, a timeout or the end of a splice.
			if c := pick(func(*relayConn) bool { return true }); c != nil {
				e.r.drop(c)
				forget(c)
			}
		case op < 76:
			// The server reports the end of a carried connection.
			if c := pick(func(c *relayConn) bool { return c.carrier != "" }); c != nil {
				c.cancel(errConnClosed)
				end(c)
			}
		case op < 80:
			// The server stayed away past the grace.
			if c := pick(func(c *relayConn) bool { return c.carrier != "" }); c != nil {
				c.cancel(errNotCarried)
				end(c)
			}
		case op < 88:
			if c := pick(func(c *relayConn) bool { return c.ctx.Err() != nil }); c != nil {
				end(c)
			}
		case op < 92:
			d := devices[rng.IntN(len(devices))].ID
			before, want := cancelled(), scanCancelled(func(c *relayConn) bool { return c.deviceID == d })
			e.r.RevokeDevice(d)
			checkCancelled("revoking "+d, want, before)
		case op < 95:
			s := servers[rng.IntN(len(servers))]
			before, want := cancelled(), scanCancelled(func(c *relayConn) bool { return c.serverID == s })
			e.r.CloseServer(s)
			checkCancelled("closing "+s, want, before)
		case op < 98:
			// No account is a member: a check ends every ssh connection.
			s := servers[rng.IntN(len(servers))]
			before, want := cancelled(), scanCancelled(func(c *relayConn) bool { return c.serverID == s && c.kind == edgeproto.KindSSH })
			e.r.revoke(s)
			checkCancelled("checking "+s, want, before)
		default:
			i := rng.IntN(len(servers))
			want := map[string]bool{}
			e.r.mu.Lock()
			for _, c := range e.r.conns {
				if c.serverID == servers[i] && c.carrier != "" {
					want[c.id] = true
				}
			}
			e.r.mu.Unlock()
			a := claimedAgentWith(t, e, signers[i])
			go drain(a)
			if i > 0 {
				a.choose(t, g.url)
			}
			got := map[string]bool{}
			for _, cc := range a.carried.Conns {
				got[cc.ConnID] = true
			}
			if !maps.Equal(got, want) {
				t.Fatalf("step %d: enrollment listed %d carried connections, a scan selects %d", step, len(got), len(want))
			}
		}
		checkIndex(t, e.r, live)
	}
	for len(live) > 0 {
		end(live[0])
	}
	checkIndex(t, e.r, live)
}

// scanAdmit is the limit check of a relay that scans every connection,
// and the limit it refuses for: server, device or http.
func scanAdmit(r *Relay, kind, serverID, deviceID string) (string, error) {
	if kind == edgeproto.KindHTTP {
		n := 0
		for _, o := range r.conns {
			if o.serverID == serverID && o.kind == edgeproto.KindHTTP {
				n++
			}
		}
		if n >= edgeproto.MaxHTTPConnsPerServer {
			return "http", errHTTPLimit
		}
		return "", nil
	}
	perServer, perDevice := 0, 0
	for _, o := range r.conns {
		if o.serverID == serverID && o.kind != edgeproto.KindHTTP {
			perServer++
		}
		if o.deviceID == deviceID && (o.carrier == "" || o.serverID == serverID) {
			perDevice++
		}
	}
	switch {
	case perServer >= edgeproto.MaxSSHConnsPerServer:
		return "server", edgeproto.RefusalConnLimit
	case perDevice >= edgeproto.MaxConnsPerDevice:
		return "device", edgeproto.RefusalConnLimit
	}
	return "", nil
}

// checkIndex fails unless r holds exactly live, and its indexes hold what
// a scan of its connections builds.
func checkIndex(t *testing.T, r *Relay, live []*relayConn) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	held, open := map[*relayConn]bool{}, map[*relayConn]bool{}
	byServer, byDevice := connIndex{}, connIndex{}
	for _, c := range r.conns {
		held[c] = true
		byServer.add(c.serverID, c)
		byDevice.add(c.deviceID, c)
	}
	for _, c := range live {
		open[c] = true
	}
	if !maps.Equal(held, open) {
		t.Fatalf("the relay holds %d connections, %d are open", len(held), len(live))
	}
	if !reflect.DeepEqual(r.byServer, byServer) || !reflect.DeepEqual(r.byDevice, byDevice) {
		t.Fatalf("index by server %v and by device %v, a scan builds %v and %v", r.byServer, r.byDevice, byServer, byDevice)
	}
}

// indexEnv is carriedEnv with the regional relay answering from before the
// edge's first probe, so that probe cannot report it down after it is up.
func indexEnv(t *testing.T) (*env, *regionalStub) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	g := newRegionalStub(t)
	fp := edgeproto.EdgeKeyFingerprint(key.Public().(ed25519.PublicKey))
	g.fingerprint.Store(&fp)
	e := newEnvKeyed(t, key, 0, &fakeEgress{months: map[string]int64{}}, g.url)
	e.r.probeRegionals()
	if got := e.r.Metrics().Regionals[0]; got.State != RegionalUp {
		t.Fatalf("regional relay %+v", got)
	}
	return e, g
}

// drain reads what a's server receives, so its channel never fills.
func drain(a *agent) {
	for range a.msgs {
	}
}
