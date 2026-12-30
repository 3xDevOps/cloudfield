package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"golang.org/x/crypto/ssh"
)

func TestEdgeURLOptionIsValidated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	var out bytes.Buffer
	if err := configSet(&out, path, "edge-url", "http://edge.example.com"); err == nil {
		t.Error("config accepted a plain-http edge url")
	}
	for _, ok := range []string{"", "https://edge.example.com"} {
		if err := configSet(&out, path, "edge-url", ok); err != nil {
			t.Errorf("config set edge-url %q: %v", ok, err)
		}
	}
}

func TestEdgeStatusAndClaimCode(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	if err := edgeClaimCode(&out, dir, "https://edge.example", ""); err != nil {
		t.Fatal(err)
	}
	id, err := serverID(dir)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	code := strings.TrimSuffix(strings.TrimPrefix(lines[2], "  cloudfield link --claim "), " --edge https://edge.example")
	zone, _ := time.Now().Zone()
	if len(lines) != 7 || !strings.HasPrefix(code, id+"-") ||
		lines[0] != "On your computer, sign in with GitHub and claim the server:" ||
		lines[1] != "  cloudfield login --edge https://edge.example" ||
		lines[3] != "or paste the claim link into the app: cloudfield://claim?edge=https%3A%2F%2Fedge.example&server="+id+"#"+strings.TrimPrefix(code, id+"-") ||
		!strings.HasPrefix(lines[4], "The code is valid for 30 min, until ") || !strings.HasSuffix(lines[4], " "+zone+", 5 attempts.") ||
		lines[5] != "The first GitHub account to claim it owns it." {
		t.Errorf("claim-code output:\n%s", out.String())
	}
	out.Reset()
	if err := edgeClaimCode(&out, dir, "https://edge.example", ""); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(out.String(), "\n"); !strings.HasPrefix(lines[0], "It replaces the code issued earlier, which was valid for 30 min, until ") ||
		!strings.HasSuffix(lines[0], " and no longer works.") {
		t.Errorf("a code replacing a valid one does not say so:\n%s", out.String())
	}

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := edgeagent.OpenState(dir).Trust(pub, nil, time.Time{}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := edgeStatus(&out, dir, edgeagent.DefaultURL, serversetup.DefaultConfigPath, false, false, time.Now()); !errors.Is(err, errNotConnected) {
		t.Fatalf("status of a server that never connected = %v, want %v", err, errNotConnected)
	}
	for _, want := range []string{id, edgeproto.EdgeKeyFingerprint(pub), "valid for 30 min, until ", "5 attempts left",
		"connector   https://edge.cloudfield.ai/mcp/" + id + "  (add it to a supported MCP client; get a code: cloudfield mcp)\n",
		"connection  never connected: no server using " + dir + " has recorded an attempt to reach the edge\n",
		"why         the service is not running, is still starting, exits during startup, or started before edge-url was set and needs a restart\n",
		"next        sudo systemctl status cloudfield-server; sudo journalctl -u cloudfield-server -n 50 --no-pager"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
}

// TestEdgeStatusReportsAStaleConnection reads status.json as a server
// left it: connected is shown only while the heartbeat is fresh and the
// server process runs.
func TestEdgeStatusReportsAStaleConnection(t *testing.T) {
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	since := now.Add(-time.Hour)
	tests := []struct {
		name   string
		status edgeagent.Status
		want   []string
		err    error
	}{
		{"fresh", edgeagent.Status{Connected: true, Since: since, PID: os.Getpid(), Heartbeat: now.Add(-5 * time.Second)},
			[]string{"connection  connected since", "the edge last answered 5s ago"}, nil},
		{"universal connector", edgeagent.Status{Connected: true, Since: since, PID: os.Getpid(), Heartbeat: now, Protocol: edgeproto.VersionUniversalMCP},
			[]string{"connector   https://edge.cloudfield.ai/mcp/", "universal   https://edge.cloudfield.ai/mcp  (the connector URL for members with a GitHub account linked; cloudfield mcp prints each member's)"}, nil},
		{"regional relay chosen", edgeagent.Status{Edge: edgeagent.DefaultURL, Connected: true, Since: since, PID: os.Getpid(), Heartbeat: now,
			Regional: &edgeagent.Regional{Relay: "https://relay-eu.example.test", At: now.Add(-2 * time.Minute), Times: []edgeagent.Timing{
				{Origin: edgeagent.DefaultURL, Took: 85 * time.Millisecond},
				{Origin: "https://relay-eu.example.test", Took: 12340 * time.Microsecond},
				{Origin: "https://relay-us.example.test", Error: "GET https://relay-us.example.test/v1/relay answered 503 Service Unavailable"},
			}}},
			[]string{"regional    https://relay-eu.example.test answered fastest (edge 85ms, https://relay-eu.example.test 12.3ms, " +
				"https://relay-us.example.test: GET https://relay-us.example.test/v1/relay answered 503 Service Unavailable), measured 2m0s ago"}, nil},
		{"the edge fastest", edgeagent.Status{Edge: edgeagent.DefaultURL, Connected: true, Since: since, PID: os.Getpid(), Heartbeat: now,
			Regional: &edgeagent.Regional{At: now, Times: []edgeagent.Timing{
				{Origin: edgeagent.DefaultURL, Took: 9 * time.Millisecond}, {Origin: "https://relay-eu.example.test", Took: 140 * time.Millisecond},
			}}},
			[]string{"regional    none: the edge answered fastest (edge 9ms, https://relay-eu.example.test 140ms), measured 0s ago"}, nil},
		{"hung", edgeagent.Status{Connected: true, Since: since, PID: os.Getpid(), Heartbeat: now.Add(-3 * time.Minute)},
			[]string{"connection  stale: reported connected since", "no answer from the edge for 3m0s (limit 40s)", "next        sudo systemctl status cloudfield-server"}, errNotConnected},
		{"killed", edgeagent.Status{Connected: true, Since: since, PID: gone.Process.Pid, Heartbeat: now},
			[]string{"stale: reported connected since", fmt.Sprintf("server process %d is not running", gone.Process.Pid)}, errNotConnected},
		{"before heartbeats", edgeagent.Status{Connected: true, Since: since},
			[]string{"connected since", "unchecked: the running server records no heartbeat", "next        sudo systemctl restart cloudfield-server"}, nil},
		{"stopped", edgeagent.Status{Error: "server stopped", Since: since},
			[]string{"disconnected since", "server stopped"}, errNotConnected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if _, err := serverID(dir); err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(tt.status)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(edgeagent.StateDir(dir), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(edgeagent.StateDir(dir), "status.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := edgeStatus(&out, dir, edgeagent.DefaultURL, serversetup.DefaultConfigPath, false, false, now); err != tt.err {
				t.Fatalf("status = %v, want %v", err, tt.err)
			}
			for _, want := range append(tt.want, "measures    the server->edge control connection; it does not prove clients can reach the server") {
				if !strings.Contains(out.String(), want) {
					t.Errorf("status lacks %q:\n%s", want, out.String())
				}
			}
		})
	}
}

// claim-code --admin names the existing admin a console recovery binds
// the claiming account to. A member who is not an admin, or none, is
// refused before a code exists, and so is a code without --admin on a
// server that has members. The server may still run the previous release
// on the database, so claim-code reads that schema and leaves it as it
// found it.
func TestClaimCodeForAnAdmin(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cloudfield.db")
	db, err := storetest.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	admin := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#e6194b", Role: domain.RoleAdmin}
	viewer := &domain.Member{DisplayName: "Vic", PublicKey: deviceKey(t), Color: "#3cb44b", Role: domain.RoleViewer}
	pending := &domain.Member{DisplayName: "Pat", TailnetLogin: "pat@example.com", Role: domain.RoleAdmin, Pending: true}
	for _, m := range []*domain.Member{admin, viewer, pending} {
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	previousSchema(t, path)
	state := edgeagent.OpenState(dir)
	var out bytes.Buffer
	for id, want := range map[domain.MemberID]string{
		pending.ID: "is pending. Claim the server with an already admitted admin first",
		viewer.ID:  "is viewer; console recovery restores an admin",
		"nobody":   "no member nobody; the admins are: " + string(admin.ID) + " (Ada)",
		"": "the server has members, so a claim without --admin would be refused; name the admin to connect: cloudfield-server edge claim-code --admin <member id>; " +
			"the admins are: " + string(admin.ID) + " (Ada); an admin reaches the same result from the dashboard",
	} {
		if err := edgeClaimCode(&out, dir, "https://edge.example", id); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("claim-code --admin %s = %v, want %q", id, err, want)
		}
		if _, ok, _ := state.ClaimCode(); ok {
			t.Fatalf("claim-code --admin %s issued a code", id)
		}
	}
	if err := edgeClaimCode(&out, dir, "https://edge.example", admin.ID); err != nil {
		t.Fatal(err)
	}
	if c, ok, err := state.ClaimCode(); err != nil || !ok || c.Admin != string(admin.ID) {
		t.Fatalf("claim code = %+v, %v, %v; want one naming %s", c, ok, err, admin.ID)
	}
	if !strings.Contains(out.String(), "or paste the claim link into the app: cloudfield://claim?edge=") ||
		!strings.Contains(out.String(), "binds the claiming account to admin Ada ("+string(admin.ID)+")") {
		t.Fatalf("claim-code --admin does not say what the claim does:\n%s", out.String())
	}
	if v, err := store.ReadSchemaVersion(path); err != nil || v != store.SchemaVersion()-1 {
		t.Fatalf("schema version = %d, %v after claim-code; want %d, as it was", v, err, store.SchemaVersion()-1)
	}
}

// An upgraded server whose config never named edge-url must not start
// dialing an edge: only setup, or an explicit flag or config key, turns it
// on.
func TestEdgeIsOffUnlessConfigured(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := serversetup.WriteConfig(path, map[string]string{"addr": ":2300"}); err != nil {
		t.Fatal(err)
	}
	o, _, _, err := loadOptions("serve", []string{"--config", path}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if *o.edgeURL != "" {
		t.Fatalf("edge-url = %q from a config without it, want empty", *o.edgeURL)
	}
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	serveFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if v, ok := installValues(fs)["edge-url"]; ok {
		t.Fatalf("install without --edge-url wrote edge-url = %q", v)
	}
	fs = flag.NewFlagSet("install", flag.ContinueOnError)
	serveFlags(fs)
	if err := fs.Parse([]string{"--edge-url", edgeagent.DefaultURL}); err != nil {
		t.Fatal(err)
	}
	if v := installValues(fs)["edge-url"]; v != edgeagent.DefaultURL {
		t.Fatalf("install --edge-url wrote %q, want %s", v, edgeagent.DefaultURL)
	}
}

// edge move takes the address before its flags, and moves nothing
// before the server has pinned its edge's key, which is what shows the
// new address is the same edge.
func TestEdgeMoveNeedsAPinnedKey(t *testing.T) {
	t.Setenv("SUDO_USER", "ubuntu")
	dir := t.TempDir()
	path := filepath.Join(dir, "server.conf")
	values := map[string]string{"data-dir": dir, "edge-url": "https://edge.cloudfield.ai"}
	if err := serversetup.WriteConfig(path, values); err != nil {
		t.Fatal(err)
	}
	if err := edgeCmd([]string{"move", "--config", path}); err == nil || err.Error() != edgeUsage {
		t.Errorf("move without an address: %v, want the usage", err)
	}
	err := edgeCmd([]string{"move", "https://edge.example.com", "--config", path})
	if want := "no edge key is pinned for https://edge.cloudfield.ai yet, so nothing shows that https://edge.example.com is the same edge; " +
		"start the server, let it connect once, and run edge move again. If https://edge.cloudfield.ai no longer answers for this edge: " +
		"confirm https://edge.example.com and the edge key's fingerprint with whoever runs the edge, " +
		"then run sudo cloudfield-server config set edge-url https://edge.example.com --config " + path +
		", sudo cloudfield-server edge trust --config " + path + " (it shows the fingerprint to compare; type yes) and sudo systemctl restart cloudfield-server"; err == nil || err.Error() != want {
		t.Errorf("move without a pinned key: %v, want %q", err, want)
	}
	if got, err := serversetup.Load(path); err != nil || got["edge-url"] != "https://edge.cloudfield.ai" {
		t.Errorf("config after a refused move: %v, %v", got, err)
	}
}

// A flag that overrides the config's edge-url refuses edge move before it
// dials anything, since the move would write the file the flag overrides.
func TestEdgeMoveRefusesAFlagOverrideFirst(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.conf")
	const file, flagged = "https://edge-old.example.test", "https://edge-flag.example.test"
	if err := serversetup.WriteConfig(path, map[string]string{"data-dir": dir, "edge-url": file}); err != nil {
		t.Fatal(err)
	}
	err := edgeCmd([]string{"move", "https://edge-new.example.test", "--config", path, "--edge-url", flagged})
	if want := path + ` gives edge-url "` + file + `" and data-dir "` + dir + `", but edge move runs with "` + flagged + `" and "` + dir +
		`" from its flags; nothing changed, run it again without --edge-url or --data-dir`; fmt.Sprint(err) != want {
		t.Errorf("move: %v\nwant: %s", err, want)
	}
	if _, err = os.Stat(server.HostKeyPath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused move made a host key: %v", err)
	}
}

// An empty --edge-url on edge move is a flag override of the file, not an
// edge that is off.
func TestEdgeMoveRefusesAnEmptyFlagOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.conf")
	const file = "https://edge-old.example.test"
	if err := serversetup.WriteConfig(path, map[string]string{"data-dir": dir, "edge-url": file}); err != nil {
		t.Fatal(err)
	}
	err := edgeCmd([]string{"move", "https://edge-new.example.test", "--config", path, "--edge-url="})
	if want := path + ` gives edge-url "` + file + `" and data-dir "` + dir + `", but edge move runs with "" and "` + dir +
		`" from its flags; nothing changed, run it again without --edge-url or --data-dir`; fmt.Sprint(err) != want {
		t.Errorf("move: %v\nwant: %s", err, want)
	}
}

// edge move decides on the one config it read at the start: a file
// changed since to the address a flag gave does not turn a flag override
// into a move, and nothing is dialed or created.
func TestEdgeMoveDecidesOnTheConfigItRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.conf")
	const read, flagged = "https://edge-old.example.test", "https://edge-flag.example.test"
	if err := serversetup.WriteConfig(path, map[string]string{"data-dir": dir, "edge-url": flagged}); err != nil {
		t.Fatal(err)
	}
	err := edgeMove(io.Discard, dir, flagged, "https://edge-new.example.test", path, map[string]string{"data-dir": dir, "edge-url": read})
	if want := path + ` gives edge-url "` + read + `" and data-dir "` + dir + `", but edge move runs with "` + flagged + `" and "` + dir +
		`" from its flags; nothing changed, run it again without --edge-url or --data-dir`; fmt.Sprint(err) != want {
		t.Errorf("move: %v\nwant: %s", err, want)
	}
	if _, err = os.Stat(server.HostKeyPath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused move made a host key: %v", err)
	}
}

// A move that passed its checks writes the new edge-url, then says how
// to apply it and how to move back, both as an admin types them under
// sudo. Until the restart, edge status says the running server is still
// at the old address.
func TestApplyMoveAndThePendingRestart(t *testing.T) {
	t.Setenv("SUDO_USER", "ubuntu")
	dir := t.TempDir()
	path := filepath.Join(dir, "server.conf")
	const from, to = "https://edge.example.com", "https://edge.cloudfield.ai"
	if err := serversetup.WriteConfig(path, map[string]string{"data-dir": dir, "edge-url": from}); err != nil {
		t.Fatal(err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := edgeagent.OpenState(dir).Trust(pub, nil, time.Time{}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	held, herr := edgeagent.OpenState(dir).HoldPin()
	if herr != nil {
		t.Fatal(herr)
	}
	defer held.Close()
	if err := applyMove(&out, dir, from, path, map[string]string{"data-dir": dir, "edge-url": from}, held, edgeagent.Moved{To: to}); err != nil {
		t.Fatal(err)
	}
	want := "enrolled at " + to + ", an address of the same edge (edge key " + edgeproto.EdgeKeyFingerprint(pub) + ", still pinned); " +
		"the edge announces " + from + " too, so links and connectors made there keep working\n" +
		path + ": edge-url = " + to + " (was " + from + ")\n" +
		"apply it with:\n  sudo systemctl restart cloudfield-server\n" +
		"to move back:\n  sudo cloudfield-server edge move " + from + " --config " + path + "\n"
	if out.String() != want {
		t.Errorf("move output:\n%s\nwant:\n%s", out.String(), want)
	}
	if got, err := serversetup.Load(path); err != nil || got["edge-url"] != to {
		t.Errorf("config after the move: %v, %v", got, err)
	}

	if _, err := serverID(dir); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(edgeagent.Status{Edge: from, Connected: true, Since: time.Now(), PID: os.Getpid(), Heartbeat: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(edgeagent.StateDir(dir), "status.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := edgeStatus(&out, dir, to, serversetup.DefaultConfigPath, false, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if want := "running     the running server is at " + from + "; restart to apply edge-url: sudo systemctl restart cloudfield-server\n"; !strings.Contains(out.String(), want) {
		t.Errorf("status before the restart lacks %q:\n%s", want, out.String())
	}
}

// edge-access is gone: config set refuses it, and a config file that
// still has it starts the server.
func TestEdgeAccessIsRetired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := configSet(io.Discard, path, "edge-access", "account"); err == nil {
		t.Fatal("config set accepted edge-access")
	}
	retired, err := serversetup.Apply(serveFlagSet(), map[string]string{"edge-access": "approved-devices"})
	if err != nil || len(retired) != 1 || retired[0] != "edge-access" {
		t.Fatalf("config with edge-access = %v, %v; want it ignored", retired, err)
	}
	if _, err := serversetup.Apply(serveFlagSet(), map[string]string{"edge-device-approval": "false"}); err == nil {
		t.Error("the replaced edge-device-approval option is still accepted")
	}
}

func TestEdgeTrustNeedsConfirmation(t *testing.T) {
	offered, _, _ := ed25519.GenerateKey(rand.Reader)
	edge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(edgeproto.EdgeInfo{SigninOrigin: "https://auth.example.test", Key: offered,
			Fingerprint: edgeproto.EdgeKeyFingerprint(offered), Version: edgeproto.Version, MinVersion: edgeproto.MinVersion})
	}))
	defer edge.Close()
	dir := t.TempDir()
	old, _, _ := ed25519.GenerateKey(rand.Reader)
	state := edgeagent.OpenState(dir)
	if err := state.Trust(old, nil, time.Time{}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := edgeTrust(&out, strings.NewReader("y\n"), dir, edge.URL); err == nil {
		t.Fatal("trust pinned without a typed yes")
	}
	if pinned, _ := state.PinnedKey(); !pinned.Equal(old) {
		t.Fatal("pin changed without confirmation")
	}
	for _, want := range []string{edgeproto.EdgeKeyFingerprint(old), edgeproto.EdgeKeyFingerprint(offered)} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("trust does not show %s:\n%s", want, out.String())
		}
	}
	if err := edgeTrust(&out, strings.NewReader("yes\n"), dir, edge.URL); err != nil {
		t.Fatal(err)
	}
	if pinned, _ := state.PinnedKey(); !pinned.Equal(offered) {
		t.Fatal("confirmed trust did not pin the offered key")
	}
}

// edge trust asks before it removes the record that the edge holding a key
// proved it holds it, says so whichever key it pins, and edge status shows
// the record.
func TestEdgeTrustRemovesTheKeyProofRecordOnlyAfterYes(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	edge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(edgeproto.EdgeInfo{SigninOrigin: "https://auth.example.test", Key: pub,
			Fingerprint: edgeproto.EdgeKeyFingerprint(pub), Version: edgeproto.Version, MinVersion: edgeproto.MinVersion})
	}))
	defer edge.Close()
	id := strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimPrefix(edgeproto.EdgeKeyFingerprint(pub), "SHA256:"))
	for _, tc := range []struct {
		name, pinned, record, status, prompt string
	}{
		{"pinned key", "same", `{"ready":"2026-11-30T10:00:00Z"}`,
			"key proof   first on 2026-11-30; a connection without it is refused\n",
			"The edge first proved it holds this key on 2026-11-30, and since then the server refuses a connection without the proof."},
		{"pinned key with signed control messages", "same", `{"ready":"2026-11-30T10:00:00Z","frames":"2026-12-04T10:00:00Z"}`,
			"key proof   first on 2026-11-30; control messages signed since 2026-12-04; a connection with unsigned ones is refused\n",
			"It has signed its control messages since 2026-12-04, and since then the server refuses a connection with unsigned ones."},
		{"back to a key with signed control messages", "other", `{"ready":"2026-11-30T10:00:00Z","frames":"2026-12-04T10:00:00Z"}`, "",
			"It has signed its control messages since 2026-12-04, and since then the server refuses a connection with unsigned ones. Pinning the key removes that record"},
		{"unreadable record", "same", `{"ready":`,
			"key proof   unreadable: ",
			"The record of the edge's key proof cannot be read ("},
		{"back to a key with a record", "other", `{"ready":"2026-11-30T10:00:00Z"}`, "",
			"The edge holding this key first proved it holds it on 2026-11-30. Pinning the key removes that record"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if _, err := serverID(dir); err != nil {
				t.Fatal(err)
			}
			state := edgeagent.OpenState(dir)
			pin := pub
			if tc.pinned == "other" {
				pin = other
			}
			if err := state.Trust(pin, nil, time.Time{}, time.Time{}, nil); err != nil {
				t.Fatal(err)
			}
			record := filepath.Join(edgeagent.StateDir(dir), "keys", "sha256-"+id, "signs.json")
			if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(record, []byte(tc.record), 0o600); err != nil {
				t.Fatal(err)
			}
			status := func(want string) {
				t.Helper()
				var out bytes.Buffer
				_ = edgeStatus(&out, dir, edge.URL, serversetup.DefaultConfigPath, false, false, time.Now())
				if !strings.Contains(out.String(), want) {
					t.Errorf("status lacks %q:\n%s", want, out.String())
				}
			}
			if tc.status != "" {
				status(tc.status)
			}

			var out bytes.Buffer
			if err := edgeTrust(&out, strings.NewReader("y\n"), dir, edge.URL); err == nil {
				t.Fatal("trust went ahead without a typed yes")
			}
			if !strings.Contains(out.String(), tc.prompt) {
				t.Errorf("trust does not say %q:\n%s", tc.prompt, out.String())
			}
			if _, err := os.Stat(record); err != nil {
				t.Fatalf("record removed without confirmation: %v", err)
			}
			if err := edgeTrust(&out, strings.NewReader("yes\n"), dir, edge.URL); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(record); !os.IsNotExist(err) {
				t.Fatalf("record after a confirmed trust: %v; want it removed", err)
			}
			if pinned, _ := state.PinnedKey(); !pinned.Equal(pub) {
				t.Fatal("trust did not leave the offered key pinned")
			}
			status("key proof   none recorded; a connection without it is accepted\n")
		})
	}
}

// answerAfter runs meanwhile when edge trust reads the answer, then types
// answer.
type answerAfter struct {
	meanwhile func()
	answer    io.Reader
}

func (a *answerAfter) Read(p []byte) (int, error) {
	if a.meanwhile != nil {
		a.meanwhile()
		a.meanwhile = nil
	}
	return a.answer.Read(p)
}

// A key the running server pins and proves, or a first connection with
// signed control messages it records, while edge trust waits for the yes
// stays as recorded: edge trust changes nothing and asks to run it again.
func TestEdgeTrustRefusesAPinMadeWhileItAsked(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	edge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(edgeproto.EdgeInfo{SigninOrigin: "https://auth.example.test", Key: pub,
			Fingerprint: edgeproto.EdgeKeyFingerprint(pub), Version: edgeproto.Version, MinVersion: edgeproto.MinVersion})
	}))
	defer edge.Close()
	id := strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimPrefix(edgeproto.EdgeKeyFingerprint(pub), "SHA256:"))
	for _, tc := range []struct {
		name, before, meanwhile, shown string
	}{
		{"a pin made", "", `{"ready":"2026-11-30T10:00:00Z"}`, "pinned edge key:  none"},
		{"signed control messages recorded", `{"ready":"2026-11-30T10:00:00Z"}`, `{"ready":"2026-11-30T10:00:00Z","frames":"2026-12-04T10:00:00Z"}`,
			"The edge first proved it holds this key on 2026-11-30, and since then the server refuses a connection without the proof.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			state := edgeagent.OpenState(dir)
			record := filepath.Join(edgeagent.StateDir(dir), "keys", "sha256-"+id, "signs.json")
			write := func(content string) {
				if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(record, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.before != "" {
				if err := state.Trust(pub, nil, time.Time{}, time.Time{}, nil); err != nil {
					t.Fatal(err)
				}
				write(tc.before)
			}
			in := &answerAfter{answer: strings.NewReader("yes\n"), meanwhile: func() {
				if tc.before == "" {
					if err := state.Trust(pub, nil, time.Time{}, time.Time{}, nil); err != nil {
						t.Fatal(err)
					}
				}
				write(tc.meanwhile)
			}}
			var out bytes.Buffer
			err := edgeTrust(&out, in, dir, edge.URL)
			if want := "changed since edge trust showed them; nothing changed, run it again"; err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("trust = %v, want %q", err, want)
			}
			if !strings.Contains(out.String(), tc.shown) {
				t.Errorf("trust did not show %q:\n%s", tc.shown, out.String())
			}
			if got, err := os.ReadFile(record); err != nil || string(got) != tc.meanwhile {
				t.Fatalf("record = %s, %v; want %s kept", got, err, tc.meanwhile)
			}
		})
	}
}

// newDeviceStore returns a store with octo's github identity bound to a
// member, and that member's devices of the given statuses.
func newDeviceStore(t *testing.T, statuses ...domain.DeviceStatus) (*store.DB, []*domain.Device) {
	t.Helper()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	admin := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#e6194b", Role: domain.RoleAdmin}
	if err = db.CreateMember(ctx, admin); err != nil {
		t.Fatal(err)
	}
	inv := &domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator, CreatedBy: admin.ID,
		ExpiresAt: time.Now().Add(time.Hour)}
	if err = db.CreateInvitation(ctx, inv); err != nil {
		t.Fatal(err)
	}
	m, err := db.AcceptInvitation(ctx, inv.ID, &domain.Identity{Provider: "github", Subject: "1001", Login: "octo"},
		&domain.Member{DisplayName: "Octo", Color: "#3cb44b"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var devs []*domain.Device
	for i, status := range statuses {
		dev := &domain.Device{Member: m.ID, Provider: "github", Subject: "1001", Login: "octo", Credential: deviceKey(t),
			Label: fmt.Sprintf("device-%d", i), Status: status}
		if err := db.RegisterDevice(ctx, dev); err != nil {
			t.Fatal(err)
		}
		devs = append(devs, dev)
	}
	return db, devs
}

func deviceKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return edgeproto.DeviceKeyLine(key)
}

// The review lists every device that is not revoked with its member and
// times, revokes only on a typed answer, and lists the credentials that
// reach the server without the edge.
func TestDeviceReview(t *testing.T) {
	db, devs := newDeviceStore(t, domain.DeviceRegistered, domain.DeviceApproved, domain.DeviceRegistered, domain.DeviceRegistered)
	ctx := context.Background()
	if err := db.RevokeDevice(ctx, devs[3].ID, ""); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := deviceReview(ctx, &out, strings.NewReader("maybe\nr\nrevoke\n\n"), db); err != nil {
		t.Fatal(err)
	}
	for i, want := range []domain.DeviceStatus{domain.DeviceRevoked, domain.DeviceRevoked, domain.DeviceRegistered, domain.DeviceRevoked} {
		if got, _ := db.GetDevice(ctx, devs[i].ID); got.Status != want {
			t.Errorf("device %d = %s, want %s", i, got.Status, want)
		}
	}
	for _, want := range []string{`"device-0" of Octo`, "signed in as github octo", "registered, key SHA256:", "approved, key SHA256:",
		"first seen", "last seen never", "revoke or skip? [r/S]", "tailnet login ada@example.com", "of Ada", "admin", "cloudfield member remove"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("review does not say %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "device-3") {
		t.Errorf("review lists a revoked device:\n%s", out.String())
	}
	for _, dev := range devs {
		if dev.ApprovalCode != "" && strings.Contains(out.String(), dev.ApprovalCode) {
			t.Errorf("review shows approval code %s", dev.ApprovalCode)
		}
	}
}

// The subcommands that read their first argument as a subcommand or a
// device code answer --help on stdout with exit 0 instead.
func TestSubcommandHelpExitsZero(t *testing.T) {
	if args := os.Getenv("CLOUDFIELD_SERVER_HELP_ARGS"); args != "" {
		os.Args = append([]string{"cloudfield-server"}, strings.Fields(args)...)
		main()
		return
	}
	for args, want := range map[string]string{
		"--help":               "device   review: list members' edge devices and revoke them",
		"help":                 "usage: cloudfield-server <command>",
		"help edge":            "usage: cloudfield-server edge status",
		"edge --help":          "exits 0\nwhen connected, 3 when not connected yet",
		"device review --help": "usage: cloudfield-server device review",
		"config -h":            "usage: cloudfield-server config show",
		"sysbox --help":        "usage: cloudfield-server sysbox status",
	} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSubcommandHelpExitsZero$")
		cmd.Env = append(os.Environ(), "CLOUDFIELD_SERVER_HELP_ARGS="+args)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil || !strings.Contains(string(out), want) {
			t.Errorf("cloudfield-server %s = %v, stdout %q, stderr %q; want %q", args, err, out, stderr.String(), want)
		}
	}
}

// edge status lists the members without a GitHub account, each with the
// console command that links it one: those who can no longer sign in, and
// apart from them, while tailnet sign-in is on, those who sign in by a
// tailnet login alone. It reads the previous release's schema too.
func TestEdgeStatusListsMembersWithoutSignIn(t *testing.T) {
	t.Setenv("SUDO_USER", "")
	dir := t.TempDir()
	var out bytes.Buffer
	if err := printWithoutSignIn(&out, dir, true); err != nil || out.Len() != 0 {
		t.Fatalf("no store: %q, %v; want nothing", out.String(), err)
	}
	db, err := storetest.Open(server.StorePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ssh.NewPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	kay := &domain.Member{DisplayName: "Kay", PublicKey: string(ssh.MarshalAuthorizedKey(pub)), Role: domain.RoleAdmin}
	tia := &domain.Member{DisplayName: "Tia", TailnetLogin: "tia@example.com", Role: domain.RoleViewer}
	for _, m := range []*domain.Member{kay, tia} {
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(other)
	if err != nil {
		t.Fatal(err)
	}
	if err = storetest.GitHubMember(ctx, db, &domain.Member{DisplayName: "Gil", Role: domain.RoleCollaborator}, signer.PublicKey()); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	previousSchema(t, server.StorePath(dir))
	line := func(m *domain.Member) string {
		return "  " + m.DisplayName + " (" + string(m.ID) + "): cloudfield-server member link " + string(m.ID) + " --github <login>\n"
	}
	locked := "\ncannot sign in, with no GitHub account linked; link each one, which keeps their sessions:\n"
	tailnetOnly := "\nsign in by a tailnet login alone, which a later release stops accepting; link each a GitHub account, " +
		"or they run cloudfield member link --github <login> themselves:\n"
	for tailnet, want := range map[bool]string{true: locked + line(kay) + tailnetOnly + line(tia), false: locked + line(kay) + line(tia)} {
		out.Reset()
		if err := printWithoutSignIn(&out, dir, tailnet); err != nil {
			t.Fatal(err)
		}
		if out.String() != want {
			t.Errorf("tailnet sign-in %v:\n%s\nwant the lines\n%s", tailnet, out.String(), want)
		}
	}
}

// A server with provisioning-file set has no claim codes, so its status
// never sends its operator to edge claim-code, which would send them
// back here: not before it first connects, not while it is disconnected
// after a refused statement, and not once its statement is spent.
func TestEdgeStatusOfAProvisionedServerOffersNoClaimCode(t *testing.T) {
	now := time.Now()
	const statement = "abcdefghijklmnopqrstuvwxyz"
	for _, tt := range []struct {
		name   string
		status *edgeagent.Status
		use    *edgeagent.FirstOwnerUse
		want   string
	}{
		{name: "never connected",
			want: "owner       none; the server takes it from the owner statement in provisioning-file when it connects to the edge\n"},
		{name: "disconnected after a refusal",
			status: &edgeagent.Status{Error: "server stopped", Since: now, FirstOwnerRefusal: "outside its validity window: owner statement " + statement + " expired"},
			want:   "owner       none; the owner statement in provisioning-file was not taken: outside its validity window: owner statement " + statement + " expired\n"},
		{name: "stopped after its first member was made",
			status: &edgeagent.Status{Error: "server stopped", Since: now},
			use:    &edgeagent.FirstOwnerUse{StatementID: statement},
			want:   "owner       none; the server takes it from the owner statement in provisioning-file when it connects to the edge\n"},
		{name: "statement spent",
			status: &edgeagent.Status{Error: "server stopped", Since: now},
			use:    &edgeagent.FirstOwnerUse{StatementID: statement, Taken: true},
			want:   "owner       none; the server took its first owner from owner statement " + statement + ", and a statement is good once\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.status != nil {
				writeJSON(t, filepath.Join(edgeagent.StateDir(dir), "status.json"), tt.status)
			}
			if tt.use != nil {
				writeJSON(t, filepath.Join(edgeagent.StateDir(dir), "first_owner.json"), tt.use)
			}
			var out bytes.Buffer
			if err := edgeStatus(&out, dir, edgeagent.DefaultURL, serversetup.DefaultConfigPath, true, false, now); !errors.Is(err, errNotConnected) {
				t.Fatalf("status = %v, want %v", err, errNotConnected)
			}
			if !strings.Contains(out.String(), tt.want) || strings.Contains(out.String(), "claim-code") {
				t.Errorf("status lacks %q, or offers a claim code:\n%s", tt.want, out.String())
			}
		})
	}
}

// previousSchema leaves the database at path as the previous release had
// it, before members had a color per theme, as a server command finds it
// when the server has yet to restart on this release.
func previousSchema(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite", "file:"+url.PathEscape(path))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close() //nolint:errcheck // test database
	if _, err = raw.Exec(`DELETE FROM schema_migrations WHERE version = (SELECT MAX(version) FROM schema_migrations);
		ALTER TABLE members DROP COLUMN color_dark;
		ALTER TABLE members DROP COLUMN color_chosen`); err != nil {
		t.Fatal(err)
	}
}
