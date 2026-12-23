package workerdisks

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
)

// A staged state disk is found only for the exact create it was staged
// for, at its own size and digest, and reading it changes nothing. Each
// team's claimed sessions are listed once, from before a VM exists.
func TestAStagedStateIsReadOnlyForItsOwnCreate(t *testing.T) {
	p := New(t.TempDir(), nil, "var/lib/state", "/var/lib/state")
	b := bindingOf(teamA, 3)
	data := bytes.Repeat([]byte("the state of a session\n"), 4096)
	digest := sha256.Sum256(data)
	size := int64(len(data))
	if claims, err := p.Claims(); err != nil || len(claims) != 0 {
		t.Fatalf("a machine with nothing staged lists %v, %v", claims, err)
	}
	if err := p.StateStaged(b, size, digest); err == nil {
		t.Fatal("a state disk was found before any was staged")
	}
	if err := p.StageState(t.Context(), b, []string{"var/lib/state"}, Image{Data: bytes.NewReader(data), Size: size, Digest: digest}); err != nil {
		t.Fatal(err)
	}
	if err := p.StateStaged(b, size, digest); err != nil {
		t.Fatalf("the state disk staged for the create: %v", err)
	}
	// Read twice: nothing was moved or removed by the first.
	if err := p.StateStaged(b, size, digest); err != nil {
		t.Fatalf("the same state disk read again: %v", err)
	}

	other := b
	other.Create = b.Create + "-other"
	later := b
	later.Generation++
	elsewhere := bindingOf(teamB, 3)
	for name, c := range map[string]func() error{
		"another create":     func() error { return p.StateStaged(other, size, digest) },
		"another generation": func() error { return p.StateStaged(later, size, digest) },
		"another team":       func() error { return p.StateStaged(elsewhere, size, digest) },
		"another size":       func() error { return p.StateStaged(b, size-1, digest) },
		"another digest":     func() error { return p.StateStaged(b, size, sha256.Sum256([]byte("other bytes"))) },
	} {
		if err := c(); err == nil {
			t.Errorf("a state disk was found for %s", name)
		}
	}

	claims, err := p.Claims()
	if err != nil || len(claims) != 1 || claims[0] != (Claimed{Team: teamA, Run: b.Run, Generation: b.Generation, Create: b.Create}) {
		t.Fatalf("the claims of a machine with one session staged = %+v, %v", claims, err)
	}
	root, err := p.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "claims", "run-2.json"), []byte("not a claim"), 0o600); err != nil {
		t.Fatal(err)
	}
	if claims, err = p.Claims(); err == nil {
		t.Errorf("a claim that cannot be read was left out: %+v", claims)
	}
	if err = os.Remove(filepath.Join(root, "claims", "run-2.json")); err != nil {
		t.Fatal(err)
	}

	// A team's claims that cannot be listed are no team with none.
	unlisted, err := p.root(teamB)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(unlisted, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(unlisted, "claims"), []byte("no directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if claims, err = p.Claims(); err == nil {
		t.Errorf("a team whose claims cannot be listed was left out: %+v", claims)
	}
	if err = os.Remove(filepath.Join(unlisted, "claims")); err != nil {
		t.Fatal(err)
	}
	if claims, err = p.Claims(); err != nil || len(claims) != 1 {
		t.Errorf("the claims once every team's can be listed = %+v, %v", claims, err)
	}
}
