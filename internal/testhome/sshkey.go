package testhome

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

// Ed25519Key generates a throwaway ed25519 private key.
func Ed25519Key(t testing.TB) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
