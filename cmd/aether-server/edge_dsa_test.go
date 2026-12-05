package main

import (
	"bytes"
	"crypto/dsa" //nolint:staticcheck // a DSA host key still loads; edge status names it
	"crypto/rand"
	"encoding/asn1"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edgeagent "github.com/3xDevOps/cloudfield/internal/edge/agent"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
)

// writeDSAHostKey writes a DSA host key where the server keeps its own,
// in the PEM form ssh.ParsePrivateKey reads.
func writeDSAHostKey(t *testing.T, dataDir string) {
	t.Helper()
	var key dsa.PrivateKey
	if err := dsa.GenerateParameters(&key.Parameters, rand.Reader, dsa.L1024N160); err != nil {
		t.Fatal(err)
	}
	if err := dsa.GenerateKey(&key, rand.Reader); err != nil {
		t.Fatal(err)
	}
	der, err := asn1.Marshal(struct {
		Version       int
		P, Q, G, Y, X *big.Int
	}{0, key.P, key.Q, key.G, key.Y, key.X})
	if err != nil {
		t.Fatal(err)
	}
	path := server.HostKeyPath(dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "DSA PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
}

// edge status says, on one line, that a server with a DSA host key does
// not sign its messages to the edge, and what would; it leaves the key as
// it is. Other host keys get no such line.
func TestEdgeStatusNamesADSAHostKey(t *testing.T) {
	dsaDir, edDir := t.TempDir(), t.TempDir()
	writeDSAHostKey(t, dsaDir)
	before, err := os.ReadFile(server.HostKeyPath(dsaDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serverID(edDir); err != nil {
		t.Fatal(err)
	}
	line := "signing      this server's host key is DSA, so its messages to the edge are not signed; signing them needs an Ed25519, ECDSA or RSA host key, " +
		"and Cloudfield does not change " + server.HostKeyPath(dsaDir) + "\n"
	for _, dir := range []string{dsaDir, edDir} {
		var out bytes.Buffer
		if err := edgeStatus(&out, dir, edgeagent.DefaultURL, serversetup.DefaultConfigPath, edgeproto.PolicyApprovedDevices, time.Now()); err != errNotConnected {
			t.Fatalf("status = %v, want %v", err, errNotConnected)
		}
		if got := strings.Contains(out.String(), "signing  "); got != (dir == dsaDir) {
			t.Errorf("signing line shown = %v for %s:\n%s", got, dir, out.String())
		}
		if dir == dsaDir && !strings.Contains(out.String(), line) {
			t.Errorf("status lacks %q:\n%s", line, out.String())
		}
	}
	if after, err := os.ReadFile(server.HostKeyPath(dsaDir)); err != nil || !bytes.Equal(after, before) {
		t.Errorf("the host key changed: %v", err)
	}
}
