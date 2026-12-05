package api

import (
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// waitsForLock runs write while the test holds member's lock, as another
// key write would, does held once write is seen waiting, and returns
// write's error after the lock is let go.
func waitsForLock(t *testing.T, k *Keys, member domain.MemberID, write func() error, held func()) error {
	t.Helper()
	unlock := k.lock(member)
	done := make(chan error, 1)
	go func() { done <- write() }()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("a key write ran while another held the member's lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	held()
	unlock()
	return <-done
}

// Every write of a member's Linear key takes the member's lock. A Settings
// connect saving while the import holds it is seen by the import, which
// keeps that key; a disconnect waits for the import's save and removes it.
func TestKeyWritesTakeTheMembersLock(t *testing.T) {
	t.Parallel()
	const member = domain.MemberID("mem-made-up")
	k := NewKeys(t.TempDir())
	err := waitsForLock(t, k, member, func() error { return k.PutNew(member, "made-up-imported") }, func() {
		if putErr := k.put(member, "made-up-settings"); putErr != nil {
			t.Fatal(putErr)
		}
	})
	if key, _ := k.Get(member); !errors.Is(err, ErrConnected) || key != "made-up-settings" {
		t.Fatalf("an import while Settings connected = %v, key %q; want ErrConnected and the Settings key kept", err, key)
	}

	if err = waitsForLock(t, k, member, func() error { return k.Delete(member) }, func() {
		if putErr := k.put(member, "made-up-imported"); putErr != nil {
			t.Fatal(putErr)
		}
	}); err != nil {
		t.Fatalf("a disconnect while the import saved = %v; want the saved key removed", err)
	}
	if _, err = k.Get(member); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("after a disconnect that waited for the import's save, Get = %v; want no key", err)
	}

	if err = waitsForLock(t, k, member, func() error { return k.Put(member, "made-up-settings") }, func() {}); err != nil {
		t.Fatal(err)
	}
	if err = k.PutNew(member, "made-up-imported"); !errors.Is(err, ErrConnected) {
		t.Fatalf("an import over a saved key = %v, want ErrConnected", err)
	}
	if err = k.Delete(member); err != nil {
		t.Fatal(err)
	}
	if err = k.PutNew(member, "made-up-imported"); err != nil {
		t.Fatal(err)
	}
	if key, _ := k.Get(member); key != "made-up-imported" {
		t.Fatalf("an import with no key saved = %q", key)
	}
}
