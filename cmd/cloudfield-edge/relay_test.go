package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/envname"
)

const devRegionalOrigin = "http://127.0.0.1:8080"

// relayCommand is cloudfield-edge relay in development mode, taking the passes
// of the edge key pub.
func relayCommand(dataDir, emptyDir string, pub ed25519.PublicKey) *exec.Cmd {
	return edgeCommand(emptyDir, []string{
		"CLOUDFIELD_EDGE_DATA=" + dataDir,
		"CLOUDFIELD_EDGE_DEV_LISTEN=127.0.0.1:0",
		"CLOUDFIELD_EDGE_METRICS_LISTEN=127.0.0.1:0",
		"CLOUDFIELD_EDGE_REGIONAL_ORIGIN=" + devRegionalOrigin,
		"CLOUDFIELD_EDGE_PUBLIC_KEY=" + base64.StdEncoding.EncodeToString(pub),
	}, "relay")
}

// TestRelayPairsTwoSockets runs cloudfield-edge relay as a container runtime
// does, with an empty working directory, HOME and TMPDIR it must not write
// to, finds healthcheck --ready passing and relays list refusing on its
// host, and pairs the two sides of a connection through it, each with a
// pass the edge's key signed.
func TestRelayPairsTwoSockets(t *testing.T) {
	empty, data := t.TempDir(), filepath.Join(t.TempDir(), "data")
	if err := os.Chmod(empty, 0o555); err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pub := key.Public().(ed25519.PublicKey)
	p := startEdgeCommand(t, relayCommand(data, empty, pub))
	if want := "regional=" + devRegionalOrigin + " edge_key=" + edgeproto.EdgeKeyFingerprint(pub); !strings.Contains(p.stderr.String(), want) {
		t.Errorf("the log does not name the relay and the edge key, %s:\n%s", want, p.stderr.String())
	}
	if out, herr := edgeCommand(empty, []string{"CLOUDFIELD_EDGE_METRICS_LISTEN=" + p.metrics}, "healthcheck", "--ready").CombinedOutput(); herr != nil {
		t.Fatalf("healthcheck --ready of a running relay: %v\n%s", herr, out)
	}
	if out, lerr := edgeCommand(empty, []string{"CLOUDFIELD_EDGE_METRICS_LISTEN=" + p.metrics}, "relays", "list").CombinedOutput(); lerr == nil ||
		!strings.Contains(string(out), p.metrics+" is the metrics listener of a regional relay; run cloudfield-edge relays list on the edge's host") {
		t.Errorf("relays list on a relay's host: %v\n%s", lerr, out)
	}

	conn := edgeproto.NewConnID()
	dial := func(side string) io.ReadWriteCloser {
		now := time.Now()
		pass, serr := edgeproto.SignRegionalPass(key, edgeproto.RegionalPass{Relay: devRegionalOrigin, ConnID: conn, Side: side,
			IssuedAt: now, ExpiresAt: now.Add(edgeproto.GrantTTL)})
		if serr != nil {
			t.Fatal(serr)
		}
		ws, _, derr := websocket.Dial(t.Context(), "ws://"+p.listen+edgeproto.RegionalConnPath(conn),
			&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + pass}}})
		if derr != nil {
			t.Fatalf("%s side: %v", side, derr)
		}
		return websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	}
	server := dial(edgeproto.SideServer)
	client := dial(edgeproto.SideClient)
	for _, dir := range []struct {
		from, to io.ReadWriter
		msg      string
	}{{client, server, "SSH-2.0-client\r\n"}, {server, client, "SSH-2.0-server\r\n"}} {
		if _, err = dir.from.Write([]byte(dir.msg)); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(dir.msg))
		if _, err = io.ReadFull(dir.to, got); err != nil || string(got) != dir.msg {
			t.Fatalf("read %q, %v, want %q", got, err, dir.msg)
		}
	}
	resp, err := http.Get("http://" + p.metrics + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	metrics, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(metrics), "\ncloudfield_edge_splices 1\n") || !strings.Contains(string(metrics), "\ncloudfield_edge_draining 0\n") {
		t.Errorf("/metrics of a relay with one connection:\n%s", metrics)
	}
	_ = client.Close()
	if _, err = server.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("server side read %v after the client side closed, want EOF", err)
	}
	p.stop(t)
	if entries, err := os.ReadDir(empty); err != nil || len(entries) != 0 {
		t.Errorf("the relay wrote outside its data directory: %v %v", entries, err)
	}
}

// testEdgeKey is the public key of a new edge key, in base64.
func testEdgeKey(t *testing.T) string {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pub)
}

func fingerprintOf(t *testing.T, key string) string {
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		t.Fatal(err)
	}
	return edgeproto.EdgeKeyFingerprint(raw)
}

func TestRelayOptions(t *testing.T) {
	public := map[string]string{"CLOUDFIELD_EDGE_REGIONAL_ORIGIN": "https://Relay.example.test:443", "CLOUDFIELD_EDGE_PUBLIC_KEY": testEdgeKey(t)}
	o, err := parseRelayOptions(nil, envOf(public))
	if err != nil {
		t.Fatal(err)
	}
	if o.origin != "https://relay.example.test" || o.listen != ":443" || len(o.edgeKeys) != 1 || len(o.edgeKeys[0]) != ed25519.PublicKeySize {
		t.Fatalf("parsed %+v", o)
	}
	with := func(name, value string) map[string]string {
		env := maps.Clone(public)
		env[name] = value
		return env
	}
	k1, k2 := testEdgeKey(t), testEdgeKey(t)
	o, err = parseRelayOptions([]string{"--public-key", k2 + "," + k1}, envOf(public))
	if err != nil {
		t.Fatal(err)
	}
	if len(o.edgeKeys) != 2 || base64.StdEncoding.EncodeToString(o.edgeKeys[0]) != k2 || base64.StdEncoding.EncodeToString(o.edgeKeys[1]) != k1 {
		t.Fatalf("parsed two keys as %v", o.edgeKeys)
	}
	if o, err = parseRelayOptions(nil, envOf(with("CLOUDFIELD_EDGE_PUBLIC_KEY", k1+","+k2))); err != nil || len(o.edgeKeys) != 2 {
		t.Fatalf("two keys in CLOUDFIELD_EDGE_PUBLIC_KEY: %v, %v", o.edgeKeys, err)
	}
	// One key takes the line breaks base64 decoding skips, as before two keys.
	for _, spelling := range []string{k1 + "\n", k1 + "\r\n", "\n" + k1, k1[:20] + "\n" + k1[20:]} {
		if o, err = parseRelayOptions(nil, envOf(with("CLOUDFIELD_EDGE_PUBLIC_KEY", spelling))); err != nil ||
			len(o.edgeKeys) != 1 || base64.StdEncoding.EncodeToString(o.edgeKeys[0]) != k1 {
			t.Errorf("one key written %q: %v, %v", spelling, o.edgeKeys, err)
		}
	}
	// Points of order 1 and 4: passes forged without any key verify under
	// them.
	identity := base64.StdEncoding.EncodeToString(append([]byte{1}, make([]byte, ed25519.PublicKeySize-1)...))
	zero := base64.StdEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize))
	// k1 with an unused bit of its last character set: the same 32 bytes.
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	k1Again := k1[:42] + string(alphabet[strings.IndexByte(alphabet, k1[42])^1]) + "="
	three := k1 + "," + k2 + "," + testEdgeKey(t)
	for _, tt := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"no origin", with("CLOUDFIELD_EDGE_REGIONAL_ORIGIN", ""), `--regional-origin must be https://host[:port], not ""; set it or CLOUDFIELD_EDGE_REGIONAL_ORIGIN`},
		{"plain http without --dev-listen", with("CLOUDFIELD_EDGE_REGIONAL_ORIGIN", devRegionalOrigin), "--regional-origin must be https://host[:port]"},
		{"https with --dev-listen", with("CLOUDFIELD_EDGE_DEV_LISTEN", "127.0.0.1:8080"), "--dev-listen serves plain HTTP, so --regional-origin must be http://"},
		{"no key", with("CLOUDFIELD_EDGE_PUBLIC_KEY", ""), `--public-key "" is not an Ed25519 public key in base64`},
		{"short key", with("CLOUDFIELD_EDGE_PUBLIC_KEY", "AAAA"), `--public-key "AAAA" is not an Ed25519 public key in base64`},
		{"the identity as key", with("CLOUDFIELD_EDGE_PUBLIC_KEY", identity), `--public-key "` + identity + `" is not an Ed25519 public key in base64`},
		{"a key of order 4", with("CLOUDFIELD_EDGE_PUBLIC_KEY", zero), `--public-key "` + zero + `" is not an Ed25519 public key in base64`},
		{"a key of order 4 second", with("CLOUDFIELD_EDGE_PUBLIC_KEY", k1+","+zero), `--public-key "` + zero + `" is not an Ed25519 public key in base64`},
		{"an empty second key", with("CLOUDFIELD_EDGE_PUBLIC_KEY", k1+","), `--public-key "" is not an Ed25519 public key in base64`},
		{"a space after the comma", with("CLOUDFIELD_EDGE_PUBLIC_KEY", k1+", "+k2), `--public-key " ` + k2 + `" is not an Ed25519 public key in base64`},
		{"a line feed after the comma", with("CLOUDFIELD_EDGE_PUBLIC_KEY", k1+",\n"+k2), `--public-key "` + k1 + `,\n` + k2 + `" holds a line break`},
		{"a carriage return after the comma", with("CLOUDFIELD_EDGE_PUBLIC_KEY", k1+",\r\n"+k2), `--public-key "` + k1 + `,\r\n` + k2 + `" holds a line break`},
		{"a line break inside the second key", with("CLOUDFIELD_EDGE_PUBLIC_KEY", k1+","+k2[:20]+"\n"+k2[20:]), `holds a line break`},
		{"three keys", with("CLOUDFIELD_EDGE_PUBLIC_KEY", three), "--public-key holds 3 keys; set it or CLOUDFIELD_EDGE_PUBLIC_KEY to one key, or two separated by a comma"},
		{"one key twice", with("CLOUDFIELD_EDGE_PUBLIC_KEY", k1+","+k1), "--public-key names the key " + fingerprintOf(t, k1) + " twice; set it or CLOUDFIELD_EDGE_PUBLIC_KEY to one key, or two different keys"},
		{"one key twice, written two ways", with("CLOUDFIELD_EDGE_PUBLIC_KEY", k1+","+k1Again), "--public-key names the key " + fingerprintOf(t, k1) + " twice"},
	} {
		if _, err := parseRelayOptions(nil, envOf(tt.env)); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", tt.name, err, tt.want)
		}
	}
	for _, refused := range refusedSettings {
		for _, old := range refused.names {
			for _, name := range []string{old, envname.New(old)} {
				want := name + " is set: " + refused.why + "; remove it from this host's environment"
				if _, err := parseRelayOptions(nil, envOf(with(name, "copied-from-the-edge"))); err == nil || err.Error() != want {
					t.Errorf("%s set: %v, want %q", name, err, want)
				}
			}
		}
	}
}

// TestRelayRefusesTheEdgesData refuses a data directory holding the edge's
// database or signing key before it binds anything, and before it checks
// the directory's mode and owners.
func TestRelayRefusesTheEdgesData(t *testing.T) {
	key := testEdgeKey(t)
	for _, name := range []string{"edge.db", keyFile} {
		data := filepath.Join(t.TempDir(), "data")
		if err := os.Mkdir(data, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(data, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(data, 0o755); err != nil {
			t.Fatal(err)
		}
		err := relayCmd([]string{"--data", data, "--dev-listen", "127.0.0.1:0", "--metrics-listen", "127.0.0.1:0",
			"--regional-origin", devRegionalOrigin, "--public-key", key})
		if want := "data directory " + data + " holds " + name + ", a file of the edge's sign-in service"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s in the data directory: %v, want %q", name, err, want)
		}
	}
}
