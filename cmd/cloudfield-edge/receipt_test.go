package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	edgestore "github.com/cloudfield-ai/cloudfield/internal/edge/store"
	"github.com/cloudfield-ai/cloudfield/internal/provision"
	"github.com/cloudfield-ai/cloudfield/internal/provision/provisiontest"
)

func TestReceiptCommands(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	path := filepath.Join(dir, "edge.db")
	s, err := edgestore.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	owner := edgeproto.Account{Provider: "github", Subject: "42", Login: "octo"}
	if _, err = s.SignIn(ctx, owner, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	issuer := provisiontest.New(t)
	anchor := provisiontest.Key(issuer.Root)
	file := filepath.Join(dir, "order.json")
	now := time.Now()
	st := issuer.Statement(testServer, owner, now)
	order := issuer.FileOf(t, st, now)
	const install = "provision-install"
	const read = "provision-read"
	const check = "provision-check"
	const id = "0123456789abcdef0123456789abcdef"
	env := map[string]string{}
	command := func(success bool, verb, installation string, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmdErr := servers(append([]string{verb, "--data", dir, "--installation-id", installation}, args...), envOf(env), &out)
		if (cmdErr == nil) != success || (!success && out.Len() != 0) {
			t.Fatalf("%s: %s, %v", verb, out.String(), cmdErr)
		}
		return out.String()
	}
	command(false, check, id, testServer, "github:42")
	env[receiptsEnv] = "1"
	command(false, check, strings.ToUpper(id), testServer, "github:42")
	command(false, check, id, testServer, "github:43")
	command(false, read, id, testServer)
	if got := command(true, check, id, testServer, "github:42"); got != "{\"eligible_absent\":true}\n" {
		t.Fatal(got)
	}
	provisiontest.Write(t, file, order)
	command(false, install, id, file)
	command(false, install, id, "--anchor", provisiontest.Key(provisiontest.New(t).Root), file)
	altered := order
	altered.Anchor = provisiontest.Key(provisiontest.New(t).Root)
	provisiontest.Write(t, file, altered)
	command(false, install, id, "--anchor", anchor, file)
	// The signing clock tolerance does not extend the receipt window.
	for _, delta := range []time.Duration{20 * time.Second, -provision.OwnerStatementTTL - time.Second} {
		skewed := issuer.File(t, testServer, owner, now.Add(delta))
		if _, err = skewed.FirstOwner(testServer, now); err != nil {
			t.Fatal(err)
		}
		provisiontest.Write(t, file, skewed)
		command(false, install, id, "--anchor", anchor, file)
	}
	short := issuer.FileOf(t, st, st.NotAfter.Add(-time.Second-provision.KeyCertificateTTL))
	if _, err = short.FirstOwner(testServer, now); err != nil {
		t.Fatal(err)
	}
	provisiontest.Write(t, file, short)
	command(false, install, id, "--anchor", anchor, file)
	command(true, check, id, testServer, "github:42")
	data, err := json.Marshal(order)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, append(data, '{', '}'), 0600); err != nil {
		t.Fatal(err)
	}
	command(false, install, id, "--anchor", anchor, file)
	data = append(data, ' ', '\n')
	if err = os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	command(true, check, id, testServer, "github:42")
	command(true, install, id, "--anchor", anchor, file)
	// Discard the install reply. A new command must recover the originally
	// verified bytes even after the input is replaced with a second order.
	provisiontest.Write(t, file, issuer.File(t, testServer, owner, now))
	command(false, install, id, "--anchor", anchor, file)
	other := strings.Repeat("b", 32)
	command(false, check, other, testServer, "github:42")
	command(false, install, other, "--anchor", anchor, file)
	command(false, read, other, testServer)
	got := command(true, read, id, testServer)
	want := edgestore.ProvisionReceipt{InstallationID: id, ServerID: testServer, Owner: st.Owner, StatementID: st.StatementID,
		Digest: fmt.Sprintf("%x", sha256.Sum256(data)), IssuedAt: st.IssuedAt, NotAfter: st.NotAfter}
	encoded, err := json.Marshal(want)
	if err != nil || got != string(encoded)+"\n" {
		t.Fatalf("read: %s, want %s", got, encoded)
	}
	if _, err = run(t, dir, "servers", "remove", testServer); err != nil {
		t.Fatal(err)
	}
	if _, err = run(t, dir, "servers", "provision", "--anchor", anchor, file); err != nil {
		t.Fatal(err)
	}
	command(false, read, id, testServer)
	command(false, install, other, "--anchor", anchor, file)
}
