package memberhome

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	if entries, err := os.ReadDir(filepath.Join(l.Root(), "mem-ada", "claude")); err != nil || len(entries) != 0 {
		t.Fatalf("old owner still holds %v, %v", entries, err)
	}
}

func TestMoveRetriesAfterAnotherMerge(t *testing.T) {
	l := newTestLogins(t)
	const work, first, next domain.LoginID = "lgn-work000000", "lgn-sign000000", "lgn-agai000000"
	for _, owner := range []domain.MemberID{"mem-ada", "mem-bo"} {
		id := first
		if owner == "mem-bo" {
			id = next
		}
		dir, err := l.Add(owner, "claude", id)
		if err != nil {
			t.Fatal(err)
		}
		writeLoginFile(t, dir, LoginCredentials, string(id))
		if err := l.Renew(owner, "claude", id, work); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Move("mem-ada", "mem-bo", "claude", work); err != nil {
		t.Error(err)
	}
	for _, owner := range []domain.MemberID{"mem-ada", "mem-bo", "mem-ada", "mem-bo"} {
		if err := l.Move(owner, "mem-cy", "claude", work); err != nil {
			t.Fatal(err)
		}
	}
	if cred, err := l.ReadCredential("mem-cy", "claude", work, 1024); err != nil || string(cred) != string(next) {
		t.Fatalf("after chained merge = %s, %v", cred, err)
	}
}

func TestMovePreservesSourceWhenDestinationGenerationIsMissing(t *testing.T) {
	l := newTestLogins(t)
	const work, sign domain.LoginID = "lgn-work000000", "lgn-sign000000"
	src, err := l.Add("mem-ada", "claude", work)
	if err != nil {
		t.Fatal(err)
	}
	writeLoginFile(t, src, LoginCredentials, "original")
	if _, err := l.Add("mem-bo", "claude", sign); err != nil {
		t.Fatal(err)
	}
	if err := l.Renew("mem-bo", "claude", sign, work); err != nil {
		t.Fatal(err)
	}
	dst, err := l.Path("mem-bo", "claude", work)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dst); err != nil {
		t.Fatal(err)
	}
	if err := l.Move("mem-ada", "mem-bo", "claude", work); err == nil {
		t.Fatal("move accepted a dangling destination pointer")
	}
	if cred, err := l.ReadCredential("mem-ada", "claude", work, 1024); err != nil || string(cred) != "original" {
		t.Fatalf("source after failed move = %s, %v", cred, err)
	}
	// The same dangling pointer is no evidence of a newer copy when
	// both members have since merged into a third.
	if err := l.Move("mem-ada", "mem-cy", "claude", work, "mem-bo"); err != nil {
		t.Fatal(err)
	}
	if err := l.Move("mem-bo", "mem-cy", "claude", work); err != nil {
		t.Fatal(err)
	}
	if cred, err := l.ReadCredential("mem-cy", "claude", work, 1024); err != nil || string(cred) != "original" {
		t.Fatalf("survivor got %s, %v", cred, err)
	}
}
