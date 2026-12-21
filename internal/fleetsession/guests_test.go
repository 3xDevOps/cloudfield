package fleetsession

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/hosttunnel"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// offered is a guest stream a controller opens on a link's connection:
// far is the controller's end once the stream is accepted.
type offered struct {
	extra    []byte
	near     net.Conn
	far      net.Conn
	accepted chan struct{}
	rejected chan string
}

func offer(run string, generation int64, port uint32) *offered {
	extra, _ := json.Marshal(hosttunnel.Target{RunID: run, Generation: generation, Port: port})
	near, far := net.Pipe()
	return &offered{extra: extra, near: near, far: far, accepted: make(chan struct{}), rejected: make(chan string, 1)}
}

func (o *offered) Accept() (ssh.Channel, <-chan *ssh.Request, error) {
	requests := make(chan *ssh.Request)
	close(requests)
	close(o.accepted)
	return stream{o.near}, requests, nil
}

func (o *offered) Reject(_ ssh.RejectionReason, message string) error {
	o.rejected <- message
	return nil
}
func (o *offered) ChannelType() string { return "guest" }
func (o *offered) ExtraData() []byte   { return o.extra }

type stream struct{ net.Conn }

func (stream) CloseWrite() error                              { return nil }
func (stream) SendRequest(string, bool, []byte) (bool, error) { return false, nil }
func (stream) Stderr() io.ReadWriter                          { return nil }

// vms is the vsock devices of a machine's VMs: each answers a connection
// to a port with its VM's key and then sends back what it is sent.
type vms struct {
	dir string

	mu     sync.Mutex
	asked  []string
	dialed []string
	ended  chan string
	// asking, when set, runs as a device's path is asked for. A device in
	// held says on connecting that it was dialed and answers once its
	// channel is closed, and one in refusing answers that it refuses.
	asking     func(key string)
	held       map[string]chan struct{}
	connecting chan string
	refusing   map[string]bool
}

func (v *vms) path(key string) (string, error) {
	v.mu.Lock()
	v.asked = append(v.asked, key)
	asking := v.asking
	v.mu.Unlock()
	if asking != nil {
		asking(key)
	}
	return filepath.Join(v.dir, key+".sock"), nil
}

// serve is the vsock device of the VM of key.
func (v *vms) serve(t *testing.T, key string) {
	t.Helper()
	ln, err := net.Listen("unix", filepath.Join(v.dir, key+".sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				r := bufio.NewReader(conn)
				line, readErr := r.ReadString('\n')
				if readErr != nil {
					return
				}
				v.mu.Lock()
				v.dialed = append(v.dialed, key+" "+strings.TrimSpace(line))
				held, refusing := v.held[key], v.refusing[key]
				v.mu.Unlock()
				if held != nil {
					v.connecting <- key
					<-held
				}
				if refusing {
					_, _ = io.WriteString(conn, "NO\n")
					return
				}
				if _, writeErr := fmt.Fprintf(conn, "OK 1\n%s\n", key); writeErr != nil {
					return
				}
				_, _ = io.Copy(conn, r)
				v.ended <- key
			}()
		}
	}()
}

func (v *vms) reached() (asked, dialed []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.asked), slices.Clone(v.dialed)
}

// guestHouse is a house whose VMs have vsock devices.
type guestHouse struct {
	*house
	vms *vms
}

func newGuestHouse(t *testing.T) *guestHouse {
	t.Helper()
	g := &guestHouse{house: newHouse(t), vms: &vms{dir: t.TempDir(), ended: make(chan string, 16), connecting: make(chan string, 1)}}
	for _, key := range []string{"run-9", teamA + "-run-1", teamA + "-run-2", teamA + "-run-4", teamB + "-run-1", teamB + "-run-3"} {
		g.vms.serve(t, key)
	}
	return g
}

// replace puts the VM of session run of team at generation on the machine,
// as its own records have it. It takes the locks a stream takes after it
// asked for a device and before it asks its link again.
func (g *guestHouse) replace(team, run string, generation int64) {
	g.t.Helper()
	g.vms.mu.Lock()
	defer g.vms.mu.Unlock()
	g.s.mu.Lock()
	defer g.s.mu.Unlock()
	if err := g.teams.Close(); err != nil {
		g.t.Fatal(err)
	}
	path := filepath.Join(g.dir, "teams", team, "host", "generations.json")
	data, err := os.ReadFile(path)
	if err != nil {
		g.t.Fatal(err)
	}
	generations := map[string]int64{}
	if err = json.Unmarshal(data, &generations); err != nil {
		g.t.Fatal(err)
	}
	generations[run] = generation
	if data, err = json.Marshal(generations); err != nil {
		g.t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0o600); err != nil {
		g.t.Fatal(err)
	}
	g.teams = hostvm.NewTeams(g.engine, g.egress, g.group, func() scheduler.MachineStatus { return scheduler.MachineStatus{} }, g.dir, g.s.Team,
		func(string) (func(), error) { return func() {}, nil })
	g.t.Cleanup(func() { _ = g.teams.Close() })
	g.service.teams = g.teams
}

// linked is a link of the controller of team that holds host, on a
// connection whose streams end with ctx, which the link's shut cancels.
func (g *guestHouse) linked(team string, host ed25519.PrivateKey) (context.Context, *workercheck.Link) {
	g.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	g.t.Cleanup(cancel)
	l, err := dialed(g.s, team, host.Public().(ed25519.PublicKey), g.certificate(g.identity, team, 3, host), g.now, cancel)
	if err != nil {
		g.t.Fatal(err)
	}
	return ctx, l
}

// open offers the link's connection a stream to port of the VM of run at
// generation: the controller's end of the stream, or why it was refused.
func (g *guestHouse) open(ctx context.Context, l *workercheck.Link, run string, generation int64, port uint32) (net.Conn, string) {
	g.t.Helper()
	o := offer(run, generation, port)
	g.t.Cleanup(func() { _ = o.far.Close() })
	go hosttunnel.NewHost(g.service.Guests(l, g.vms.path)).Guest(ctx, o)
	select {
	case <-o.accepted:
		return o.far, ""
	case why := <-o.rejected:
		return nil, why
	case <-time.After(10 * time.Second):
		g.t.Fatalf("the stream to %s was neither taken nor refused", run)
		return nil, ""
	}
}

// line reads one line of conn within a deadline.
func line(conn net.Conn) (string, error) {
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return "", err
	}
	var got []byte
	b := make([]byte, 1)
	for {
		if _, err := conn.Read(b); err != nil {
			return string(got), err
		}
		if b[0] == '\n' {
			return string(got), nil
		}
		got = append(got, b[0])
	}
}

// A controller's stream reaches its own VM at the generation the checks
// and the machine record, on a port a controller may open, and no other
// VM: two teams with one session ID and generation each reach their own.
func TestAStreamReachesOnlyAControllersOwnVM(t *testing.T) {
	g := newGuestHouse(t)
	first, firstLink := g.linked(teamA, firstOfA)
	other, otherLink := g.linked(teamB, onlyOfB)

	for _, c := range []struct {
		ctx  context.Context
		link *workercheck.Link
		want string
	}{{first, firstLink, teamA + "-run-1"}, {other, otherLink, teamB + "-run-1"}} {
		conn, why := g.open(c.ctx, c.link, "run-1", 2, guest.APIPort)
		if conn == nil {
			t.Fatalf("a stream to a controller's own VM was refused: %s", why)
		}
		if got, err := line(conn); err != nil || got != c.want {
			t.Errorf("the stream reached the VM %q, want %q: %v", got, c.want, err)
		}
	}
	wantAsked := []string{teamA + "-run-1", teamB + "-run-1"}
	wantDialed := []string{fmt.Sprintf("%s-run-1 CONNECT %d", teamA, guest.APIPort), fmt.Sprintf("%s-run-1 CONNECT %d", teamB, guest.APIPort)}

	for _, c := range []struct {
		name       string
		session    string
		generation int64
		port       uint32
	}{
		{"an earlier generation", "run-1", 1, guest.APIPort},
		{"a later generation", "run-1", 3, guest.APIPort},
		{"the generation of the checks alone", "run-4", 2, guest.APIPort},
		{"the generation of the machine alone", "run-4", 3, guest.APIPort},
		{"a port no controller may open", "run-1", 2, 22},
	} {
		if conn, why := g.open(first, firstLink, c.session, c.generation, c.port); conn != nil || why == "" {
			t.Errorf("a stream for %s of %s was taken", c.name, c.session)
		} else if strings.Contains(why, g.vms.dir) || strings.Contains(why, teamB) {
			t.Errorf("a stream for %s was refused with %q", c.name, why)
		}
	}

	// Another's session and nobody's are refused alike.
	var refusals []string
	for _, c := range []struct {
		name       string
		session    string
		generation int64
	}{
		{"the team's other controller's session", "run-2", 5},
		{"another team's session", "run-3", 1},
		{"nobody's session", "run-7", 1},
		{"a VM that is no team's", "run-9", 1},
		{"no session ID", "RUN 7", 1},
	} {
		conn, why := g.open(first, firstLink, c.session, c.generation, guest.APIPort)
		if conn != nil {
			t.Errorf("a stream to %s was taken", c.name)
		}
		refusals = append(refusals, why)
	}
	if len(slices.Compact(slices.Clone(refusals))) != 1 || refusals[0] != "no such session" {
		t.Errorf("another's session and nobody's are refused apart: %q", refusals)
	}

	asked, dialed := g.vms.reached()
	if !slices.Equal(asked, wantAsked) || !slices.Equal(dialed, wantDialed) {
		t.Errorf("the streams asked for the devices of %v and reached %v, want %v and %v", asked, dialed, wantAsked, wantDialed)
	}
}

// A stream ends when its link is cut, and none opens on a link that is
// denied, closed or of a session path that is shut down. Another
// controller's stream goes on.
func TestAStreamEndsWithItsLink(t *testing.T) {
	g := newGuestHouse(t)
	first, firstLink := g.linked(teamA, firstOfA)
	second, secondLink := g.linked(teamA, secondOfA)
	other, otherLink := g.linked(teamB, onlyOfB)

	cut, why := g.open(first, firstLink, "run-1", 2, guest.APIPort)
	if cut == nil {
		t.Fatal(why)
	}
	kept, why := g.open(other, otherLink, "run-1", 2, guest.APIPort)
	if kept == nil {
		t.Fatal(why)
	}
	echo := func(name string, conn net.Conn) {
		t.Helper()
		if _, err := line(conn); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		go func() { _, _ = conn.Write([]byte("ping\n")) }()
		if got, err := line(conn); err != nil || got != "ping" {
			t.Fatalf("%s carried %q, %v", name, got, err)
		}
	}
	echo("team A's stream", cut)
	echo("team B's stream", kept)

	// While the checks are handed a deny list, no stream opens.
	g.s.mu.Lock()
	g.s.denyOwed, g.s.denyTaking = true, true
	g.s.mu.Unlock()
	if conn, why := g.open(other, otherLink, "run-3", 1, guest.APIPort); conn != nil || !strings.Contains(why, "deny list") {
		t.Errorf("a stream while the checks are handed a deny list: taken %t, %q", conn != nil, why)
	}
	g.s.mu.Lock()
	g.s.denyOwed, g.s.denyTaking = false, false
	g.s.mu.Unlock()

	if err := g.deny(g.s, 1, firstOfA); err != nil {
		t.Fatal(err)
	}
	if got, err := line(cut); err == nil {
		t.Errorf("a stream of a denied controller's link carried %q after the deny list", got)
	}
	select {
	case key := <-g.vms.ended:
		if key != teamA+"-run-1" {
			t.Errorf("the deny list ended the stream into %s", key)
		}
	case <-time.After(10 * time.Second):
		t.Error("the VM's end of a denied controller's stream stayed open")
	}
	go func() { _, _ = kept.Write([]byte("ping\n")) }()
	if got, err := line(kept); err != nil || got != "ping" {
		t.Errorf("another team's stream after the deny list carried %q, %v", got, err)
	}

	_, before := g.vms.reached()
	refused := func(name string, ctx context.Context, l *workercheck.Link, run string, generation int64) {
		t.Helper()
		if conn, _ := g.open(ctx, l, run, generation, guest.APIPort); conn != nil {
			t.Errorf("a stream on %s was taken", name)
		}
	}
	refused("a denied controller's link", context.Background(), firstLink, "run-1", 2)
	g.s.CloseLink(secondLink)
	refused("a closed link", second, secondLink, "run-2", 5)
	refused("a link the checks did not open", context.Background(), &workercheck.Link{Team: teamB, Controller: otherLink.Controller, Epoch: 3}, "run-1", 2)
	refused("no link", context.Background(), nil, "run-1", 2)
	g.s.Close()
	refused("a link after the shutdown", context.Background(), otherLink, "run-1", 2)
	if got, err := line(kept); err == nil {
		t.Errorf("a stream carried %q after the shutdown", got)
	}
	if _, after := g.vms.reached(); !slices.Equal(after, before) {
		t.Errorf("the refused streams reached %v, before them %v", after, before)
	}
}

// A stream that cannot reach its VM's device, or that the device refuses,
// is refused without the machine's reason.
func TestAStreamThatCannotReachItsVMSaysNoPath(t *testing.T) {
	g := newGuestHouse(t)
	first, firstLink := g.linked(teamA, firstOfA)
	other, otherLink := g.linked(teamB, onlyOfB)
	if err := os.Remove(filepath.Join(g.vms.dir, teamA+"-run-1.sock")); err != nil {
		t.Fatal(err)
	}
	g.vms.mu.Lock()
	g.vms.refusing = map[string]bool{teamB + "-run-1": true}
	g.vms.mu.Unlock()

	var refusals []string
	for _, c := range []struct {
		name string
		ctx  context.Context
		link *workercheck.Link
	}{{"a VM with no device", first, firstLink}, {"a VM whose device refuses", other, otherLink}} {
		conn, why := g.open(c.ctx, c.link, "run-1", 2, guest.APIPort)
		if conn != nil || why == "" {
			t.Errorf("a stream to %s was taken", c.name)
		}
		for _, told := range []string{g.vms.dir, ".sock", "connect", "refused", "no such file"} {
			if strings.Contains(why, told) {
				t.Errorf("a stream to %s was refused with %q", c.name, why)
			}
		}
		refusals = append(refusals, why)
	}
	if refusals[0] != refusals[1] {
		t.Errorf("the two refusals differ: %q", refusals)
	}
}

// A stream reaches no VM that was replaced while it connected: not one
// replaced before the device is dialed, and not one replaced before the
// device answered. The connection it made is closed.
func TestAStreamReachesNoVMReplacedAsItConnects(t *testing.T) {
	g := newGuestHouse(t)
	first, firstLink := g.linked(teamA, firstOfA)
	other, otherLink := g.linked(teamB, onlyOfB)
	ended := func(name, want string) {
		t.Helper()
		select {
		case key := <-g.vms.ended:
			if key != want {
				t.Errorf("%s: the connection into %s ended, want %s", name, key, want)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s: the connection into the replaced VM stayed open", name)
		}
	}

	g.vms.mu.Lock()
	g.vms.asking = func(key string) {
		if key == teamA+"-run-1" {
			g.replace(teamA, "run-1", 3)
		}
	}
	g.vms.mu.Unlock()
	if conn, why := g.open(first, firstLink, "run-1", 2, guest.APIPort); conn != nil {
		t.Error("a stream reached a VM replaced before its device was dialed")
	} else if strings.Contains(why, g.vms.dir) {
		t.Errorf("a stream to a replaced VM was refused with %q", why)
	}
	ended("a VM replaced before its device was dialed", teamA+"-run-1")

	release := make(chan struct{})
	g.vms.mu.Lock()
	g.vms.asking = nil
	g.vms.held = map[string]chan struct{}{teamB + "-run-1": release}
	g.vms.mu.Unlock()
	go func() {
		<-g.vms.connecting
		g.replace(teamB, "run-1", 3)
		close(release)
	}()
	if conn, why := g.open(other, otherLink, "run-1", 2, guest.APIPort); conn != nil {
		t.Error("a stream reached a VM replaced before its device answered")
	} else if strings.Contains(why, g.vms.dir) {
		t.Errorf("a stream to a replaced VM was refused with %q", why)
	}
	ended("a VM replaced before its device answered", teamB+"-run-1")

	// The VM that took its place is reached at its own generation only by
	// what the checks record, which is still the one before.
	if conn, _ := g.open(first, firstLink, "run-1", 3, guest.APIPort); conn != nil {
		t.Error("a stream reached a VM at a generation the checks do not record")
	}
}

// stalling is an engine whose next read of the VM of key, once armed, says
// that it began and then waits: for its context to end, or, when deaf,
// for release alone.
type stalling struct {
	*engine
	key     string
	deaf    bool
	reading chan struct{}
	release chan struct{}

	mu    sync.Mutex
	armed bool
}

func (e *stalling) arm() {
	e.mu.Lock()
	e.armed = true
	e.mu.Unlock()
}

func (e *stalling) State(ctx context.Context, key string) (vm.VM, error) {
	e.mu.Lock()
	stall := e.armed && key == e.key
	if stall {
		e.armed = false
	}
	e.mu.Unlock()
	if stall {
		e.reading <- struct{}{}
		if e.deaf {
			<-e.release
		} else {
			select {
			case <-ctx.Done():
				return vm.VM{}, ctx.Err()
			case <-e.release:
			}
		}
	}
	return e.engine.State(ctx, key)
}

// stall puts the machine's VMs behind an engine that stalls on the VM of
// key.
func (g *guestHouse) stall(key string, deaf bool) *stalling {
	g.t.Helper()
	if err := g.teams.Close(); err != nil {
		g.t.Fatal(err)
	}
	e := &stalling{engine: g.engine, key: key, deaf: deaf, reading: make(chan struct{}, 1), release: make(chan struct{})}
	g.teams = hostvm.NewTeams(e, g.egress, g.group, func() scheduler.MachineStatus { return scheduler.MachineStatus{} }, g.dir, g.s.Team,
		func(string) (func(), error) { return func() {}, nil })
	g.t.Cleanup(func() { _ = g.teams.Close() })
	g.service.teams = g.teams
	return e
}

// A stream opens only within the time its caller gives it. What the link
// may reach is read within that time, before the device is dialed and
// once it answered, and a read that outlasts it leaves no stream: the
// connection that was made is closed. The time is all a caller's context
// gives: the link stays the one the streams were made for.
func TestAStreamOpensOnlyWithinItsTime(t *testing.T) {
	type result struct {
		conn net.Conn
		err  error
	}
	for _, c := range []struct {
		name string
		// second stalls the read after the device answered, not the one
		// before it is dialed.
		second bool
		deaf   bool
	}{
		{"the read before the device is dialed", false, false},
		{"the read after the device answered", true, false},
		{"a read after the device answered that outlasts its time", true, true},
	} {
		g := newGuestHouse(t)
		_, firstLink := g.linked(teamA, firstOfA)
		key := teamA + "-run-1"
		e := g.stall(key, c.deaf)
		if c.second {
			g.vms.mu.Lock()
			g.vms.asking = func(string) { e.arm() }
			g.vms.mu.Unlock()
		} else {
			e.arm()
		}

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan result, 1)
		go func() {
			conn, err := g.service.Guests(firstLink, g.vms.path).(hosttunnel.Dialer).DialGuest(ctx, "run-1", 2, guest.APIPort)
			done <- result{conn, err}
		}()
		select {
		case <-e.reading:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s did not begin", c.name)
		}
		cancel()
		if c.deaf {
			close(e.release)
		}
		var got result
		select {
		case got = <-done:
		case <-time.After(10 * time.Second):
			t.Errorf("%s went on after the stream's time ended", c.name)
			if !c.deaf {
				close(e.release)
			}
			got = <-done
		}
		if got.conn != nil {
			_ = got.conn.Close()
			t.Errorf("a stream was opened though its time ended during %s", c.name)
		} else if got.err == nil || strings.Contains(got.err.Error(), g.vms.dir) {
			t.Errorf("a stream whose time ended during %s was refused with %v", c.name, got.err)
		}
		if !c.second {
			if _, dialed := g.vms.reached(); len(dialed) != 0 {
				t.Errorf("a stream whose time ended during %s reached %v", c.name, dialed)
			}
			continue
		}
		select {
		case closed := <-g.vms.ended:
			if closed != key {
				t.Errorf("%s: the connection into %s ended, want %s", c.name, closed, key)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("the connection made before %s stayed open", c.name)
		}
	}

	// A caller's context that carries another link opens a stream into
	// the VM of the link the streams were made for.
	g := newGuestHouse(t)
	_, firstLink := g.linked(teamA, firstOfA)
	_, otherLink := g.linked(teamB, onlyOfB)
	conn, err := g.service.Guests(firstLink, g.vms.path).(hosttunnel.Dialer).DialGuest(WithLink(t.Context(), otherLink), "run-1", 2, guest.APIPort)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if got, readErr := line(conn); readErr != nil || got != teamA+"-run-1" {
		t.Errorf("a stream on a context that carries another link reached the VM %q, want %q: %v", got, teamA+"-run-1", readErr)
	}
}

// outlets is the streams VMs opened on one link's connection: each one's
// controller end and payload.
type outlets struct {
	mu      sync.Mutex
	far     []net.Conn
	targets []hosttunnel.Target
	// opening, when set, runs as a stream is opened.
	opening func()
}

func (o *outlets) open(extra []byte) (ssh.Channel, error) {
	var t hosttunnel.Target
	if err := json.Unmarshal(extra, &t); err != nil {
		return nil, err
	}
	near, far := net.Pipe()
	o.mu.Lock()
	o.far, o.targets = append(o.far, far), append(o.targets, t)
	opening := o.opening
	o.mu.Unlock()
	if opening != nil {
		opening()
	}
	return stream{near}, nil
}

// opened is the streams opened on the connection so far.
func (o *outlets) opened() ([]net.Conn, []hosttunnel.Target) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.far), slices.Clone(o.targets)
}

// outbound is a link of the controller of team that holds host whose
// connection takes the streams of VMs.
func (g *guestHouse) outbound(team string, host ed25519.PrivateKey) (*workercheck.Link, *outlets) {
	g.t.Helper()
	ctx, l := g.linked(team, host)
	o := &outlets{}
	g.service.Linked(ctx, l, o.open)
	return l, o
}

// listen is the socket on which the VM of session run of team at
// generation reaches port 2000 on this machine.
func (g *guestHouse) listen(team, run string, generation int64) string {
	g.t.Helper()
	path := filepath.Join(g.t.TempDir(), "s")
	closer, err := hosttunnel.NewHost(g.service.Streams(teamkey.Key(team))).Listen(run, generation, map[uint32]string{2000: path})
	if err != nil {
		g.t.Fatal(err)
	}
	g.t.Cleanup(func() { _ = closer.Close() })
	return path
}

// carried says whether a connection a VM makes to socket is carried: it
// sends a line and reads it back from the controller's end that take
// returns once the stream is open. A connection that is not carried is
// closed.
func (g *guestHouse) carried(socket string, take func() net.Conn) (vm, controller net.Conn, ok bool) {
	g.t.Helper()
	vm, err := net.Dial("unix", socket)
	if err != nil {
		g.t.Fatal(err)
	}
	g.t.Cleanup(func() { _ = vm.Close() })
	go func() { _, _ = vm.Write([]byte("from the VM\n")) }()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if controller = take(); controller != nil {
			got, readErr := line(controller)
			return vm, controller, readErr == nil && got == "from the VM"
		}
		if err = vm.SetReadDeadline(time.Now().Add(5 * time.Millisecond)); err != nil {
			return vm, nil, false
		}
		if _, err = vm.Read(make([]byte, 1)); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			return vm, nil, false
		}
	}
	g.t.Fatal("the VM's connection was neither carried nor closed")
	return nil, nil, false
}

// next returns what takes the stream after the n already opened on o.
func next(o *outlets) func() net.Conn {
	before, _ := o.opened()
	return func() net.Conn {
		if far, _ := o.opened(); len(far) > len(before) {
			return far[len(before)]
		}
		return nil
	}
}

// ended says whether conn was closed, rather than left open and silent.
func ended(conn net.Conn) bool {
	_, err := line(conn)
	return err != nil && !errors.Is(err, os.ErrDeadlineExceeded)
}

// A VM's connection goes out on a link of the controller the checks
// record for its session, and on no other: not another team's with the
// same session ID, and not its own team's other controller's. With no
// such link it is closed.
func TestAVMsStreamGoesToItsOwnController(t *testing.T) {
	g := newGuestHouse(t)
	_, first := g.outbound(teamA, firstOfA)
	_, other := g.outbound(teamB, onlyOfB)
	ofA := g.listen(teamA, "run-1", 2)
	ofB := g.listen(teamB, "run-1", 2)

	for _, c := range []struct {
		name   string
		socket string
		to     *outlets
	}{{"team A's VM", ofA, first}, {"team B's VM", ofB, other}} {
		if _, _, ok := g.carried(c.socket, next(c.to)); !ok {
			t.Errorf("the stream of %s was not carried to its controller", c.name)
		}
	}
	want := []hosttunnel.Target{{RunID: "run-1", Generation: 2, Port: 2000}}
	if _, got := first.opened(); !slices.Equal(got, want) {
		t.Errorf("team A's controller was opened the streams %v", got)
	}
	if _, got := other.opened(); !slices.Equal(got, want) {
		t.Errorf("team B's controller was opened the streams %v", got)
	}

	// A VM whose controller has no link, one at a generation nobody
	// records, and one no checks record at all.
	none := func() net.Conn { return nil }
	for _, c := range []struct {
		name       string
		team       string
		session    string
		generation int64
	}{
		{"a VM of the team's other controller, which has no link", teamA, "run-2", 5},
		{"a VM at an earlier generation", teamA, "run-1", 1},
		{"a VM at the generation of the machine alone", teamA, "run-4", 3},
		{"a VM at the generation of the checks alone", teamA, "run-4", 2},
		{"a VM the checks do not record", teamA, "run-7", 1},
		{"a VM of a team with no link's controller", "tcccccccccccc", "run-1", 2},
	} {
		if _, _, ok := g.carried(g.listen(c.team, c.session, c.generation), none); ok {
			t.Errorf("the stream of %s was carried", c.name)
		}
	}
	if far, _ := first.opened(); len(far) != 1 {
		t.Errorf("team A's first controller was opened %d streams", len(far))
	}
	if far, _ := other.opened(); len(far) != 1 {
		t.Errorf("team B's controller was opened %d streams", len(far))
	}

	// The other controller's link takes its own VM's streams alone.
	_, second := g.outbound(teamA, secondOfA)
	if _, _, ok := g.carried(g.listen(teamA, "run-2", 5), next(second)); !ok {
		t.Error("the stream of the second controller's VM was not carried to it")
	}
	if _, _, ok := g.carried(ofA, next(first)); !ok {
		t.Error("the stream of the first controller's VM was not carried to it")
	}
	if far, _ := second.opened(); len(far) != 1 {
		t.Errorf("team A's second controller was opened %d streams", len(far))
	}
}

// A VM's stream ends with its controller's link, and a VM that was
// replaced, or whose link ended, as its stream was opened gets none.
func TestAVMsStreamEndsWithItsControllersLink(t *testing.T) {
	g := newGuestHouse(t)
	_, first := g.outbound(teamA, firstOfA)
	otherLink, other := g.outbound(teamB, onlyOfB)
	ofA := g.listen(teamA, "run-1", 2)
	ofB := g.listen(teamB, "run-1", 2)
	ofThird := g.listen(teamB, "run-3", 1)

	vm, controller, ok := g.carried(ofA, next(first))
	if !ok {
		t.Fatal("the stream of team A's VM was not carried")
	}
	kept, keptController, ok := g.carried(ofB, next(other))
	if !ok {
		t.Fatal("the stream of team B's VM was not carried")
	}
	if err := g.deny(g.s, 1, firstOfA); err != nil {
		t.Fatal(err)
	}
	if !ended(controller) {
		t.Error("the controller's end of a denied link's stream stayed open")
	}
	if !ended(vm) {
		t.Error("the VM's end of a denied link's stream stayed open")
	}
	if _, _, ok = g.carried(ofA, func() net.Conn { return nil }); ok {
		t.Error("a VM's stream was carried on a denied link")
	}
	if far, _ := first.opened(); len(far) != 1 {
		t.Errorf("a denied controller was opened %d streams", len(far))
	}
	go func() { _, _ = keptController.Write([]byte("to the VM\n")) }()
	if got, err := line(kept); err != nil || got != "to the VM" {
		t.Errorf("another team's stream after the deny list carried %q, %v", got, err)
	}

	// Replaced as the stream opens: the stream is closed and the VM gets
	// none.
	other.mu.Lock()
	other.opening = func() { g.replace(teamB, "run-3", 2) }
	other.mu.Unlock()
	if _, _, ok = g.carried(ofThird, func() net.Conn { return nil }); ok {
		t.Error("a VM replaced as its stream opened was carried")
	}
	far, _ := other.opened()
	if len(far) != 2 {
		t.Fatalf("team B's controller was opened %d streams", len(far))
	}
	if !ended(far[1]) {
		t.Error("the stream opened for a replaced VM stayed open")
	}

	// The link ends as the stream opens.
	other.mu.Lock()
	other.opening = func() { g.s.CloseLink(otherLink) }
	other.mu.Unlock()
	if _, _, ok = g.carried(ofB, func() net.Conn { return nil }); ok {
		t.Error("a VM whose link ended as its stream opened was carried")
	}
	if !ended(kept) {
		t.Error("a stream stayed open after its link was closed")
	}
	if far, _ = other.opened(); len(far) != 3 || !ended(far[2]) {
		t.Errorf("the stream opened as its link ended stayed open, of %d", len(far))
	}
	other.mu.Lock()
	other.opening = nil
	other.mu.Unlock()
	if _, _, ok = g.carried(ofB, func() net.Conn { return nil }); ok {
		t.Error("a VM's stream was carried on a closed link")
	}
	if far, _ = other.opened(); len(far) != 3 {
		t.Errorf("team B's controller was opened %d streams, the last on a closed link", len(far))
	}
}

// A connection that ended takes no VM's stream, though the worker's
// checks still hold its link open: one that ends as the stream opens has
// the stream closed. The stream goes out on another live link of the same
// controller, and a stream already on that link carries on.
func TestAVMsStreamSkipsAConnectionThatEnded(t *testing.T) {
	g := newGuestHouse(t)
	ofA := g.listen(teamA, "run-1", 2)
	none := func() net.Conn { return nil }

	parent, l := g.linked(teamA, firstOfA)
	ctx, cancel := context.WithCancel(parent)
	alone := &outlets{opening: cancel}
	g.service.Linked(ctx, l, alone.open)
	extra, err := json.Marshal(hosttunnel.Target{RunID: "run-1", Generation: 2, Port: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if ch, _, openErr := g.service.Streams(teamkey.Key(teamA)).(hosttunnel.Router).OpenStream("run-1", 2, extra); openErr == nil {
		_ = ch.Close()
		t.Error("a VM's stream was opened on a connection that ended as it opened")
	}
	far, _ := alone.opened()
	if len(far) != 1 || !ended(far[0]) {
		t.Fatalf("the stream opened on a connection that ended stayed open, of %d", len(far))
	}
	g.service.Linked(ctx, l, alone.open)
	if _, _, ok := g.carried(ofA, none); ok {
		t.Error("a VM's stream was carried on a connection that had ended")
	}
	if far, _ = alone.opened(); len(far) != 1 {
		t.Errorf("a connection that had ended was opened %d streams", len(far)-1)
	}

	// The route of a connection that ended, before it is dropped.
	g.service.mu.Lock()
	g.service.outlets[l] = outlet{ctx: ctx, open: alone.open}
	g.service.mu.Unlock()
	if ch, _, openErr := g.service.Streams(teamkey.Key(teamA)).(hosttunnel.Router).OpenStream("run-1", 2, extra); openErr == nil {
		_ = ch.Close()
		t.Error("a VM's stream was opened on a connection that had ended")
	}
	if far, _ = alone.opened(); len(far) != 1 {
		t.Errorf("a connection that had ended, its route not yet dropped, was opened %d streams", len(far)-1)
	}
	g.service.mu.Lock()
	delete(g.service.outlets, l)
	g.service.mu.Unlock()

	_, working := g.outbound(teamA, firstOfA)
	vm, controller, ok := g.carried(ofA, next(working))
	if !ok {
		t.Fatal("the stream was not carried on the controller's live link")
	}
	var ending []*outlets
	for range 8 {
		parent, l = g.linked(teamA, firstOfA)
		ctx, cancel = context.WithCancel(parent)
		o := &outlets{opening: cancel}
		g.service.Linked(ctx, l, o.open)
		ending = append(ending, o)
	}
	for range 4 {
		if _, _, ok = g.carried(ofA, next(working)); !ok {
			t.Fatal("the stream was not carried on the live link once the controller's others ended")
		}
	}
	for _, o := range ending {
		for _, c := range first(o.opened()) {
			if !ended(c) {
				t.Error("the stream opened on a connection that ended stayed open")
			}
		}
	}
	go func() { _, _ = controller.Write([]byte("to the VM\n")) }()
	if got, err := line(vm); err != nil || got != "to the VM" {
		t.Errorf("the live link's stream carried %q, %v after the others ended", got, err)
	}
}

func first(far []net.Conn, _ []hosttunnel.Target) []net.Conn { return far }
