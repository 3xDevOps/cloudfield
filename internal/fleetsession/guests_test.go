package fleetsession

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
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
	"github.com/3xDevOps/cloudfield/internal/scheduler"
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
