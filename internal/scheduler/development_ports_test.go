package scheduler

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// testdata/listening-ports.txt is listeningScript's output in a run container
// where one python process held 0.0.0.0:8080, [::]:8080, the IPv4-mapped
// [::ffff:127.0.0.1]:7000 and 127.0.0.1:9000 and shared them with a forked
// child, a second python served 0.0.0.0:8000 and node served [::1]:5173.
func TestParseListeningPortsFromACapturedRun(t *testing.T) {
	captured, err := os.ReadFile(filepath.Join("testdata", "listening-ports.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := []protocol.DevPort{
		{Port: 5173, Address: "::1", Process: "node"},
		{Port: 7000, Address: "127.0.0.1", Process: "python3.12"},
		{Port: 8000, Address: "0.0.0.0", Process: "python3.12"},
		{Port: 8080, Address: "0.0.0.0", Process: "python3.12"},
		{Port: 9000, Address: "127.0.0.1", Process: "python3.12"},
	}
	if got := parseListeningPorts(string(captured)); !slices.Equal(got, want) {
		t.Fatalf("ports = %+v, want %+v", got, want)
	}
}

// The service visible over localhost need not be the one listening on the
// sandbox IP or on the other address family at that same port.
func TestListeningPortsPreferTheForwardedSite(t *testing.T) {
	const listing = `0: 020011AC:1F90 00000000:0000 0A 0 0 0 0 0 10
1: 00000000000000000000000000000000:1F90 00000000:0000 0A 0 0 0 0 0 11
2: 0100007F:1F90 00000000:0000 0A 0 0 0 0 0 12
3: 020011AC:1F91 00000000:0000 0A 0 0 0 0 0 10
4: 00000000000000000000000001000000:1F91 00000000:0000 0A 0 0 0 0 0 13
5: 020011AC:1F92 00000000:0000 0A 0 0 0 0 0 10

/proc/1/exe -> /usr/bin/private
/proc/2/exe -> /usr/bin/site
/proc/1/fd:
3 -> socket:[10]
4 -> socket:[11]
/proc/2/fd:
3 -> socket:[12]
4 -> socket:[13]`
	want := []protocol.DevPort{
		{Port: 8080, Address: "127.0.0.1", Process: "site"},
		{Port: 8081, Address: "::1", Process: "site"},
		{Port: 8082, Address: "172.17.0.2", Process: "private"},
	}
	if got := parseListeningPorts(listing); !slices.Equal(got, want) {
		t.Fatalf("ports = %+v, want %+v", got, want)
	}
}

// TestListeningScriptFindsThisProcess runs the real script against this
// machine's /proc, where the test binary itself is listening.
func TestListeningScriptFindsThisProcess(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "/bin/sh", "-c", listeningScript).Output()
	if err != nil {
		t.Fatalf("listening script: %v", err)
	}
	want := protocol.DevPort{Port: listener.Addr().(*net.TCPAddr).Port, Address: "127.0.0.1", Process: filepath.Base(binary)}
	if got := parseListeningPorts(string(out)); !slices.Contains(got, want) {
		t.Fatalf("ports = %+v, want %+v among them; script output:\n%s", got, want, out)
	}
}

func TestDevelopmentPortListFencesAutomaticDiscoveryOnHandoff(t *testing.T) {
	e, run := developmentFixture(t)
	other := newSteerer(t, e, "Bob", "Bob Steer", "bob@example.com")
	e.rt.mu.Lock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Equal(argv, []string{"/bin/sh", "-c", listeningScript}) {
			return 0, "", e.db.TransferRun(t.Context(), run.ID, other.ID)
		}
		return 0, "", nil
	}
	e.rt.mu.Unlock()
	list := func(ownedOnly bool) error {
		raw, _ := json.Marshal(protocol.DevPortListParams{OwnedOnly: ownedOnly})
		_, err := e.sched.CallDevelopment(t.Context(), run.ID, control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}, protocol.MethodDevPortList, raw, func() error { return nil })
		return err
	}
	if err := list(true); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("handoff during automatic discovery: %v", err)
	}
	e.rt.mu.Lock()
	e.rt.execHandler = nil
	e.rt.mu.Unlock()
	if err := list(true); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("automatic discovery after handoff: %v", err)
	}
	if err := list(false); err != nil {
		t.Fatalf("ordinary port list after handoff: %v", err)
	}
}

func TestDevelopmentPortList(t *testing.T) {
	e, run := developmentFixture(t)
	captured, err := os.ReadFile(filepath.Join("testdata", "listening-ports.txt"))
	if err != nil {
		t.Fatal(err)
	}
	answer := func(code int, stdout, stderr string) {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		e.rt.execStderr = stderr
		e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
			if !slices.Equal(argv, []string{"/bin/sh", "-c", listeningScript}) {
				return 0, "", nil
			}
			return code, stdout, nil
		}
	}
	list := func() (string, error) {
		result, err := e.sched.CallDevelopment(t.Context(), run.ID, control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}, protocol.MethodDevPortList, json.RawMessage(`{"run_id":"`+string(run.ID)+`"}`), func() error { return nil })
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(result)
		return string(encoded), err
	}

	answer(0, string(captured), "")
	const listed = `{"ports":[{"port":5173,"address":"::1","process":"node"},{"port":7000,"address":"127.0.0.1","process":"python3.12"},{"port":8000,"address":"0.0.0.0","process":"python3.12"},{"port":8080,"address":"0.0.0.0","process":"python3.12"},{"port":9000,"address":"127.0.0.1","process":"python3.12"}]}`
	if got, err := list(); err != nil || got != listed {
		t.Fatalf("ports = %s, %v", got, err)
	}

	answer(0, "", "")
	if got, err := list(); err != nil || got != `{"ports":[]}` {
		t.Fatalf("with nothing listening = %s, %v", got, err)
	}

	answer(1, "", "grep: /proc/net/tcp: Permission denied\n")
	if _, err := list(); err == nil || err.Error() != "read the session's listening ports: exit 1: grep: /proc/net/tcp: Permission denied" {
		t.Fatalf("unreadable socket table: %v", err)
	}

	c := e.rt.byName(string(run.ID))
	c.exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if _, err := list(); !errors.Is(err, ErrNoLiveEnvironment) {
		t.Fatalf("finished session: %v", err)
	}
}
