package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/cli"
	edgeclient "github.com/3xDevOps/cloudfield/internal/edge/client"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/testhome"
)

const (
	oldEdge = "https://old.example.test"
	newEdge = "https://new.example.test"
)

func TestRetiringNotice(t *testing.T) {
	var (
		noDate   = cli.SelfCommand() + ": https://old.example.test says it is retiring and that its new address is https://new.example.test.\n"
		withDate = cli.SelfCommand() + ": https://old.example.test says it is retiring on 2027-03-01 and that its new address is https://new.example.test.\n"
		confirm  = "Confirm that address with whoever runs the edge before you sign in there.\n"
		login    = named("Sign in there with: cloudfield login --edge https://new.example.test\n")
		guide    = "Moving links and the sync daemon, and signing out of https://old.example.test: " + movingGuide + "\n"
	)
	at := func(links ...cli.NamedLink) cli.Config { return cli.Config{Links: links} }
	for _, tc := range []struct {
		name     string
		notice   edgeclient.Retiring
		holdings cli.EdgeHoldings
		daemon   string
		read     bool
		want     string
	}{
		{"unknown, no date", edgeclient.Retiring{Replacement: newEdge}, cli.EdgeHoldings{SignedIn: []string{oldEdge}}, "", true,
			noDate + confirm + guide},
		{"unknown, with date", edgeclient.Retiring{Replacement: newEdge, Date: "2027-03-01"}, cli.EdgeHoldings{SignedIn: []string{oldEdge}}, "", true,
			withDate + confirm + guide},
		{"unknown, default link and daemon at the old address", edgeclient.Retiring{Replacement: newEdge},
			cli.EdgeHoldings{SignedIn: []string{oldEdge}, Config: cli.Config{EdgeURL: oldEdge, ServerID: testServerID}}, oldEdge + ":443", true,
			noDate + confirm + "The default link (server " + testServerID + ") still names https://old.example.test.\n" +
				"The sync daemon's unit names https://old.example.test.\n" + guide},
		{"holdings unreadable", edgeclient.Retiring{Replacement: newEdge}, cli.EdgeHoldings{}, "", false,
			noDate + confirm + guide},
		{"token at the new address", edgeclient.Retiring{Replacement: newEdge}, cli.EdgeHoldings{SignedIn: []string{oldEdge, newEdge}}, "", true,
			noDate + guide},
		{"token at another spelling of the new address", edgeclient.Retiring{Replacement: newEdge}, cli.EdgeHoldings{SignedIn: []string{oldEdge, newEdge + ":443"}}, "", true,
			noDate + login + guide},
		{"a named link at the new address, another at the old", edgeclient.Retiring{Replacement: newEdge},
			cli.EdgeHoldings{SignedIn: []string{oldEdge}, Config: at(
				cli.NamedLink{Name: "work box", Addr: "10.0.0.5:2222", EdgeURL: oldEdge + ":443", ServerID: testServerID},
				cli.NamedLink{Name: "other", EdgeURL: newEdge, ServerID: "aaaaaaaaaaaaaaaaaaaaaaaaaa"},
				cli.NamedLink{Name: "ssh only", Addr: "plain:2222"},
			)}, "", true,
			noDate + login + "The link \"work box\" (server " + testServerID + ") still names https://old.example.test.\n" + guide},
		{"the built-in default named by a self-hosted address", edgeclient.Retiring{Replacement: edgeclient.DefaultURL}, cli.EdgeHoldings{SignedIn: []string{oldEdge}}, "", true,
			cli.SelfCommand() + ": https://old.example.test says it is retiring and that its new address is " + edgeclient.DefaultURL + ".\n" + confirm + guide},
		{"daemon unit at another address", edgeclient.Retiring{Replacement: newEdge}, cli.EdgeHoldings{SignedIn: []string{newEdge}}, "https://other.example.test", true,
			noDate + guide},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := retiringNotice(oldEdge, tc.notice, tc.holdings, tc.daemon, tc.read); got != tc.want {
				t.Errorf("notice:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

// A notice whose replacement is the edge itself prints nothing at all,
// not even the line about holdings that cannot be read.
func TestRetiringNoticeForTheSameEdge(t *testing.T) {
	testhome.Isolate(t)
	dir, err := cli.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, edgeclient.TokensFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	printRetiring(&stderr, map[string]edgeclient.Retiring{oldEdge: {Replacement: oldEdge + ":443"}})
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want nothing", stderr.String())
	}
}

// The sign-in command quotes an IPv6 replacement, which a shell would
// glob, and keeps its spelling.
func TestRetiringNoticeQuotesTheReplacement(t *testing.T) {
	const v6 = "https://[2001:db8::1]:8443"
	got := retiringNotice(oldEdge, edgeclient.Retiring{Replacement: v6}, cli.EdgeHoldings{Config: cli.Config{Links: []cli.NamedLink{{Name: "v6", EdgeURL: v6}}}}, "", true)
	if want := named("Sign in there with: cloudfield login --edge 'https://[2001:db8::1]:8443'\n"); !strings.Contains(got, want) {
		t.Fatalf("notice:\n%s\nwant it to contain %q", got, want)
	}
}

// The notice for a hosted address offers sign-in at the built-in edge.
func TestRetiringNoticeFromAHostedAddress(t *testing.T) {
	got := retiringNotice(edgeclient.FormerURL, edgeclient.Retiring{Replacement: edgeclient.DefaultURL}, cli.EdgeHoldings{SignedIn: []string{edgeclient.FormerURL}}, "", true)
	if want := named("Sign in there with: cloudfield login --edge ") + edgeclient.DefaultURL + "\n"; !strings.Contains(got, want) {
		t.Fatalf("notice:\n%s\nwant it to contain %q", got, want)
	}
}

// retiringEdge is an edge that signs devices in, lists no servers and
// revokes tokens, and puts value in Cloudfield-Edge-Retiring on every answer.
func retiringEdge(t *testing.T, value string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var edge *httptest.Server
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set(edgeproto.HeaderVersion, "1")
		if value != "" {
			w.Header().Set(edgeproto.HeaderRetiring, value)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	var key string
	mux.HandleFunc("GET "+edgeproto.PathEdgeInfo, func(w http.ResponseWriter, _ *http.Request) {
		pub := make([]byte, 32)
		reply(w, edgeproto.EdgeInfo{SigninOrigin: edge.URL, Key: pub, Fingerprint: edgeproto.EdgeKeyFingerprint(pub),
			Version: edgeproto.Version, MinVersion: edgeproto.MinVersion})
	})
	mux.HandleFunc("POST "+edgeproto.PathDeviceStart, func(w http.ResponseWriter, r *http.Request) {
		var req edgeproto.DeviceStartRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		key = req.Key
		reply(w, edgeproto.DeviceStartResponse{DeviceCode: "dc", UserCode: "ABCD-EFGH", VerificationURI: edge.URL + "/device", ExpiresIn: 60, Interval: 1})
	})
	mux.HandleFunc("POST "+edgeproto.PathDeviceToken, func(w http.ResponseWriter, _ *http.Request) {
		reply(w, edgeproto.DeviceTokenResponse{Token: edgeproto.NewToken(), Device: edgeproto.Device{ID: "dev-1", Label: "laptop", Key: key},
			Account: edgeproto.AccountInfo{ID: edgeproto.NewAccountID(), Account: edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1", Login: "octo"}}})
	})
	mux.HandleFunc("GET "+edgeproto.PathServers, func(w http.ResponseWriter, _ *http.Request) {
		reply(w, edgeproto.ServersResponse{})
	})
	mux.HandleFunc("GET "+edgeproto.PathConnect, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(edgeproto.HeaderVersion, "1")
		w.Header().Set(edgeproto.HeaderRetiring, value)
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(edgeproto.ErrorBody{Error: "server is blocked"})
	})
	edge = httptest.NewServer(mux)
	t.Cleanup(edge.Close)
	return edge
}

// writeEdgeTokens stores a device token for each relay origin, issued
// at the sign-in origin it maps to.
func writeEdgeTokens(t *testing.T, deviceID string, signin map[string]string) string {
	t.Helper()
	dir, err := cli.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	edges := map[string]any{}
	for relay, origin := range signin {
		edges[relay] = map[string]any{"token": edgeproto.NewToken(), "signin_origin": origin, "device": map[string]any{"id": deviceID, "label": "laptop"}}
	}
	raw, err := json.Marshal(map[string]any{"edges": edges})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, edgeclient.TokensFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// seenAt is the notice this run saw for origin alone, as main prints it.
func seenAt(origin string) map[string]edgeclient.Retiring {
	out := map[string]edgeclient.Retiring{}
	if r, ok := edgeclient.Seen()[origin]; ok {
		out[origin] = r
	}
	return out
}

// A command that talked to a retiring edge leaves stdout as it was and
// prints the notice on stderr; an edge without a notice, or with a value
// that is not a canonical origin and a real date, printable and short,
// prints nothing.
func TestRetiringNoticeAfterACommand(t *testing.T) {
	long := "https://" + strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + "." + strings.Repeat("c", 60) + "." + strings.Repeat("d", 60) + ".example.test"
	for _, tc := range []struct {
		name, value, want string
	}{
		{"no notice", "", ""},
		{"retiring", newEdge, "says it is retiring and that its new address is https://new.example.test.\n" +
			"Confirm that address with whoever runs the edge before you sign in there.\n"},
		{"retiring with a date", newEdge + "; date=2027-03-01", "says it is retiring on 2027-03-01 and that its new address is https://new.example.test.\n"},
		{"not an origin", "new.example.test", ""},
		{"a path", newEdge + "/login?code=1", ""},
		{"a tab", "https://new\t.example.test", ""},
		{"a bidi override", "https://new.example\u202e.test", ""},
		{"very long", long, ""},
		{"a date that is not real", newEdge + "; date=2027-02-30", ""},
		{"a date that is not a date", newEdge + "; date=soon", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testhome.Isolate(t)
			edge := retiringEdge(t, tc.value)
			writeEdgeTokens(t, "dev-1", map[string]string{edge.URL: edge.URL})
			out, err := captureStdout(t, func() error { return dispatch([]string{"servers", "--edge", edge.URL}) })
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(out, "no servers yet on ") || strings.Contains(out, "retiring") {
				t.Fatalf("stdout = %q", out)
			}
			var stderr bytes.Buffer
			printRetiring(&stderr, seenAt(edge.URL))
			if tc.want == "" {
				if stderr.Len() != 0 {
					t.Fatalf("stderr = %q, want nothing", stderr.String())
				}
				return
			}
			if !strings.HasPrefix(stderr.String(), cli.SelfCommand()+": "+edge.URL+" ") || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr.String(), tc.want)
			}
		})
	}
}

// login --json prints its two JSON lines and nothing else on stdout.
func TestRetiringNoticeLeavesJSONAlone(t *testing.T) {
	testhome.Isolate(t)
	edge := retiringEdge(t, newEdge)
	out, err := captureStdout(t, func() error { return dispatch([]string{"login", "--edge", edge.URL, "--label", "laptop", "--json"}) })
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("stdout = %q, want two lines", out)
	}
	for _, line := range lines {
		var v loginLine
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Fatalf("stdout line %q: %v", line, err)
		}
	}
	var stderr bytes.Buffer
	printRetiring(&stderr, seenAt(edge.URL))
	if !strings.Contains(stderr.String(), "its new address is https://new.example.test.") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

// logout at an address that answers it is retired deletes the token and
// says the edge did not confirm it, naming a Devices page only for a
// replacement this machine knows; every other refusal but 401 keeps it.
// The relay and sign-in hosts differ, as on a hosted edge: sign-out goes
// to the sign-in host, and its refusal names that host.
func TestLogoutAtARetiredAddress(t *testing.T) {
	const (
		signedOut = "signed out of RELAY: the device token is revoked at the edge and deleted here; the device key and your links stay\n"
		retired   = `{"error":"retired","retired":{"replacement":"https://new.example.test"}}`
		notified  = "deleted the device token for RELAY here, but the edge did not confirm the sign-out: it answered that this address is retired and that its new address is https://new.example.test.\n"
	)
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		atNew    map[string]string
		deviceID string
		stdout   string
		errMsg   string
	}{
		{"revoked", http.StatusNoContent, "", nil, "dev-1", signedOut, ""},
		{"already refused", http.StatusUnauthorized, `{"error":"token revoked"}`, nil, "dev-1", signedOut, ""},
		{"retired, replacement unknown", http.StatusGone, retired, nil, "dev-1",
			notified + "Device dev-1 may still be signed in; ask whoever runs the edge for the address of its Devices page and revoke it there.\n", ""},
		{"retired, signed in at the replacement", http.StatusGone, retired, map[string]string{newEdge: "https://auth.new.example.test"}, "dev-1",
			notified + "Device dev-1 may still be signed in; revoke it on https://auth.new.example.test/devices.\n" +
				named("still signed in to new.example.test; sign out there with: cloudfield logout --edge https://new.example.test\n"), ""},
		{"retired, signed in at two spellings of the replacement", http.StatusGone, retired,
			map[string]string{newEdge + ":443": "https://other.new.example.test", newEdge: "https://auth.new.example.test"}, "dev-1",
			notified + "Device dev-1 may still be signed in; revoke it on https://auth.new.example.test/devices.\n" +
				named("still signed in to new.example.test; sign out there with: cloudfield logout --edge https://new.example.test\n") +
				named("still signed in to new.example.test:443; sign out there with: cloudfield logout --edge https://new.example.test:443\n"), ""},
		{"retired, a malformed record at the other spelling", http.StatusGone, retired,
			map[string]string{newEdge + ":443": "not an origin", newEdge: "https://auth.new.example.test"}, "dev-1",
			notified + "Device dev-1 may still be signed in; revoke it on https://auth.new.example.test/devices.\n" +
				named("still signed in to new.example.test; sign out there with: cloudfield logout --edge https://new.example.test\n") +
				named("still signed in to new.example.test:443; sign out there with: cloudfield logout --edge https://new.example.test:443\n"), ""},
		{"retired, signed in at the replacement's other spelling", http.StatusGone, retired,
			map[string]string{newEdge + ":443": "https://other.new.example.test"}, "dev-1",
			notified + "Device dev-1 may still be signed in; revoke it on https://other.new.example.test/devices.\n" +
				named("still signed in to new.example.test:443; sign out there with: cloudfield logout --edge https://new.example.test:443\n"), ""},
		{"retired, a device id an older release stored", http.StatusGone, retired, nil, "dev-1\u202e\x1b[2J",
			notified + "Device dev-1??[2J may still be signed in; ask whoever runs the edge for the address of its Devices page and revoke it there.\n", ""},
		{"gone without retired", http.StatusGone, `{"error":"gone"}`, nil, "dev-1", "", "sign out: SIGNIN refused: gone (HTTP 410); the token is still valid and kept in "},
		{"forbidden", http.StatusForbidden, `{"error":"no"}`, nil, "dev-1", "", "sign out: SIGNIN refused: no (HTTP 403); the token is still valid and kept in "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testhome.Isolate(t)
			signin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(edgeproto.HeaderVersion, "1")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(signin.Close)
			relay := httptest.NewServer(http.NotFoundHandler())
			t.Cleanup(relay.Close)
			tokens := map[string]string{relay.URL: signin.URL}
			maps.Copy(tokens, tc.atNew)
			dir := writeEdgeTokens(t, tc.deviceID, tokens)
			hosts := strings.NewReplacer("RELAY", strings.TrimPrefix(relay.URL, "http://"), "SIGNIN", strings.TrimPrefix(signin.URL, "http://"))
			out, err := captureStdout(t, func() error { return dispatch([]string{"logout", "--edge", relay.URL}) })
			signedIn, readErr := edgeclient.SignedIn(dir)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if kept := slices.Contains(signedIn, relay.URL); kept != (tc.errMsg != "") {
				t.Fatalf("token at the retired address kept = %v, want %v", kept, !kept)
			}
			if tc.errMsg != "" {
				if err == nil || !strings.Contains(err.Error(), hosts.Replace(tc.errMsg)) {
					t.Fatalf("error = %v, want %q", err, hosts.Replace(tc.errMsg))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if want := hosts.Replace(tc.stdout); out != want {
				t.Fatalf("stdout:\n%s\nwant:\n%s", out, want)
			}
		})
	}
}

// edge-ssh, which git runs, ends with the remote side's status: the notice
// its edge answer carried is still printed once, after its own error, and
// the status is kept.
func TestEdgeSSHPrintsTheNoticeOnce(t *testing.T) {
	if os.Getenv("CLOUDFIELD_EDGE_SSH_NOTICE_HELPER") == "1" {
		os.Args = []string{os.Args[0], "edge-ssh", "cloudfield@" + cli.EdgeHost(testServerID), "git-upload-pack '/ws.git'"}
		main()
		return
	}
	testhome.Isolate(t)
	edge := retiringEdge(t, newEdge)
	if _, err := captureStdout(t, func() error { return dispatch([]string{"login", "--edge", edge.URL, "--label", "laptop", "--json"}) }); err != nil {
		t.Fatal(err)
	}
	if err := cli.Save(cli.Config{EdgeURL: edge.URL, ServerID: testServerID, User: "cloudfield", Repo: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), "CLOUDFIELD_EDGE_SSH_NOTICE_HELPER=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 255 {
		t.Fatalf("edge-ssh = %v, want exit status 255; stderr: %s", err, stderr.String())
	}
	out := stderr.String()
	if strings.Count(out, "says it is retiring") != 1 || strings.Count(out, named("cloudfield edge-ssh: ")) != 1 || strings.Contains(out, cli.SelfCommand()+": exit status") ||
		strings.Index(out, named("cloudfield edge-ssh: ")) > strings.Index(out, "says it is retiring") {
		t.Fatalf("stderr = %q, want the refusal, then the notice once", out)
	}
}

// A saved-link config that cannot be read does not hide the Devices page
// of a readable record for exactly the replacement.
func TestDevicesPageWithAnUnreadableConfig(t *testing.T) {
	testhome.Isolate(t)
	dir := writeEdgeTokens(t, "dev-1", map[string]string{newEdge: "https://auth.new.example.test"})
	path, err := cli.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := devicesPage(dir, oldEdge, newEdge), "revoke it on https://auth.new.example.test/devices"; got != want {
		t.Fatalf("devicesPage = %q, want %q", got, want)
	}
	if got := devicesPage(dir, oldEdge, "https://other.example.test"); !strings.HasPrefix(got, "ask whoever runs the edge") {
		t.Fatalf("devicesPage for an address no record names = %q", got)
	}
}
