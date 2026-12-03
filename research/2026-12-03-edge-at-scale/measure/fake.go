//go:build edgescale

package main

import (
	"cmp"
	"context"
	"crypto/ed25519"
	crand "crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	edgestore "github.com/3xDevOps/cloudfield/internal/edge/store"
)

// identity is one fake account with one device and one claimed server, all
// written to edge.db through the store's own methods.
type identity struct {
	idx      int
	account  edgeproto.Account
	token    string
	signer   ssh.Signer
	serverID string
}

// tokenFor is the device token of account i: fixed, so a generator on
// another machine needs no copy of the database to present it.
func tokenFor(i int) string {
	sum := sha256.Sum256([]byte("edgescale-token-" + strconv.Itoa(i)))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// makeIdentity is account i, as seed writes it, without the database.
func makeIdentity(i int) *identity {
	now := time.Now()
	a := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: strconv.Itoa(9_000_000 + i),
		Login: "user" + strconv.Itoa(i), Email: "user" + strconv.Itoa(i) + "@example.test", Name: "User " + strconv.Itoa(i), IdentityAt: now}
	id := &identity{idx: i, account: a, signer: serverKey(i), token: tokenFor(i)}
	id.serverID = edgeproto.ServerID(id.signer.PublicKey())
	return id
}

func serverKey(i int) ssh.Signer {
	seed := sha256.Sum256([]byte("edgescale-server-" + strconv.Itoa(i)))
	s, err := ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(seed[:]))
	if err != nil {
		panic(err)
	}
	return s
}

// seed writes n accounts, each owning one claimed server, into the edge.db
// of a running edge through a second handle (edgestore.OpenCurrent), with
// the store methods sign-in and claim use: SignIn and RecordClaim. With
// devices, each account also gets a device token by the device sign-in's
// three store steps. No HTTP sign-in runs, so no rate limit applies.
func seed(dataDir string, from, n int, devices bool) ([]*identity, error) {
	st, err := edgestore.OpenCurrent(filepath.Join(dataDir, "edge.db"))
	if err != nil {
		return nil, err
	}
	defer st.Close()
	ctx := context.Background()
	devKey := edgeproto.DeviceKeyLine(serverKey(-1).PublicKey())
	ids := make([]*identity, 0, n)
	for i := from; i < from+n; i++ {
		now := time.Now()
		a := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: strconv.Itoa(9_000_000 + i),
			Login: "user" + strconv.Itoa(i), Email: "user" + strconv.Itoa(i) + "@example.test", Name: "User " + strconv.Itoa(i), IdentityAt: now}
		rowID, err := st.SignIn(ctx, a, now)
		if err != nil {
			return nil, err
		}
		id := &identity{idx: i, account: a, signer: serverKey(i)}
		id.serverID = edgeproto.ServerID(id.signer.PublicKey())
		err = st.RecordClaim(ctx, id.serverID, "srv-"+strconv.Itoa(i), edgeproto.PolicyAccount, edgeproto.AccountPrincipal(a), edgestore.Enrollment{}, now)
		if err != nil && !errors.Is(err, edgestore.ErrHasOwner) {
			return nil, err
		}
		if devices {
			code, user := edgeproto.HashToken(edgeproto.NewToken()), edgeproto.HashToken(edgeproto.NewToken())
			if err = st.CreateDeviceAuth(ctx, edgestore.DeviceAuth{CodeHash: code, UserCodeHash: user, Label: "laptop-" + strconv.Itoa(i),
				Key: devKey, ClientAddr: "127.0.0.1", CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}); err != nil {
				return nil, err
			}
			if err = st.DecideDeviceAuth(ctx, user, rowID, true, now); err != nil {
				return nil, err
			}
			id.token = tokenFor(i)
			if _, err = st.RedeemDeviceAuth(ctx, code, edgestore.Device{ID: edgeproto.NewConnID(), TokenHash: edgeproto.HashToken(id.token)}, false, now); err != nil {
				return nil, err
			}
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// driver is the load generator: fake servers and fake clients that speak
// the edge's wire protocol (internal/edge/proto) without sshd or the
// client CLI behind them.
type driver struct {
	origin string
	client *http.Client
	dials  atomic.Uint64

	enrolled    atomic.Int64 // control channels up now
	enrollments atomic.Int64 // Ready messages read, ever
	dialErrs    atomic.Int64
	sunk        atomic.Int64 // bytes read off data sockets by sinks
	// serverConns, when set, receives each attached data socket instead of
	// the default sink.
	serverConns chan net.Conn
	firstErr    atomic.Value
	// agentMsgs, when set, has each session send what the real agent sends
	// right after ready (agent/session.go:373, :386): its owner again
	// (OwnerTransferred) and its directory (one member entry, the owner).
	agentMsgs bool
	// members is how many member entries that directory holds, the owner
	// among them; 0 means 1.
	members int
	// srcAddrs, when set, are the local addresses dials bind to in turn,
	// instead of the 200 loopback addresses.
	srcAddrs []net.IP
	// host, when set, is the Host header of every request.
	host string
	// restartAt is when the edge under test started again, unix nanoseconds;
	// 0 before. A control channel that is established after it and then
	// closed counts in closedByEdge.
	restartAt    atomic.Int64
	closedByEdge atomic.Int64
	reasons      sync.Map // "kind: text" -> *atomic.Int64
}

// count adds one to the counter named key.
func (d *driver) count(key string) {
	v, _ := d.reasons.LoadOrStore(key, new(atomic.Int64))
	v.(*atomic.Int64).Add(1)
}

// snapshot is the counters of reasons now.
func (d *driver) snapshot() map[string]int64 {
	out := map[string]int64{}
	d.reasons.Range(func(k, v any) bool {
		out[k.(string)] = v.(*atomic.Int64).Load()
		return true
	})
	return out
}

const sourceAddrs = 200

type hostTransport struct {
	d  *driver
	rt http.RoundTripper
}

type srcKey struct{}

// RoundTrip names the relay host and, with source addresses, picks the one
// this request binds to and sends it as X-Forwarded-For: the edge under test
// runs behind --proxy-listen and counts its per-address limits on that header.
func (t hostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.d.host != "" {
		req.Host = t.d.host
	}
	if n := uint64(len(t.d.srcAddrs)); n > 0 {
		ip := t.d.srcAddrs[t.d.dials.Add(1)%n]
		req = req.WithContext(context.WithValue(req.Context(), srcKey{}, ip))
		req.Header.Set("X-Forwarded-For", ip.String())
	}
	return t.rt.RoundTrip(req)
}

func newDriver(origin string) *driver {
	d := &driver{origin: origin}
	dialer := func(ctx context.Context, network, addr string) (net.Conn, error) {
		// Distinct source addresses: the edge admits 1024 open
		// connections per address (internal/edge/addrlimit), and one
		// address has about 28,000 ephemeral ports.
		ip, ok := ctx.Value(srcKey{}).(net.IP)
		if !ok {
			n := d.dials.Add(1)
			ip = net.IPv4(127, 1, byte(n%sourceAddrs/250), byte(1+n%sourceAddrs%250))
		}
		nd := net.Dialer{LocalAddr: &net.TCPAddr{IP: ip}, Timeout: 10 * time.Second}
		return nd.DialContext(ctx, network, addr)
	}
	d.client = &http.Client{
		Transport: hostTransport{d: d, rt: &http.Transport{DialContext: dialer, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // loopback self-signed
			MaxIdleConns: 1, IdleConnTimeout: time.Second}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return d
}

// statusErr is a refused upgrade, with the status the edge answered.
type statusErr struct {
	err  error
	code int
	body string
}

func (e *statusErr) Error() string { return fmt.Sprintf("%v: %d %s", e.err, e.code, e.body) }
func (e *statusErr) Unwrap() error { return e.err }

// classify names why a dial or handshake failed, for counting: the HTTP
// status and the edge's text, the WebSocket close status and reason, or a
// short name for a transport error.
func classify(err error) string {
	return idText.ReplaceAllString(classifyRaw(err), "<id>")
}

// idText matches a server id, which would make every reason its own count.
var idText = regexp.MustCompile(`[a-z2-7]{26}`)

func classifyRaw(err error) string {
	var se *statusErr
	if errors.As(err, &se) {
		return fmt.Sprintf("HTTP %d %.110s", se.code, se.body)
	}
	if cs := websocket.CloseStatus(err); cs != -1 {
		var ce websocket.CloseError
		_ = errors.As(err, &ce)
		return fmt.Sprintf("close %d %.110s", cs, ce.Reason)
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection reset"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "EOF"
	}
	return "other: " + fmt.Sprintf("%.60s", err)
}

func (d *driver) fail(err error) {
	if err != nil && d.firstErr.Load() == nil {
		d.firstErr.Store(err)
	}
}

func (d *driver) dialWS(ctx context.Context, url string, h http.Header) (*websocket.Conn, error) {
	c, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: h, HTTPClient: d.client})
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return nil, &statusErr{err: err, code: resp.StatusCode, body: strings.TrimSpace(string(body))}
		}
		return nil, err
	}
	return c, nil
}

type drainErr struct{ edgeproto.Drain }

func (drainErr) Error() string { return "drain" }

// session is one control connection of id's server: the handshake of
// internal/edge/agent/session.go handshake, then pings every
// edgeproto.PingInterval, pongs, and a data socket for every open.
func (d *driver) session(ctx context.Context, id *identity, up func()) (connected time.Duration, err error) {
	hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
	c, err := d.dialWS(hctx, d.origin+edgeproto.PathServerControl, nil)
	if err != nil {
		hcancel()
		d.dialErrs.Add(1)
		return 0, err
	}
	defer c.CloseNow() //nolint:errcheck // dead session
	c.SetReadLimit(edgeproto.MaxControlMessageSize)
	read := func(rctx context.Context) (edgeproto.Message, error) {
		for {
			_, data, rerr := c.Read(rctx)
			if rerr != nil {
				return nil, rerr
			}
			m, derr := edgeproto.DecodeControl(data)
			if errors.Is(derr, edgeproto.ErrUnknownMessage) {
				continue
			}
			return m, derr
		}
	}
	var wmu sync.Mutex
	send := func(m edgeproto.Message) error {
		data, eerr := edgeproto.EncodeControl(m)
		if eerr != nil {
			return eerr
		}
		wctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		wmu.Lock()
		defer wmu.Unlock()
		return c.Write(wctx, websocket.MessageText, data)
	}
	m, err := read(hctx)
	if err != nil {
		hcancel()
		return 0, fmt.Errorf("read challenge: %w", err)
	}
	ch, ok := m.(edgeproto.Challenge)
	if !ok {
		hcancel()
		return 0, fmt.Errorf("edge sent %T, want a challenge", m)
	}
	sig, err := edgeproto.SignEnrollment(id.signer, cmp.Or(ch.Origin, d.origin), ch.Nonce)
	if err != nil {
		hcancel()
		return 0, err
	}
	nonce := make([]byte, edgeproto.NonceSize)
	_, _ = crand.Read(nonce)
	if err = send(edgeproto.Hello{Version: min(edgeproto.Version, ch.Version), HostKey: id.signer.PublicKey().Marshal(), Signature: sig,
		AgentVersion: "v0.0.0-edgescale", Name: "srv-" + strconv.Itoa(id.idx), AccessPolicy: edgeproto.PolicyAccount, NoticeNonce: nonce}); err != nil {
		hcancel()
		return 0, err
	}
	m, err = read(hctx)
	hcancel()
	if err != nil {
		return 0, fmt.Errorf("read ready: %w", err)
	}
	ready, ok := m.(edgeproto.Ready)
	if !ok || ready.State != edgeproto.StateClaimed {
		return 0, fmt.Errorf("edge sent %T %+v, want ready and claimed", m, m)
	}
	start := time.Now()
	d.enrolled.Add(1)
	d.enrollments.Add(1)
	if up != nil {
		up()
	}
	defer d.enrolled.Add(-1)
	if d.agentMsgs {
		if err = send(edgeproto.OwnerTransferred{ID: edgeproto.NewConnID(), Owner: edgeproto.AccountPrincipal(id.account)}); err != nil {
			return time.Since(start), err
		}
		if err = send(edgeproto.Directory{Entries: []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryMember,
			Provider: id.account.Provider, Subject: id.account.Subject, Role: "admin"}}}); err != nil {
			return time.Since(start), err
		}
	}
	sctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		t := time.NewTicker(edgeproto.PingInterval)
		defer t.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-t.C:
				if send(edgeproto.Ping{}) != nil {
					return
				}
			}
		}
	}()
	for {
		m, err = read(sctx)
		if err != nil {
			return time.Since(start), err
		}
		switch m := m.(type) {
		case edgeproto.Ping:
			if err = send(edgeproto.Pong{}); err != nil {
				return time.Since(start), err
			}
		case edgeproto.Open:
			if err = send(edgeproto.OpenResult{ConnID: m.ConnID}); err != nil {
				return time.Since(start), err
			}
			go d.attach(ctx, m)
		case edgeproto.Drain:
			return time.Since(start), drainErr{m}
		}
	}
}

// directory is the member list the agent pushes: the owner, then members
// who have no account at the edge, d.members entries in all.
func (d *driver) directory(id *identity) []edgeproto.DirectoryEntry {
	entries := []edgeproto.DirectoryEntry{{Kind: edgeproto.EntryMember, Provider: id.account.Provider, Subject: id.account.Subject, Role: "admin"}}
	for j := 1; j < d.members; j++ {
		entries = append(entries, edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember, Provider: id.account.Provider,
			Subject: strconv.Itoa(50_000_000 + id.idx*1000 + j), Role: "member"})
	}
	return entries
}

func (d *driver) attach(ctx context.Context, m edgeproto.Open) {
	actx, cancel := context.WithTimeout(ctx, edgeproto.AttachDeadline)
	c, err := d.dialWS(actx, d.origin+edgeproto.DataPath(m.ConnID), http.Header{"Authorization": {"Bearer " + m.Ticket}})
	cancel()
	if err != nil {
		d.count("attach: " + classify(err))
		d.fail(fmt.Errorf("attach: %w", err))
		return
	}
	nc := websocket.NetConn(ctx, c, websocket.MessageBinary)
	if d.serverConns != nil {
		d.serverConns <- nc
		return
	}
	d.sink(nc)
}

func (d *driver) sink(nc net.Conn) {
	buf := make([]byte, 64<<10)
	for {
		n, err := nc.Read(buf)
		d.sunk.Add(int64(n))
		if err != nil {
			_ = nc.Close()
			return
		}
	}
}

// runServer keeps id's control connection the way
// internal/edge/agent/agent.go Run does: wait = min + rand.N(backoff),
// lengthened to the drain hint, backoff doubling to max-min, reset after a
// session of max or longer.
func (d *driver) runServer(ctx context.Context, id *identity) {
	minB, maxB := edgeproto.ReconnectMinBackoff, edgeproto.ReconnectMaxBackoff
	backoff := minB
	for {
		connected, err := d.session(ctx, id, nil)
		if ctx.Err() != nil {
			return
		}
		var dr drainErr
		switch {
		case connected == 0:
			d.count("handshake: " + classify(err))
		case errors.As(err, &dr):
		case time.Now().Add(-connected).UnixNano() > d.restartAt.Load() && d.restartAt.Load() != 0:
			d.closedByEdge.Add(1)
			d.count("closed: " + classify(err))
		}
		if connected >= maxB {
			backoff = minB
		}
		wait := minB + rand.N(backoff)
		if errors.As(err, &dr) {
			clamp := func(ms int64) time.Duration {
				return time.Duration(min(max(ms, 0), maxB.Milliseconds())) * time.Millisecond
			}
			hint := clamp(dr.RetryAfterMS)
			if j := clamp(dr.JitterMS); j > 0 {
				hint += rand.N(j)
			}
			wait = max(wait, hint)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff = min(backoff*2, maxB-minB)
	}
}

// enrollAll starts a control connection for each identity, conc handshakes
// at a time, and waits until all are up. The sessions end with ctx.
func (d *driver) enrollAll(ctx context.Context, ids []*identity, conc int) error {
	want := d.enrolled.Load() + int64(len(ids))
	sem := make(chan struct{}, conc)
	for _, id := range ids {
		sem <- struct{}{}
		go func() {
			var once sync.Once
			up := func() { once.Do(func() { <-sem }) }
			_, err := d.session(ctx, id, up)
			up()
			if err != nil && ctx.Err() == nil {
				d.fail(fmt.Errorf("server %d: %w", id.idx, err))
			}
		}()
	}
	deadline := time.Now().Add(10 * time.Minute)
	for d.enrolled.Load() < want {
		if e := d.firstErr.Load(); e != nil {
			return e.(error)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("only %d of %d servers enrolled", d.enrolled.Load(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// connect opens one relayed connection as id's device to id's server, as
// the client does on PathConnect. It returns once the edge accepted the
// upgrade, which it does only after the server's data socket attached.
func (d *driver) connect(ctx context.Context, id *identity) (*websocket.Conn, error) {
	return d.dialWS(ctx, d.origin+edgeproto.ConnectPath(id.serverID),
		http.Header{"Authorization": {"Bearer " + id.token}, edgeproto.HeaderVersion: {strconv.Itoa(edgeproto.Version)}})
}

// kernelNet is the kernel's own socket accounting, namespace-wide: it
// covers both ends of every loopback connection, the load generator's too.
func kernelNet() map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(readFile("/proc/net/sockstat"), "\n") {
		if strings.HasPrefix(line, "TCP:") || strings.HasPrefix(line, "sockets:") {
			k, v, _ := strings.Cut(line, ": ")
			out[k] = v
		}
	}
	for _, line := range strings.Split(readFile("/proc/meminfo"), "\n") {
		k, v, _ := strings.Cut(line, ":")
		switch k {
		case "Slab", "SUnreclaim", "KernelStack", "MemAvailable":
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

func readFile(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func percentile(d []time.Duration, p float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[min(len(s)-1, int(p*float64(len(s))))]
}

func cpuSeconds(a, b Stats) (user, sys float64) {
	return float64(b.UserNS-a.UserNS) / 1e9, float64(b.SysNS-a.SysNS) / 1e9
}
