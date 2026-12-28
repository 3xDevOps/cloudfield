//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// kvmRouted is the host's route to addr alone, empty for none.
func kvmRouted(t *testing.T, addr netip.Addr) string {
	t.Helper()
	out, err := exec.Command("ip", "route", "show", netip.PrefixFrom(addr, 32).String()).CombinedOutput()
	if err != nil {
		t.Fatalf("read the route to %s: %v: %s", addr, err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestKVMHelperEgressRun runs two subsessions beside a session in its real
// VM. The egress proxy notes a host it refuses on the run that asked: on
// each subsession for its own request and on the session for the
// session's. A request bound to another run's address gets no answer from
// the proxy and is noted on no run. The end of a subsession
// removes its address and the host's route to it.
func TestKVMHelperEgressRun(t *testing.T) {
	e, vms, parent, child, cid, hid := kvmHelperPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	second, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP,
		domain.LaunchOptions{Permission: domain.PermissionIsolated, HelperHost: parent.ID})
	if err != nil {
		t.Fatalf("launch the second subsession: %v", err)
	}
	waitItems(t, e.sched, second.ID, "the second subsession's turn", turnEnded("end_turn", 1))
	sc, err := e.sched.readSidecar(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	oid := runtime.ID(sc.ContainerID)
	if slot := kvmSlot(t, e, second.ID); slot.State != store.HelperPlaced {
		t.Fatalf("the second subsession's slot = %+v, want placed", slot)
	}

	env, err := e.cfg.Egress.Prepare(ctx)
	if err != nil {
		t.Fatal(err)
	}
	proxyHost, proxyPort, err := net.SplitHostPort(strings.TrimPrefix(env["HTTP_PROXY"], "http://"))
	if err != nil {
		t.Fatal(err)
	}
	// asked runs script in id, which asks the proxy for host, a name no
	// list holds, and returns what it printed and the runs the refusal was
	// noted on. The proxy publishes a note before it answers.
	asked := func(id runtime.ID, host, script string) (answer string, noted []domain.RunID) {
		t.Helper()
		sub := e.subscribe(t)
		answer = kvmSh(t, vms, id, "/", script)
		for quiet := time.After(2 * time.Second); ; {
			select {
			case ev := <-sub.Events():
				if tl, ok := ev.Payload.(events.TimelinePayload); ok && strings.Contains(tl.Message, host) {
					noted = append(noted, ev.RunID)
				}
				continue
			case <-quiet:
			}
			return answer, noted
		}
	}
	// own is the address each sender's connection began from where it runs.
	var vmAddress string
	own := map[runtime.ID]string{}
	for _, c := range []struct {
		from string
		id   runtime.ID
		run  domain.RunID
	}{{"first helper", hid, child.ID}, {"session", cid, parent.ID}, {"second helper", oid, second.ID}} {
		host := strings.ReplaceAll(c.from, " ", "-") + ".example.org"
		answer, noted := asked(c.id, host, `curl -s -o /dev/null -w "%{http_code} from %{local_ip}" --max-time 20 -x `+env["HTTP_PROXY"]+` http://`+host+`/`)
		if !strings.HasPrefix(answer, "403 from ") || !slices.Equal(noted, []domain.RunID{c.run}) {
			t.Errorf("a request of the %s: %q, noted on %v; want it refused and noted on %s alone", c.from, answer, noted, c.run)
		}
		own[c.id] = strings.TrimPrefix(answer, "403 from ")
		if c.run == parent.ID {
			vmAddress = own[c.id]
		}
	}
	if _, parseErr := netip.ParseAddr(vmAddress); parseErr != nil {
		t.Fatalf("the session sent from %q: %v", vmAddress, parseErr)
	}
	// HelperAddress routes the address it answers, so it is asked only
	// after the requests above, whose notes took the routes of the starts.
	addresses := map[domain.RunID]netip.Addr{}
	for _, run := range []domain.RunID{child.ID, second.ID} {
		addr, addrErr := vms.HelperAddress(ctx, parent.ID, run)
		if addrErr != nil || !addr.IsValid() {
			t.Fatalf("address of %s = %s, %v", run, addr, addrErr)
		}
		if key, keyErr := vms.EgressCreationKey(ctx, addr); keyErr != nil || key != string(run) {
			t.Errorf("%s names %q, %v; want the subsession %s", addr, key, keyErr, run)
		}
		if route := kvmRouted(t, addr); route == "" {
			t.Errorf("the host has no route to %s", addr)
		}
		addresses[run] = addr
	}
	if addresses[child.ID] == addresses[second.ID] {
		t.Fatalf("both subsessions send from %s", addresses[child.ID])
	}
	// IP_FREEBIND, option 15, lets a process without a capability bind an
	// address its network namespace does not hold. The script prints the
	// proxy's status line, or why it got none.
	const bound = `python3 -c '
import socket, sys
source, proxy, port, host = sys.argv[1:]
try:
    s = socket.socket()
    s.setsockopt(socket.IPPROTO_IP, 15, 1)
    s.settimeout(15)
    s.bind((source, 0))
    s.connect((proxy, int(port)))
    s.sendall(("GET http://%s/ HTTP/1.1\r\nHost: %s\r\n\r\n" % (host, host)).encode())
    print("answered", s.recv(64).split(b"\r\n")[0].decode())
except OSError as e:
    print("no answer:", e)
' `
	// Bound to the address its connections begin from anyway, the script
	// reaches the proxy, so no answer below is the address's doing.
	for _, c := range []struct {
		from string
		id   runtime.ID
		run  domain.RunID
	}{{"first helper", hid, child.ID}, {"session", cid, parent.ID}} {
		host := strings.ReplaceAll(c.from+" as itself", " ", "-") + ".example.org"
		answer, noted := asked(c.id, host, bound+own[c.id]+" "+proxyHost+" "+proxyPort+" "+host)
		if !strings.HasPrefix(answer, "answered ") || !strings.Contains(answer, " 403") || !slices.Equal(noted, []domain.RunID{c.run}) {
			t.Fatalf("a request of the %s bound to its own address %s: %q, noted on %v; want it refused and noted on %s alone", c.from, own[c.id], answer, noted, c.run)
		}
	}
	for _, c := range []struct {
		from, as string
		id       runtime.ID
		source   string
	}{
		{"second helper", "first helper", oid, addresses[child.ID].String()},
		{"second helper", "session", oid, vmAddress},
		{"first helper", "session", hid, vmAddress},
		{"session", "first helper", cid, addresses[child.ID].String()},
	} {
		host := strings.ReplaceAll(c.from+" as "+c.as, " ", "-") + ".example.org"
		answer, noted := asked(c.id, host, bound+c.source+" "+proxyHost+" "+proxyPort+" "+host)
		t.Logf("a request of the %s bound to the address of the %s: %s", c.from, c.as, answer)
		if !strings.HasPrefix(answer, "no answer:") || len(noted) != 0 {
			t.Errorf("a request of the %s bound to the address of the %s: %q, noted on %v; want no answer and no note", c.from, c.as, answer, noted)
		}
	}

	for _, run := range []domain.RunID{child.ID, second.ID} {
		if err = e.sched.Kill(ctx, run, e.member.ID); err != nil {
			t.Fatalf("end subsession %s: %v", run, err)
		}
		// A Kill may answer before the end is through.
		waitFor(t, "subsession "+string(run)+" to read ended", func() bool {
			e.sched.drainOne(ctx)
			got, getErr := e.db.GetRun(ctx, run)
			return getErr == nil && got.Status.Terminal()
		})
		addr := addresses[run]
		if key, keyErr := vms.EgressCreationKey(ctx, addr); !errors.Is(keyErr, runtime.ErrNotFound) {
			t.Errorf("after the end of %s its address %s names %q, %v; want nobody", run, addr, key, keyErr)
		}
		if route := kvmRouted(t, addr); route != "" {
			t.Errorf("after the end of %s the host still routes its address: %s", run, route)
		}
	}
}
