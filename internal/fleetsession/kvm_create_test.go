//go:build kvm

package fleetsession

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hosttunnel"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

const kvmRun = "run-kvmcreate"

// kvmGuest is one team's side of the test: its controller's link, the
// value only its guest is given, and its guest as that link reaches it.
type kvmGuest struct {
	t     *testing.T
	team  string
	key   ed25519.PrivateKey
	ctx   context.Context
	token string
	reach hosttunnel.Dialer
}

// boots is what the guest's main program wrote at each of its starts, the
// value it was given and its kernel's boot ID, and the boot ID the kernel
// has now. The kernel makes a boot ID at each boot, so a line an earlier
// boot left on the disk is never the one of the boot that runs. It waits
// for the line of start number want.
func (g *kvmGuest) boots(want int) (written []string, now string) {
	g.t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		conn, err := guest.NewClient(func(ctx context.Context) (net.Conn, error) {
			return g.reach.DialGuest(ctx, kvmRun, 1, guest.APIPort)
		})
		if err != nil {
			g.t.Fatalf("%s: %v", g.team, err)
		}
		ctx, cancel := context.WithTimeout(g.t.Context(), 30*time.Second)
		p, err := conn.Spawn(ctx, guest.ProcessSpec{
			ID: fmt.Sprintf("read-%d", time.Now().UnixNano()), User: "0:0", Env: []string{runtime.RootPath}, Dir: "/", Lossless: true,
			Argv: []string{"/bin/sh", "-c", "cat /root/boots; cat /proc/sys/kernel/random/boot_id"},
		})
		var out []byte
		if err == nil {
			att := p.Attach(true)
			if err = p.CloseStdin(ctx); err == nil {
				go func() { _, _ = io.Copy(io.Discard, att.Stderr()) }()
				out, err = io.ReadAll(att.Stdout())
			}
			_ = att.Close()
		}
		cancel()
		_ = conn.Close()
		if err != nil {
			g.t.Fatalf("%s: reading what its guest wrote: %v", g.team, err)
		}
		if fields := strings.Fields(string(out)); len(fields) == 2*want+1 {
			return fields[:2*want], fields[2*want]
		} else if time.Now().After(deadline) {
			g.t.Fatalf("%s: its guest wrote %d words in a minute, want %d", g.team, len(fields), 2*want+1)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// kvmHouse is a machine over a real VM engine that keeps teams apart, with
// team A and team B assigned and one controller of each, in no fixed
// order. Each guest is given a value of its own. Where linked is set each
// controller has a link opened in the test's own process, and reaches its
// guest on it; otherwise a test makes its own connections.
func kvmHouse(t *testing.T, linked bool) (h *house, host *vm.Host, dir string, guests []*kvmGuest) {
	t.Helper()
	dir = os.Getenv("AETHER_VM_TEST_DIR")
	kernel, server := os.Getenv("AETHER_VM_TEST_KERNEL"), os.Getenv("AETHER_VM_TEST_SERVER")
	if dir == "" || kernel == "" || server == "" {
		t.Skip("set AETHER_VM_TEST_DIR, AETHER_VM_TEST_KERNEL and AETHER_VM_TEST_SERVER to boot real VMs")
	}
	if _, err := os.Stat("/dev/kvm"); err != nil || os.Geteuid() != 0 {
		t.Skip("needs root and /dev/kvm")
	}
	if _, err := vm.AllowGuestHugePages(vm.HugePagesDir); err != nil {
		t.Fatal(err)
	}
	images, err := vmimage.Open(filepath.Join(dir, "vm", "images"), kernel, nil, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	slice := func(team teamkey.Key) string { return "aether-t-" + team.String() + ".slice" }
	host, err = vm.NewHost(vm.Config{
		DataDir: dir, Images: images, Monitor: []string{server, vm.MonitorCommand}, Helper: server, MinFreeDisk: -1,
		HostCheck: func() error { return nil },
		Teams: &vm.TeamLayout{
			Root:  filepath.Join(dir, "teams"),
			Slice: slice,
			Cgroup: func(cgroupRoot string, team teamkey.Key) string {
				return filepath.Join(cgroupRoot, runtime.SessionSlice, "aether-t.slice", slice(team))
			},
			SameFilesystem: disk.SameFilesystem,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// The engine's sockets need a short path, so the machine's data
	// directory is the engine's and not a folder of the test's own.
	h = &house{bench: newBench(t), engine: &engine{}, egress: &lists{}, group: &group{}}
	h.dir, h.statements = dir, true
	if err = os.MkdirAll(filepath.Join(dir, "host"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, team := range []string{teamA, teamB} {
			_ = host.Destroy(context.Background(), team+"-"+kvmRun)
			_ = os.RemoveAll(filepath.Join(dir, "teams", team))
		}
		_ = os.RemoveAll(filepath.Join(dir, "host"))
	})
	h.s = h.start()
	h.twoTeams(h.s)
	if err = h.settings(h.s, 1); err != nil {
		t.Fatal(err)
	}
	for _, team := range []string{teamA, teamB} {
		if err = h.limit(h.s, team, 1); err != nil {
			t.Fatal(err)
		}
	}
	h.teams = hostvm.NewTeams(host, h.egress, h.group, func() scheduler.MachineStatus { return scheduler.MachineStatus{} },
		dir, h.s.Team, func(string) (func(), error) { return func() {}, nil })
	t.Cleanup(func() { _ = h.teams.Close() })
	h.service = h.s.Residents(h.teams)

	for team, key := range map[string]ed25519.PrivateKey{teamA: firstOfA, teamB: onlyOfB} {
		raw := make([]byte, 16)
		if _, err = rand.Read(raw); err != nil {
			t.Fatal(err)
		}
		g := &kvmGuest{t: t, team: team, key: key, token: hex.EncodeToString(raw)}
		if linked {
			ctx, l := h.on(team, key)
			g.ctx, g.reach = ctx, h.service.Guests(l, host.VsockPath).(hosttunnel.Dialer)
		}
		guests = append(guests, g)
	}
	return h, host, dir, guests
}

// asks is the call that asks for g's VM, whose main program writes what
// it was given and its kernel's boot ID at each start.
func (g *kvmGuest) asks() *hostpb.CallRequest {
	return &hostpb.CallRequest{OpId: "op-create", RunId: kvmRun, Generation: 1, Seq: 2, Op: "create", Spec: &hostpb.HostSpec{
		Image: "docker.io/library/ubuntu:24.04", Tty: true, CpuLimit: 2, MemoryLimitBytes: 1 << 30, PidsLimit: 512,
		Command: []string{"/bin/sh", "-c", `printf '%s\n' "$GIVEN" >> /root/boots; cat /proc/sys/kernel/random/boot_id >> /root/boots; exec sleep infinity`},
		Env:     []string{"AETHER_RUN_ID=" + kvmRun, "HOME=/root", "GIVEN=" + g.token}, SecretEnv: []string{"GIVEN"},
	}}
}

// A controller's create under its statement makes a real VM in its team's
// folder, which boots, stops and boots again from its disk with what the
// create gave its guest, while the VM another team made under the same
// session, generation, create and call IDs runs on untouched.
func TestKVMAStatementCreatesAVMThatBootsAgain(t *testing.T) {
	h, host, dir, guests := kvmHouse(t, true)
	var err error
	first, second := guests[0], guests[1]
	// carries is whether an answer holds what either guest alone was given.
	carries := func(answer any) bool {
		text := fmt.Sprint(answer)
		return strings.Contains(text, first.token) || strings.Contains(text, second.token)
	}
	// lists fails the test unless g's controller is listed its one VM with
	// the name of what its guest was given and no value.
	lists := func(g *kvmGuest) {
		t.Helper()
		list, listErr := h.service.List(g.ctx, &hostpb.ListRequest{})
		if listErr != nil || len(list.GetVms()) != 1 || list.GetVms()[0].GetRunId() != kvmRun {
			t.Errorf("%s: its list has %d VMs, %v", g.team, len(list.GetVms()), listErr)
			return
		}
		if named := slices.Contains(list.GetVms()[0].GetEnv(), "GIVEN"); !named || carries(list) {
			t.Errorf("%s: its list names what its guest was given: %t; it carries a value a guest alone was given: %t", g.team, named, carries(list))
		}
	}

	// call makes one call on g's VM, through the machine's own service
	// where direct is set: a controller is given the first boot of a VM
	// and no other.
	call := func(g *kvmGuest, direct bool, id, op string, seq int64) *hostpb.CallReply {
		t.Helper()
		req := &hostpb.CallRequest{OpId: id, RunId: kvmRun, Generation: 1, Seq: seq, Op: op}
		service := h.service.Call
		if direct {
			service = h.teams.Call
		}
		reply, callErr := service(g.ctx, req)
		if callErr != nil {
			t.Fatalf("%s: %s: %v", g.team, op, callErr)
		}
		if carries(reply) {
			t.Errorf("%s: the answer to %s carries what a guest alone was given", g.team, op)
		}
		return reply
	}
	state := func(g *kvmGuest) vm.VM {
		t.Helper()
		v, stateErr := host.State(t.Context(), g.team+"-"+kvmRun)
		if stateErr != nil {
			t.Fatalf("%s: %v", g.team, stateErr)
		}
		return v
	}

	statements, asks := map[string]string{}, map[string]*hostpb.CallRequest{}
	for _, g := range guests {
		team := g.team
		// The first create fetches the image, so each statement is dated
		// when it is made.
		statements[team] = h.stated(g.key, team, kvmRun, 1, 1, func(s *placementv1.Statement) {
			now := time.Now().UTC().Truncate(time.Second)
			s.IssuedAt, s.CreateBy, s.EndBy = signed.At(now.Add(-10*time.Second)), signed.At(now.Add(50*time.Second)), signed.At(now.Add(time.Hour))
		})
		asks[team] = g.asks()
		reply, createErr := h.service.Create(g.ctx, statements[team], asks[team])
		if createErr != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() || carries(reply) {
			t.Fatalf("%s: the create: status %q, repeat %t, %v; it carries a value a guest alone was given: %t", team, reply.GetStatus(), reply.GetRepeat(), createErr, carries(reply))
		}
		if v := state(g); v.Booted || v.Boots != 0 {
			t.Fatalf("%s: a VM that was made and not started: booted %t, %d boots", team, v.Booted, v.Boots)
		}
		if reply = call(g, false, "op-boot", "boot", 3); reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
			t.Fatalf("%s: the boot: status %q, repeat %t, %q", team, reply.GetStatus(), reply.GetRepeat(), reply.GetError())
		}
	}
	ids := map[*kvmGuest]string{}
	for _, g := range guests {
		written, now := g.boots(1)
		if written[0] != g.token || written[1] != now {
			t.Fatalf("%s: its guest was given its own value: %t; the boot it wrote is the one that runs: %t", g.team, written[0] == g.token, written[1] == now)
		}
		ids[g] = now
		if _, err = os.Stat(filepath.Join(dir, "teams", g.team, "vm", kvmRun)); err != nil {
			t.Errorf("%s: its VM's folder: %v", g.team, err)
		}
		lists(g)
	}
	if ids[first] == ids[second] || first.token == second.token {
		t.Fatal("the two teams reached one guest")
	}
	if _, err = os.Stat(filepath.Join(dir, "vm", kvmRun)); !os.IsNotExist(err) {
		t.Errorf("a VM among the machine's own: %v", err)
	}

	// The create and the boot asked again are answered from their records.
	reply, err := h.service.Create(first.ctx, statements[first.team], asks[first.team])
	if err != nil || reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() || carries(reply) {
		t.Fatalf("the create asked again: status %q, repeat %t, %v", reply.GetStatus(), reply.GetRepeat(), err)
	}
	if reply = call(first, false, "op-boot", "boot", 3); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Fatalf("the boot asked again: status %q, repeat %t", reply.GetStatus(), reply.GetRepeat())
	}
	if _, now := first.boots(1); now != ids[first] || state(first).Boots != 1 {
		t.Fatalf("a create and a boot asked again left the VM on its first boot: %t; boots %d", now == ids[first], state(first).Boots)
	}

	if reply = call(first, false, "op-stop", "stop", 4); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the stop: status %q", reply.GetStatus())
	}
	// Booted says a VM has booted once, so a stopped one still has it.
	if v := state(first); !v.Exited || v.UnitActive || v.Boots != 1 {
		t.Fatalf("the stopped VM: exited %t, unit active %t, %d boots", v.Exited, v.UnitActive, v.Boots)
	}
	if _, now := second.boots(1); now != ids[second] {
		t.Fatal("the other team's guest did not run on through the stop")
	}
	if reply = call(first, false, "op-boot-second", "boot", 5); reply.GetStatus() != hostcall.StatusRefused || state(first).Boots != 1 {
		t.Fatalf("a controller's boot of a VM that has started: status %q, %d boots", reply.GetStatus(), state(first).Boots)
	}
	if reply = call(first, true, "op-boot-again", "boot", 6); reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
		t.Fatalf("the second boot: status %q, repeat %t", reply.GetStatus(), reply.GetRepeat())
	}
	written, now := first.boots(2)
	switch {
	case written[0] != first.token || written[1] != ids[first]:
		t.Error("the VM did not boot again from the disk of its first boot")
	case written[2] != first.token:
		t.Error("the guest's second boot was not given what its create gave it")
	case now == ids[first] || written[3] != now:
		t.Errorf("the second boot is a new one: %t; the boot the guest wrote last is the one that runs: %t", now != ids[first], written[3] == now)
	}
	if v := state(first); !v.Booted || v.Boots != 2 {
		t.Errorf("the VM booted again: booted %t, %d boots", v.Booted, v.Boots)
	}
	if _, now = second.boots(1); now != ids[second] || state(second).Boots != 1 {
		t.Error("the other team's guest did not run on through the second boot")
	}

	lists(first)
	lists(second)

	if _, err = os.Stat(filepath.Join(dir, "host", "journal.jsonl")); !os.IsNotExist(err) {
		t.Errorf("a journal that is no team's: %v", err)
	}
	for _, g := range guests {
		journal, readErr := os.ReadFile(filepath.Join(dir, "teams", g.team, "host", "journal.jsonl"))
		if readErr != nil {
			t.Fatalf("%s: its journal: %v", g.team, readErr)
		}
		// Each team's journal holds its own calls: the admission, the
		// create and the boot, and the first team's stop and second boot.
		want := map[*kvmGuest]int{first: 5, second: 3}[g]
		if lines := strings.Count(string(journal), "\n"); lines < want {
			t.Errorf("%s: its journal has %d lines, want at least %d", g.team, lines, want)
		}
		if carries(string(journal)) {
			t.Errorf("%s: its journal carries what a guest alone was given", g.team)
		}
	}
}

// Two teams make and start one session ID with different ends. The VM
// whose end comes is ended by the machine with nothing asked of it by any
// controller, and is not started again; the other team's runs on, on the
// boot it had.
func TestKVMATeamsVMEndsAtItsOwnEnd(t *testing.T) {
	h, host, _, guests := kvmHouse(t, true)
	short, long := guests[0], guests[1]
	state := func(g *kvmGuest) vm.VM {
		t.Helper()
		v, err := host.State(t.Context(), g.team+"-"+kvmRun)
		if err != nil {
			t.Fatalf("%s: %v", g.team, err)
		}
		return v
	}
	boot := func(g *kvmGuest, id string, seq int64) *hostpb.CallReply {
		t.Helper()
		reply, err := h.service.Call(g.ctx, &hostpb.CallRequest{OpId: id, RunId: kvmRun, Generation: 1, Seq: seq, Op: "boot"})
		if err != nil {
			t.Fatalf("%s: the boot %s: %v", g.team, id, err)
		}
		return reply
	}
	// The long one is made first: the first create fetches the image, and
	// the short one's end is counted from after that.
	ends := map[*kvmGuest]time.Time{}
	for _, g := range []*kvmGuest{long, short} {
		now := time.Now().UTC().Truncate(time.Second)
		ends[g] = now.Add(time.Hour)
		if g == short {
			ends[g] = now.Add(90 * time.Second)
		}
		statement := h.stated(g.key, g.team, kvmRun, 1, 1, func(s *placementv1.Statement) {
			s.IssuedAt, s.CreateBy, s.EndBy = signed.At(now.Add(-10*time.Second)), signed.At(now.Add(50*time.Second)), signed.At(ends[g])
		})
		reply, err := h.service.Create(g.ctx, statement, g.asks())
		if err != nil || reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("%s: the create: status %q, %v", g.team, reply.GetStatus(), err)
		}
		if v := state(g); !v.EndsAt.Equal(ends[g]) {
			t.Fatalf("%s: its VM ends %s, its statement %s", g.team, v.EndsAt, ends[g])
		}
		if reply = boot(g, "op-boot", 3); reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
			t.Fatalf("%s: the boot: status %q, repeat %t, %q", g.team, reply.GetStatus(), reply.GetRepeat(), reply.GetError())
		}
	}
	ids := map[*kvmGuest]string{}
	for _, g := range []*kvmGuest{long, short} {
		written, now := g.boots(1)
		if written[0] != g.token || written[1] != now {
			t.Fatalf("%s: its guest was given its own value: %t; the boot it wrote is the one that runs: %t", g.team, written[0] == g.token, written[1] == now)
		}
		ids[g] = now
	}

	// No controller asks anything until the short one's end has come.
	// systemd then stops the unit, which takes as long as a stop does.
	for limit := ends[short].Add(vm.StopBound + time.Minute); state(short).UnitActive; time.Sleep(time.Second) {
		if time.Now().After(limit) {
			t.Fatalf("%s: its VM still runs %s after its end", short.team, time.Since(ends[short]).Round(time.Second))
		}
	}
	if early := time.Until(ends[short]); early > time.Second {
		t.Fatalf("%s: its VM was ended %s before its end", short.team, early.Round(time.Second))
	}
	if v := state(long); !v.UnitActive {
		t.Fatalf("%s: its VM does not run after the other team's ended", long.team)
	}
	if _, now := long.boots(1); now != ids[long] {
		t.Errorf("%s: its guest did not run on through the other team's end", long.team)
	}

	// The boot asked again is answered from its record; another is
	// refused. Neither starts the VM that ended.
	if reply := boot(short, "op-boot", 3); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Errorf("%s: the boot asked again after the end: status %q, repeat %t", short.team, reply.GetStatus(), reply.GetRepeat())
	}
	if reply := boot(short, "op-boot-late", 4); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("%s: a boot after the end: status %q", short.team, reply.GetStatus())
	}
	if v := state(short); v.UnitActive || v.Boots != 1 {
		t.Errorf("%s: its VM after the boots asked past its end: unit active %t, %d boots", short.team, v.UnitActive, v.Boots)
	}
	if v := state(long); !v.UnitActive || v.Boots != 1 {
		t.Errorf("%s: its VM: unit active %t, %d boots", long.team, v.UnitActive, v.Boots)
	}
}

// Two teams' controllers are stood in for by SSH peers the worker dials.
// Each makes and starts one session ID over its own connection and reads
// its guest through the tunnel on it. When one connection is cut its link
// ends; after a new handshake the same boot is answered from its record,
// the guest is reached again and is on the boot it had. The other team's
// connection and guest are untouched. The peers are no controllers: this
// shows the worker's side of the link alone.
func TestKVMADialedLinkIsCutAndDialedAgain(t *testing.T) {
	h, host, _, guests := kvmHouse(t, false)
	type side struct {
		g     *kvmGuest
		peer  *peer
		calls hostpb.HostClient
		wire  *dialedLink
	}
	connect := func(s *side) {
		t.Helper()
		w, err := h.wired(s.g.team, h.certificate(h.identity, s.g.team, 3, s.g.key), host.VsockPath)
		if err != nil {
			t.Fatalf("%s: the worker's connection: %v", s.g.team, err)
		}
		s.wire, s.calls = w, s.peer.linked()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	boot := func(calls hostpb.HostClient, id string, seq int64) (*hostpb.CallReply, error) {
		return calls.Call(ctx, &hostpb.CallRequest{OpId: id, RunId: kvmRun, Generation: 1, Seq: seq, Op: "boot"})
	}
	boots := func(s *side) int {
		t.Helper()
		v, err := host.State(t.Context(), s.g.team+"-"+kvmRun)
		if err != nil {
			t.Fatalf("%s: %v", s.g.team, err)
		}
		return v.Boots
	}
	first, second := &side{g: guests[0]}, &side{g: guests[1]}
	ids := map[*side]string{}
	for _, s := range []*side{first, second} {
		s.peer = newPeer(t, s.g.key)
		h.assigned(s.peer, s.g.team, 2)
		connect(s)
		s.peer.primary.Route(kvmRun, "worker", 1, nil)
		s.g.reach = s.peer
		// The first create fetches the image, so each statement is dated
		// when it is made.
		statement := h.stated(s.g.key, s.g.team, kvmRun, 1, 1, func(st *placementv1.Statement) {
			now := time.Now().UTC().Truncate(time.Second)
			st.IssuedAt, st.CreateBy, st.EndBy = signed.At(now.Add(-10*time.Second)), signed.At(now.Add(50*time.Second)), signed.At(now.Add(time.Hour))
			st.Seq = 2
		})
		if reply, err := s.calls.Call(stating(ctx, statement), s.g.asks()); err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
			t.Fatalf("%s: the create: %v, %v", s.g.team, reply.GetStatus(), err)
		}
		if reply, err := boot(s.calls, "op-boot", 3); err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
			t.Fatalf("%s: the boot: %v, %q, %v", s.g.team, reply.GetStatus(), reply.GetError(), err)
		}
	}
	for _, s := range []*side{first, second} {
		written, now := s.g.boots(1)
		if written[0] != s.g.token || written[1] != now {
			t.Fatalf("%s: its guest was given its own value: %t; the boot it wrote is the one that runs: %t", s.g.team, written[0] == s.g.token, written[1] == now)
		}
		ids[s] = now
	}
	if ids[first] == ids[second] {
		t.Fatal("the two teams reached one guest")
	}

	stale, old := first.wire.link, first.calls
	first.peer.proxy.Cut()
	select {
	case <-first.wire.ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the worker's connection did not end 10s after it was cut")
	}
	if reply, err := h.service.Call(WithLink(ctx, stale), &hostpb.CallRequest{OpId: "op-boot", RunId: kvmRun, Generation: 1, Seq: 3, Op: "boot"}); err == nil {
		t.Errorf("a call on the link whose connection ended: %v", reply.GetStatus())
	}
	if reply, err := boot(old, "op-boot", 3); err == nil {
		t.Errorf("a call on the connection that ended: %v", reply.GetStatus())
	}
	if _, now := second.g.boots(1); now != ids[second] {
		t.Error("the other team's guest did not run on through the cut")
	}

	connect(first)
	if first.wire.link == stale || first.peer.shook() != 2 || second.peer.shook() != 1 {
		t.Errorf("the redial: the same link %t, %d handshakes with the cut peer and %d with the other", first.wire.link == stale, first.peer.shook(), second.peer.shook())
	}
	if reply, err := boot(first.calls, "op-boot", 3); err != nil || reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Errorf("the boot asked again on the new link: %v, %v", reply.GetStatus(), err)
	}
	if _, now := first.g.boots(1); now != ids[first] || boots(first) != 1 {
		t.Errorf("after the redial the guest is on the boot it had: %t; boots %d", now == ids[first], boots(first))
	}
	if reply, err := boot(second.calls, "op-boot", 3); err != nil || reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Errorf("the other team's boot asked again: %v, %v", reply.GetStatus(), err)
	}
	if _, now := second.g.boots(1); now != ids[second] || boots(second) != 1 {
		t.Errorf("the other team's guest is on the boot it had: %t; boots %d", now == ids[second], boots(second))
	}
}
