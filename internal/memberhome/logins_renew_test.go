package memberhome

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Renew gives a login a new directory and leaves the one a running session
// mounted as it was until RemoveSuperseded; the login keeps its id through
// List, Move and Remove, and a second Renew supersedes the first.
func TestRenewGivesALoginANewDirectory(t *testing.T) {
	l := newTestLogins(t)
	const work, sign, again domain.LoginID = "lgn-work000000", "lgn-sign000000", "lgn-agai000000"
	old, addErr := l.Add("mem-ada", "claude", work)
	if addErr != nil {
		t.Fatal(addErr)
	}
	writeLoginFile(t, old, LoginCredentials, `{"old":true}`)
	if super, err := l.Superseded("mem-ada", "claude", work); err != nil || super {
		t.Fatalf("Superseded before a Renew = %v, %v", super, err)
	}
	for _, id := range []domain.LoginID{sign, again} {
		dir, err := l.Add("mem-ada", "claude", id)
		if err != nil {
			t.Fatal(err)
		}
		writeLoginFile(t, dir, LoginCredentials, `{"new":"`+string(id)+`"}`)
	}

	if err := l.Renew("mem-ada", "claude", sign, work); err != nil {
		t.Fatal(err)
	}
	now, pathErr := l.Path("mem-ada", "claude", work)
	if pathErr != nil || now == old {
		t.Fatalf("Path after Renew = %s, %v; want a new directory", now, pathErr)
	}
	if data, _ := os.ReadFile(filepath.Join(now, LoginCredentials)); string(data) != `{"new":"lgn-sign000000"}` {
		t.Fatalf("the login reads %s after Renew", data)
	}
	if data, _ := os.ReadFile(filepath.Join(old, LoginCredentials)); string(data) != `{"old":true}` {
		t.Fatalf("the old directory holds %s after Renew; want it untouched", data)
	}
	if cred, err := l.ReadCredential("mem-ada", "claude", work, 1024); err != nil || string(cred) != `{"new":"lgn-sign000000"}` {
		t.Fatalf("ReadCredential after Renew = %s, %v", cred, err)
	}
	if got, err := l.List("mem-ada"); err != nil || len(got) != 2 || got[0].ID != again || got[1].ID != work {
		t.Fatalf("List after Renew = %+v, %v; want the unrenewed sign-in and work", got, err)
	}

	if err := l.Renew("mem-ada", "claude", again, work); err != nil {
		t.Fatal(err)
	}
	if latest, _ := l.Path("mem-ada", "claude", work); latest == now || latest == old {
		t.Fatalf("Path after a second Renew = %s", latest)
	}
	if super, err := l.Superseded("mem-ada", "claude", work); err != nil || !super {
		t.Fatalf("Superseded after Renew = %v, %v", super, err)
	}
	if err := l.RemoveSuperseded("mem-ada", "claude", work); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{old, now} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s after RemoveSuperseded: %v; want it gone", gone, err)
		}
	}
	if cred, err := l.ReadCredential("mem-ada", "claude", work, 1024); err != nil || string(cred) != `{"new":"lgn-agai000000"}` {
		t.Fatalf("ReadCredential after RemoveSuperseded = %s, %v", cred, err)
	}
	if got, err := l.List("mem-ada"); err != nil || len(got) != 1 || got[0].ID != work {
		t.Fatalf("List once only a renewed directory is left = %+v, %v; want work", got, err)
	}

	if err := l.Move("mem-ada", "mem-bo", "claude", work); err != nil {
		t.Fatal(err)
	}
	if cred, err := l.ReadCredential("mem-bo", "claude", work, 1024); err != nil || string(cred) != `{"new":"lgn-agai000000"}` {
		t.Fatalf("ReadCredential after Move = %s, %v", cred, err)
	}
	if got, _ := l.List("mem-ada"); len(got) != 0 {
		t.Fatalf("the old owner still lists %+v", got)
	}
	if err := l.Remove("mem-bo", "claude", work); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(l.Root(), "mem-bo", "claude"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("after Remove the agent's directory holds %v, %v; want nothing", entries, err)
	}
}

// A Move that stops part way through leaves the renewed login listed where
// it was, so the next reconcile finds it and moves the rest, and the new
// owner already reads the current sign-in, which no reconcile of theirs
// takes for an old one.
func TestAMoveThatStopsKeepsARenewedLoginCurrent(t *testing.T) {
	l := newTestLogins(t)
	const work, newest, older domain.LoginID = "lgn-work000000", "lgn-aaaa000000", "lgn-zzzz000000"
	for _, id := range []domain.LoginID{work, newest, older} {
		dir, err := l.Add("mem-ada", "claude", id)
		if err != nil {
			t.Fatal(err)
		}
		writeLoginFile(t, dir, LoginCredentials, `{"login":"`+string(id)+`"}`)
	}
	for _, sign := range []domain.LoginID{older, newest} {
		if err := l.Renew("mem-ada", "claude", sign, work); err != nil {
			t.Fatal(err)
		}
	}
	blocker := filepath.Join(l.Root(), "mem-bo", "claude", string(work)+loginRenewedSep+string(older))
	writeLoginFile(t, blocker, "taken", "x")

	if err := l.Move("mem-ada", "mem-bo", "claude", work); err == nil {
		t.Fatal("Move onto a taken directory succeeded")
	}
	if got, err := l.List("mem-ada"); err != nil || len(got) != 1 || got[0].ID != work {
		t.Fatalf("List of the old owner after a Move that stopped = %+v, %v; want work", got, err)
	}
	want := `{"login":"lgn-aaaa000000"}`
	if cred, err := l.ReadCredential("mem-bo", "claude", work, 1024); err != nil || string(cred) != want {
		t.Fatalf("the new owner reads %s, %v after a Move that stopped; want the current sign-in", cred, err)
	}
	if err := l.RemoveSuperseded("mem-bo", "claude", work); err != nil {
		t.Fatal(err)
	}
	if cred, err := l.ReadCredential("mem-bo", "claude", work, 1024); err != nil || string(cred) != want {
		t.Fatalf("the new owner reads %s, %v after RemoveSuperseded; want the current sign-in kept", cred, err)
	}

	const again domain.LoginID = "lgn-bbbb000000"
	dir, err := l.Add("mem-bo", "claude", again)
	if err != nil {
		t.Fatal(err)
	}
	writeLoginFile(t, dir, LoginCredentials, `{"login":"lgn-bbbb000000"}`)
	if err = l.Renew("mem-bo", "claude", again, work); err != nil {
		t.Fatal(err)
	}
	if err = l.RemoveSuperseded("mem-bo", "claude", work); err != nil {
		t.Fatal(err)
	}
	if err = l.Move("mem-ada", "mem-bo", "claude", work); err != nil {
		t.Fatalf("the retried Move: %v", err)
	}
	if got, listErr := l.List("mem-ada"); listErr != nil || len(got) != 0 {
		t.Fatalf("List of the old owner after the retried Move = %+v, %v; want nothing", got, listErr)
	}
	if err = l.RemoveSuperseded("mem-bo", "claude", work); err != nil {
		t.Fatal(err)
	}
	if cred, readErr := l.ReadCredential("mem-bo", "claude", work, 1024); readErr != nil || string(cred) != `{"login":"lgn-bbbb000000"}` {
		t.Fatalf("the new owner reads %s, %v after the retried Move; want their own sign-in again", cred, readErr)
	}
}
