package main

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func runHomeLocks(t *testing.T, reply *fakeReply, path string) (string, error) {
	t.Helper()
	c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodHomeLocks: reply})
	var out strings.Builder
	err := homeLocks(c, path, &out)
	if want := `{"path":"` + path + `"}`; string(reply.params()) != want {
		t.Fatalf("params = %s, want %s", reply.params(), want)
	}
	return out.String(), err
}

func TestHomeLocksPrintsEachLockAndItsHolder(t *testing.T) {
	reply := &fakeReply{result: protocol.HomeLocksResult{
		Locks: []protocol.HomeLock{
			{HomeLockRange: protocol.HomeLockRange{Kind: "fcntl", Mode: "write", Start: 0, End: 9}, Holder: "session", RunID: "run-abc123", Title: "Fix the login", State: "running"},
			{HomeLockRange: protocol.HomeLockRange{Kind: "flock", Mode: "write", Start: 0, End: -1}, Holder: "session", RunID: "run-def456", State: "paused"},
			{HomeLockRange: protocol.HomeLockRange{Kind: "fcntl", Mode: "read", Start: 100, End: -1}, Holder: "session", RunID: "run-ghi789", MemberName: "Bob", State: "frozen"},
			{HomeLockRange: protocol.HomeLockRange{Kind: "flock", Mode: "read", Start: 0, End: -1}, Holder: "terminal", State: "running"},
		},
		Unknown: []protocol.HomeLockRange{{Kind: "fcntl", Mode: "read", Start: 124, End: 124}},
	}}
	got, err := runHomeLocks(t, reply, ".claude/history.db")
	if err != nil {
		t.Fatal(err)
	}
	want := "" +
		"KIND   MODE   RANGE          HOLDER                        SESSION     STATE\n" +
		"fcntl  write  bytes 0-9      your session \"Fix the login\"  run-abc123  running\n" +
		"flock  write  whole file     your session                  run-def456  paused\n" +
		"fcntl  read   bytes 100-end  Bob's session                 run-ghi789  frozen\n" +
		"flock  read   whole file     your Environment terminal                 running\n" +
		"fcntl  read   bytes 124-124  unknown holder\n"
	if got != want {
		t.Fatalf("output:\n%s\nwant:\n%s", got, want)
	}
}

func TestHomeLocksSaysWhenNoLockIsHeld(t *testing.T) {
	got, err := runHomeLocks(t, &fakeReply{result: protocol.HomeLocksResult{Locks: []protocol.HomeLock{}, Unknown: []protocol.HomeLockRange{}}}, "notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	if want := "no lock on notes.txt\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

// The server's refusals reach the person word for word, code included.
func TestHomeLocksShowsTheServersRefusal(t *testing.T) {
	for _, refusal := range []*protocol.Error{
		{Code: protocol.CodeDenied, Message: `"../x" is not a path inside the home`},
		{Code: protocol.CodeDenied, Message: "mnt/data.db is on another mount than the home"},
		{Code: protocol.CodeDenied, Message: ".claude/history.db is on Btrfs: locks cannot be told apart on this file system"},
		{Code: protocol.CodeDenied, Message: ".claude/history.db is on overlayfs: locks cannot be told apart on this file system"},
		{Code: protocol.CodeDenied, Message: "home.locks needs a host kernel of Linux 5.14 or newer; this host runs Linux 5.10.0-test"},
		{Code: protocol.CodeInternal, Message: "could not read the host's locks; the server log has the cause"},
		{Code: protocol.CodeUnavailable, Message: "the server is still taking up the sessions it ran before it restarted; ask again in a moment"},
	} {
		got, err := runHomeLocks(t, &fakeReply{err: refusal}, "x")
		if err == nil || err.Error() != refusal.Error() {
			t.Errorf("error = %v, want %v", err, refusal)
		}
		if got != "" {
			t.Errorf("output on %q = %q, want none", refusal.Message, got)
		}
	}
}
