package fleetsession

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// socketOf is where the socket of port of team's run-1 at generation 1 is
// under root, as the machine lays its VMs' sockets out.
func socketOf(root, team string, port string) string {
	return filepath.Join(root, team, "streams", "run-1", "1", port, "agent.sock")
}

// closedSoon reports whether the machine closes a connection made to the
// socket at path without sending anything: a VM with no link to its
// controller gets no stream.
func closedSoon(t *testing.T, path string) bool {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("no socket listens at %s: %v", path, err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err = conn.Read(make([]byte, 1))
	return err != nil && !os.IsTimeout(err)
}

// A VM's sockets are listening when Listen returns, each alone in a folder
// of the machine's own service. The same call again changes nothing,
// other sockets for the generation are refused, and so is a path that is
// too long or whose folder holds something else. Unlisten removes them,
// and a generation that never listened is nothing to it.
func TestAVMsSocketsListenUntilItsVMIsGone(t *testing.T) {
	h := newLot(t, true)
	// Short, as a Unix socket's path must be.
	root, err := os.MkdirTemp("", "ls")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	ls := h.service.Listeners(root)
	b := hostvm.Binding{Team: teamkey.Key(teamA), Run: "run-1", Generation: 1, Create: orderCreate}
	sockets := map[uint32]string{1025: socketOf(root, teamA, "1025"), 1023: socketOf(root, teamA, "1023")}

	if err = ls.Listen(t.Context(), b, sockets); err != nil {
		t.Fatal(err)
	}
	for port, path := range sockets {
		dir, statErr := os.Stat(filepath.Dir(path))
		if statErr != nil || dir.Mode().Perm() != 0o700 {
			t.Errorf("the folder of port %d: %v, %v", port, dir, statErr)
		}
		if !closedSoon(t, path) {
			t.Errorf("a VM with no link to its controller got a stream on port %d", port)
		}
	}
	if err = ls.Listen(t.Context(), b, sockets); err != nil {
		t.Errorf("the same sockets again: %v", err)
	}
	if err = ls.Listen(t.Context(), b, map[uint32]string{1025: sockets[1025]}); err == nil {
		t.Error("other sockets were taken for a generation that listens already")
	}

	other := hostvm.Binding{Team: teamkey.Key(teamB), Run: "run-1", Generation: 1, Create: orderCreate}
	long := filepath.Join(root, teamB, "streams", "run-1", "1", "1025", strings.Repeat("s", 120))
	if err = ls.Listen(t.Context(), other, map[uint32]string{1025: long}); err == nil {
		t.Error("a socket was bound at a path that is too long")
	}
	crowded := socketOf(root, teamB, "1025")
	if err = os.MkdirAll(filepath.Dir(crowded), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(filepath.Dir(crowded), "another"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = ls.Listen(t.Context(), other, map[uint32]string{1025: crowded}); err == nil {
		t.Error("a socket was bound in a folder that holds something else")
	}
	if _, err = os.Stat(filepath.Join(filepath.Dir(crowded), "another")); err != nil {
		t.Errorf("the refused socket's folder lost what it held: %v", err)
	}
	if err = ls.Listen(t.Context(), hostvm.Binding{Run: "run-1", Generation: 1}, sockets); err == nil {
		t.Error("sockets were taken for no team")
	}
	if err = ls.Listen(t.Context(), other, map[uint32]string{1026: socketOf(root, teamA, "1026")}); err == nil {
		t.Error("a team's VM was given a socket in another team's folder")
	}
	if err = ls.Listen(t.Context(), other, map[uint32]string{1026: socketOf(root, teamB, "1027")}); err == nil {
		t.Error("a socket was bound in the folder of another port")
	}

	if err = ls.Unlisten(t.Context(), teamkey.Key(teamA), "run-1", 2); err != nil {
		t.Errorf("a generation that never listened: %v", err)
	}
	if _, err = os.Stat(sockets[1025]); err != nil {
		t.Errorf("another generation's end removed this one's socket: %v", err)
	}
	if err = ls.Unlisten(t.Context(), teamkey.Key(teamA), "run-1", 1); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, teamA, "streams", "run-1", "1")); !os.IsNotExist(err) {
		t.Errorf("after the VM was gone its sockets' folder is still there: %v", err)
	}
	if _, err = net.Dial("unix", sockets[1025]); err == nil {
		t.Error("a socket still listens for a VM that is gone")
	}
}

// After the machine's service started again it listens on every socket it
// left, for each team's own VMs, and on nothing that is no socket's place.
func TestSocketsListenAgainAfterARestart(t *testing.T) {
	h := newLot(t, true)
	root, err := os.MkdirTemp("", "ls")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	first := h.service.Listeners(root)
	left := map[string]string{teamA: socketOf(root, teamA, "1025"), teamB: socketOf(root, teamB, "1025")}
	for team, path := range left {
		b := hostvm.Binding{Team: teamkey.Key(team), Run: "run-1", Generation: 1, Create: orderCreate}
		if err = first.Listen(t.Context(), b, map[uint32]string{1025: path}); err != nil {
			t.Fatal(err)
		}
	}
	// The service stops: its listeners close, their files stay.
	for key, held := range first.open {
		_ = held.close.Close()
		delete(first.open, key)
	}
	// A folder with no record of sockets is nobody's to listen for.
	if err = os.MkdirAll(filepath.Join(root, teamA, "streams", "run-1", "7", "1025"), 0o700); err != nil {
		t.Fatal(err)
	}

	h.restart()
	again := h.service.Listeners(root)
	if err = again.Reattach(t.Context()); err != nil {
		t.Fatal(err)
	}
	for team, path := range left {
		if !closedSoon(t, path) {
			t.Errorf("team %s's VM got a stream with no link to its controller", team)
		}
	}
	if len(again.open) != 2 {
		t.Errorf("after the restart the machine listens for %d VMs, want 2", len(again.open))
	}
	if err = again.Unlisten(t.Context(), teamkey.Key(teamA), "run-1", 1); err != nil {
		t.Fatal(err)
	}
	if !closedSoon(t, left[teamB]) {
		t.Error("one team's VM going took another team's socket")
	}
}
