package memberhome

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const (
	moveWork   domain.LoginID = "lgn-work000000"
	moveNewest domain.LoginID = "lgn-aaaa000000"
	moveOlder  domain.LoginID = "lgn-zzzz000000"
	moveAgain  domain.LoginID = "lgn-bbbb000000"
)

func moveCredential(id domain.LoginID) string { return `{"login":"` + string(id) + `"}` }

// moveSource gives mem-ada login work in one of the layouts a Move meets: as
// added on a container server, or signed in again twice on a VM server with
// a directory a container server's sign-in again kept, and returns the
// sign-in it reads.
func moveSource(t *testing.T, l *Logins, renewed bool) domain.LoginID {
	t.Helper()
	ids := []domain.LoginID{moveWork}
	if renewed {
		ids = append(ids, moveNewest, moveOlder)
	}
	for _, id := range ids {
		dir, err := l.Add("mem-ada", "claude", id)
		if err != nil {
			t.Fatal(err)
		}
		writeLoginFile(t, dir, LoginCredentials, moveCredential(id))
	}
	if !renewed {
		return moveWork
	}
	writeLoginFile(t, filepath.Join(l.Root(), "mem-ada", "claude", string(moveWork)+loginKeptSuffix), "kept", "x")
	for _, sign := range []domain.LoginID{moveOlder, moveNewest} {
		if err := l.Renew("mem-ada", "claude", sign, moveWork); err != nil {
			t.Fatal(err)
		}
	}
	return moveNewest
}

// whole reports whether member lists login work and reads want from it.
func whole(l *Logins, member domain.MemberID, want domain.LoginID) bool {
	got, err := l.List(member)
	if err != nil || !slices.ContainsFunc(got, func(s StoredLogin) bool { return s.ID == moveWork }) {
		return false
	}
	cred, err := l.ReadCredential(member, "claude", moveWork, 1024)
	return err == nil && string(cred) == moveCredential(want)
}

// stopMove runs the first k steps of a Move of work from mem-ada to mem-bo,
// as a Move that stopped there would have, and reports whether k was past
// the last step.
func stopMove(t *testing.T, l *Logins, k int) bool {
	t.Helper()
	steps, done, err := l.moveSteps("mem-ada", "mem-bo", "claude", moveWork)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	for _, step := range steps[:min(k, len(steps))] {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	return k > len(steps)
}

// A Move stopped after any of its steps leaves the login whole at one
// member or the other, never at neither; cleanup on either side then
// removes nothing the login reads, and a retry finishes the Move.
func TestAMoveStoppedAtAnyStepLeavesTheLoginWhole(t *testing.T) {
	for _, renewed := range []bool{false, true} {
		for k := 0; ; k++ {
			l := newTestLogins(t)
			want := moveSource(t, l, renewed)
			if stopMove(t, l, k) {
				break
			}
			name := fmt.Sprintf("renewed=%v stopped after %d steps", renewed, k)
			if !whole(l, "mem-ada", want) && !whole(l, "mem-bo", want) {
				t.Fatalf("%s: the login is whole at neither member", name)
			}
			for _, m := range []domain.MemberID{"mem-ada", "mem-bo"} {
				if err := l.RemoveSuperseded(m, "claude", moveWork); err != nil {
					t.Fatalf("%s: cleanup at %s: %v", name, m, err)
				}
			}
			if !whole(l, "mem-ada", want) && !whole(l, "mem-bo", want) {
				t.Fatalf("%s: after cleanup the login is whole at neither member", name)
			}
			if err := l.Move("mem-ada", "mem-bo", "claude", moveWork); err != nil {
				t.Fatalf("%s: the retried Move: %v", name, err)
			}
			if got, err := l.List("mem-ada"); err != nil || len(got) != 0 || !whole(l, "mem-bo", want) {
				t.Fatalf("%s: after the retry mem-ada lists %+v, %v; want the login whole at mem-bo alone", name, got, err)
			}
		}
	}
}

// A destination that signed the login in again while a Move of it was
// stopped keeps that sign-in: the retried Move overwrites nothing there,
// and no cleanup on either side removes it.
func TestAMoveNeverOverwritesANewerSignInAtTheDestination(t *testing.T) {
	for _, renewed := range []bool{false, true} {
		for k := 0; ; k++ {
			l := newTestLogins(t)
			moveSource(t, l, renewed)
			if stopMove(t, l, k) {
				break
			}
			name := fmt.Sprintf("renewed=%v stopped after %d steps", renewed, k)
			dir, err := l.Add("mem-bo", "claude", moveAgain)
			if err != nil {
				t.Fatal(err)
			}
			writeLoginFile(t, dir, LoginCredentials, moveCredential(moveAgain))
			if err := l.Renew("mem-bo", "claude", moveAgain, moveWork); err != nil {
				t.Fatalf("%s: sign in again at mem-bo: %v", name, err)
			}
			for _, m := range []domain.MemberID{"mem-bo", "mem-ada"} {
				if err := l.RemoveSuperseded(m, "claude", moveWork); err != nil {
					t.Fatalf("%s: cleanup at %s: %v", name, m, err)
				}
			}
			if err := l.Move("mem-ada", "mem-bo", "claude", moveWork); err != nil {
				t.Fatalf("%s: the retried Move: %v", name, err)
			}
			if err := l.RemoveSuperseded("mem-bo", "claude", moveWork); err != nil {
				t.Fatal(err)
			}
			if got, err := l.List("mem-ada"); err != nil || len(got) != 0 || !whole(l, "mem-bo", moveAgain) {
				t.Fatalf("%s: mem-ada lists %+v, %v; want mem-bo whole on its own sign-in again", name, got, err)
			}
		}
	}
}

// A Move refuses to put a directory where the destination has one, and
// leaves the login whole where it was.
func TestAMoveReplacesNoDirectoryAtTheDestination(t *testing.T) {
	l := newTestLogins(t)
	want := moveSource(t, l, true)
	taken := filepath.Join(l.Root(), "mem-bo", "claude", string(moveWork)+loginRenewedSep+string(moveOlder))
	if err := os.MkdirAll(taken, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := l.Move("mem-ada", "mem-bo", "claude", moveWork); err == nil {
		t.Fatal("a Move onto an empty directory there already succeeded")
	}
	if entries, err := os.ReadDir(taken); err != nil || len(entries) != 0 {
		t.Fatalf("the destination's directory holds %v, %v; want it as it was", entries, err)
	}
	if !whole(l, "mem-ada", want) && !whole(l, "mem-bo", want) {
		t.Fatal("the login is whole at neither member")
	}
}
