//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"net/netip"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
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
// session's. A request that names another run's address as its source is
// not answered by the proxy and noted on no run. The end of a subsession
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

	env, err := e.cfg.Egress.Prepare(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// get asks the proxy for a host no list holds, from source when one
	// is given, and returns curl's answer and the runs the refusal was
	// noted on. The proxy publishes a note before it answers.
	get := func(id runtime.ID, host, source string) (answer string, noted []domain.RunID) {
		t.Helper()
		sub := e.subscribe(t)
		bind := ""
		if source != "" {
			bind = " --interface " + source
		}
		answer = kvmSh(t, vms, id, "/", `curl -s -o /dev/null -w '%{http_code} from %{local_ip}' --max-time 20 -x `+env["HTTP_PROXY"]+bind+` http://`+host+`/; echo " exit $?"`)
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
	var vmAddress string
	for _, c := range []struct {
		from string
		id   runtime.ID
		run  domain.RunID
	}{{"first helper", hid, child.ID}, {"session", cid, parent.ID}, {"second helper", oid, second.ID}} {
		answer, noted := get(c.id, strings.ReplaceAll(c.from, " ", "-")+".example.org", "")
		if !strings.HasPrefix(answer, "403 ") || !slices.Equal(noted, []domain.RunID{c.run}) {
			t.Errorf("a request of the %s: %q, noted on %v; want it refused and noted on %s alone", c.from, answer, noted, c.run)
		}
		if c.run == parent.ID {
			vmAddress = strings.TrimSuffix(strings.TrimPrefix(answer, "403 from "), " exit 0")
		}
	}
	if _, parseErr := netip.ParseAddr(vmAddress); parseErr != nil {
		t.Fatalf("the session sent from %q: %v", vmAddress, parseErr)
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
		answer, noted := get(c.id, host, c.source)
		if !strings.HasPrefix(answer, "000 ") || strings.HasSuffix(answer, " exit 0") || len(noted) != 0 {
			t.Errorf("a request of the %s from the address of the %s: %q, noted on %v; want no answer and no note", c.from, c.as, answer, noted)
		}
	}

	for _, run := range []domain.RunID{child.ID, second.ID} {
		if err = e.sched.Kill(ctx, run, e.member.ID); err != nil {
			t.Fatalf("end subsession %s: %v", run, err)
		}
		addr := addresses[run]
		if key, keyErr := vms.EgressCreationKey(ctx, addr); !errors.Is(keyErr, runtime.ErrNotFound) {
			t.Errorf("after the end of %s its address %s names %q, %v; want nobody", run, addr, key, keyErr)
		}
		if route := kvmRouted(t, addr); route != "" {
			t.Errorf("after the end of %s the host still routes its address: %s", run, route)
		}
	}
}
