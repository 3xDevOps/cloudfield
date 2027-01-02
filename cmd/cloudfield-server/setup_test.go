package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/reachability"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/sysbox"
)

// answers builds the stdin an operator would type: one line per prompt, in
// the order askServerOptions asks them, ending with the write confirmation.
// Without Tailscale there are no tailnet questions.
func answers(lines ...string) *strings.Reader {
	return strings.NewReader(strings.Join(lines, "\n") + "\n")
}

func TestAskServerOptionsEmptyAnswersTakeDefaults(t *testing.T) {
	var out bytes.Buffer
	dataDir := t.TempDir()
	in := answers("", dataDir, "yes")
	values, err := askServerOptions(newPrompter(&out, in), filepath.Join(t.TempDir(), "absent.conf"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if values["addr"] != ":2222" || values["data-dir"] != dataDir || !strings.Contains(out.String(), "Data directory [/var/lib/cloudfield]: ") {
		t.Errorf("values = %v, want the service default for addr and data-dir offered:\n%s", values, out.String())
	}
}

func TestAskServerOptionsUsesTypedAnswers(t *testing.T) {
	var out bytes.Buffer
	dataDir, _ := tailnetMemberDir(t)
	in := answers(":2300", dataDir, "no", "yes")
	values, err := askServerOptions(newPrompter(&out, in), filepath.Join(t.TempDir(), "absent.conf"), fakeTailscaled(t, true, startable))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"addr":            ":2300",
		"data-dir":        dataDir,
		"tailnet-sign-in": "false",
		"edge-url":        edgeagent.DefaultURL,
	}
	for k, v := range want {
		if values[k] != v {
			t.Errorf("%s = %q, want %q", k, values[k], v)
		}
	}
}

func TestAskServerOptionsSeedsDefaultsFromExistingConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	dataDir := t.TempDir()
	if err := serversetup.WriteConfig(path, map[string]string{"addr": ":2300", "data-dir": dataDir}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	values, err := askServerOptions(newPrompter(&out, answers("", "", "yes")), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if values["addr"] != ":2300" || values["data-dir"] != dataDir {
		t.Errorf("values = %v, want the existing config as the defaults", values)
	}
}

func TestAskServerOptionsRejectsBadValueAndReasks(t *testing.T) {
	var out bytes.Buffer
	dataDir, _ := tailnetMemberDir(t)
	in := answers("", dataDir, "not-a-bool", "false", "yes")
	values, err := askServerOptions(newPrompter(&out, in), filepath.Join(t.TempDir(), "absent.conf"), fakeTailscaled(t, true, startable))
	if err != nil {
		t.Fatal(err)
	}
	if values["tailnet-sign-in"] != "false" {
		t.Errorf("tailnet-sign-in = %q, want the retyped false", values["tailnet-sign-in"])
	}
	if !strings.Contains(out.String(), "answer yes or no; try again") {
		t.Errorf("a rejected answer must be re-asked:\n%s", out.String())
	}
}

func TestAskServerOptionsDeclinedWritesNothing(t *testing.T) {
	var out bytes.Buffer
	values, err := askServerOptions(newPrompter(&out, answers("", t.TempDir(), "no")), filepath.Join(t.TempDir(), "absent.conf"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if values != nil {
		t.Errorf("values = %v, want nil when the operator declines", values)
	}
}

// fakeTailscaled answers the LocalAPI status request the way tailscaled
// does for a node at addrs on the tailnet alice@example.com, reporting a
// certificate name when certs is set, as a tailnet with HTTPS certificates
// enabled does.
func fakeTailscaled(t *testing.T, certs bool, addrs ...string) *reachability.Tailscale {
	t.Helper()
	certDomains := "null"
	if certs {
		certDomains = `["box.tail1234.ts.net"]`
	}
	ips, err := json.Marshal(addrs)
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(t.TempDir(), "ts.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/localapi/v0/status" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, `{"Self":{"DNSName":"box.tail1234.ts.net.","TailscaleIPs":%s},"CertDomains":%s,`+
			`"MagicDNSSuffix":"tail1234.ts.net","CurrentTailnet":{"Name":"alice@example.com"}}`, ips, certDomains)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return reachability.NewTailscale(sock)
}

// startable is a tailnet address that binds port 443 as root and refuses
// it only with EACCES otherwise, so the dashboard can start there either way.
const startable = "127.0.0.1"

// tailnetMemberDir is the data dir of a server with a member who signs in
// by the tailnet login tia@example.com, from before GitHub sign-in.
func tailnetMemberDir(t *testing.T) (string, *domain.Member) {
	t.Helper()
	dataDir := t.TempDir()
	db, err := storetest.Open(server.StorePath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	tia := &domain.Member{DisplayName: "Tia", TailnetLogin: "tia@example.com", Role: domain.RoleSuperAdmin}
	if err = db.CreateMember(context.Background(), tia); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	return dataDir, tia
}

// olderDatabaseDir is the data dir of a server whose database is at schema
// version 62, as releases before 2026-10-14 left it: its members table has
// every column ListMembers reads but merged_into, which v63 added.
func olderDatabaseDir(t *testing.T) string {
	t.Helper()
	dataDir := t.TempDir()
	raw, err := sql.Open("sqlite", "file:"+url.PathEscape(server.StorePath(dataDir)))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close() //nolint:errcheck // test database
	if _, err = raw.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL);
		WITH RECURSIVE v(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM v WHERE n < 62)
			INSERT INTO schema_migrations SELECT n, 0 FROM v;
		CREATE TABLE members (id TEXT PRIMARY KEY, display_name TEXT, public_key TEXT, tailnet_login TEXT, pending INTEGER,
			color TEXT, role TEXT, created_at INTEGER, image TEXT, git_name TEXT, git_email TEXT);
		INSERT INTO members VALUES ('m1', 'Tia', '', 'tia@example.com', 0, '#e6194b', 'super_admin', 1, '', '', '')`); err != nil {
		t.Fatal(err)
	}
	return dataDir
}

// A database too old for the member list query, until the server migrates
// it on its next start, does not stop setup or install: they say so in one
// line, keep tailnet-sign-in as configured, asking where tailscaled runs,
// and issue no claim code, which a server with members would refuse, but
// say to claim it for an admin after the restart.
func TestSetupGoesOnWhenAnOlderDatabaseCannotListMembers(t *testing.T) {
	t.Setenv("SUDO_USER", "")
	dataDir := olderDatabaseDir(t)
	const said = "the member list could not be read from this older database (schema version 62, this release's is "
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := serversetup.WriteConfig(path, map[string]string{"tailnet-sign-in": "true"}); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		tailscaled *reachability.Tailscale
		input      []string
	}{
		"without Tailscale": {nil, []string{"", dataDir, "yes"}},
		"on a tailnet":      {fakeTailscaled(t, true, startable), []string{"", dataDir, "", "", "yes"}},
	} {
		var out bytes.Buffer
		values, err := askServerOptions(newPrompter(&out, answers(tc.input...)), path, tc.tailscaled)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		asked := strings.Contains(out.String(), "Keep signing in members by their Tailscale login")
		// printNextSteps, which setup runs last, says it.
		if values["tailnet-sign-in"] != "true" || asked != (tc.tailscaled != nil) || strings.Contains(out.String(), said) {
			t.Errorf("%s: tailnet-sign-in = %q, asked %v:\n%s", name, values["tailnet-sign-in"], asked, out.String())
		}
	}
	var out bytes.Buffer
	if err := printNextSteps(&out, path, optionsOf(t, map[string]string{"data-dir": dataDir, "edge-url": edgeagent.DefaultURL}), true, true); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), said) != 1 || !strings.Contains(out.String(), "no such column: merged_into") ||
		!strings.Contains(out.String(), "Once the server has restarted, claim it for one of its admins; cloudfield member list gives their ids:\n"+
			"       cloudfield-server edge claim-code"+configFlag(path)+" --admin <member-id>\n") ||
		strings.Contains(out.String(), "The first GitHub account") {
		t.Errorf("next steps:\n%s", out.String())
	}
	if _, issued, err := edgeagent.OpenState(dataDir).ClaimCode(); err != nil || issued {
		t.Errorf("a claim code was issued (%v, %v)", issued, err)
	}
}

// Without Tailscale nothing asks about the tailnet. A server whose members
// sign in by a tailnet login keeps the config's tailnet-sign-in, and any
// other gets it off.
func TestAskServerOptionsAsksNoTailnetQuestionsWithoutTailscale(t *testing.T) {
	for name, tc := range map[string]struct {
		tailnetMembers bool
		config         map[string]string
		want           string
	}{
		"fresh server":                {false, map[string]string{"tailnet-sign-in": "true"}, "false"},
		"server with a tailnet login": {true, map[string]string{"tailnet-sign-in": "true"}, "true"},
	} {
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			if tc.tailnetMembers {
				dataDir, _ = tailnetMemberDir(t)
			}
			path := filepath.Join(t.TempDir(), "server.conf")
			if err := serversetup.WriteConfig(path, tc.config); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			values, err := askServerOptions(newPrompter(&out, answers("", dataDir, "yes")), path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if values["tailnet-sign-in"] != tc.want {
				t.Errorf("tailnet-sign-in = %q, want %q", values["tailnet-sign-in"], tc.want)
			}
			if strings.Contains(out.String(), "Tailscale login") {
				t.Errorf("asked about the tailnet without Tailscale:\n%s", out.String())
			}
		})
	}
}

// Input that ends at a prompt writes nothing, even where every question
// left has a default: Ctrl-D is not consent.
func TestAskServerOptionsStopsWhenInputEnds(t *testing.T) {
	for name, input := range map[string]string{"at the first prompt": "", "mid-way": "\n\n", "after an answer with no newline": "\n" + t.TempDir()} {
		path := filepath.Join(t.TempDir(), "server.conf")
		if err := serversetup.WriteConfig(path, map[string]string{"data-dir": t.TempDir()}); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		values, err := askServerOptions(newPrompter(&out, strings.NewReader(input)), path, fakeTailscaled(t, true, startable))
		if !errors.Is(err, errInputEnded) || values != nil {
			t.Errorf("%s: values %v, err %v; want nothing and errInputEnded", name, values, err)
		}
	}
}

// A server where no member signs in by a tailnet login has none to keep: on
// a tailnet too, setup asks nothing about it, writes tailnet-sign-in off and
// leaves the dashboard, which knows people only by that login, off.
func TestAskServerOptionsTurnsTailnetSignInOffWithoutTailnetLogins(t *testing.T) {
	for name, config := range map[string]map[string]string{
		"fresh server": nil,
		"re-run":       {"tailnet-sign-in": "true", "web-port": "443"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "server.conf")
			if config != nil {
				if err := serversetup.WriteConfig(path, config); err != nil {
					t.Fatal(err)
				}
			}
			dataDir := t.TempDir()
			var out bytes.Buffer
			values, err := askServerOptions(newPrompter(&out, answers("", dataDir, "yes")), path, fakeTailscaled(t, true, startable))
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"addr": ":2222", "data-dir": dataDir, "tailnet-sign-in": "false", "edge-url": edgeagent.DefaultURL, "session-runtime": "vm"}
			if !maps.Equal(values, want) {
				t.Errorf("values = %v, want %v", values, want)
			}
			for _, asked := range []string{"Tailscale login", "Dashboard HTTPS port"} {
				if strings.Contains(out.String(), asked) {
					t.Errorf("asked %q:\n%s", asked, out.String())
				}
			}
		})
	}
}

// On a host where tailscaled runs, a server whose members sign in by a
// tailnet login asks only whether they keep doing so, yes on Enter, and on
// a yes the dashboard's port. Whatever the answer, and when it cannot read
// the tailnet, the edge is on: people sign in with GitHub through it.
func TestAskServerOptionsOnATailnet(t *testing.T) {
	named := func(t *testing.T) *reachability.Tailscale { return fakeTailscaled(t, true, startable) }
	for name, tc := range map[string]struct {
		tailscaled func(*testing.T) *reachability.Tailscale
		input      []string
		values     map[string]string
		say        []string
	}{
		"named tailnet, Enter": {named, []string{"", "", "", "", "yes"},
			map[string]string{"tailnet-sign-in": "true", "web-port": "443"},
			[]string{"\nThis host is on the tailnet alice@example.com.\nMembers signed in with GitHub whose computer is on this tailnet connect to this\n" +
				"server directly, by their device key, whatever you answer here.\nSome members joined by Tailscale login, before people signed in with GitHub.\n" +
				"Yes: they keep signing in by it. No: Tailscale logins sign nobody in.\n",
				"Keep signing in members by their Tailscale login (yes/no) [yes]: ", "https://box.tail1234.ts.net/ to the phones and\nbrowsers of those members"},
		},
		"named tailnet, no": {named, []string{"", "", "no", "yes"},
			map[string]string{"tailnet-sign-in": "false"}, nil,
		},
		"unreadable tailnet": {
			func(t *testing.T) *reachability.Tailscale {
				return reachability.NewTailscale(filepath.Join(t.TempDir(), "absent.sock"))
			},
			[]string{"", "", "", "", "yes"}, map[string]string{"tailnet-sign-in": "true", "web-port": "0"},
			[]string{"\ntailscaled is installed, but setup cannot read which tailnet it is on: status: ",
				"connect: no such file or directory\n", "https://<this host's MagicDNS name>/"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dataDir, _ := tailnetMemberDir(t)
			tc.input[1] = dataDir
			var out bytes.Buffer
			values, err := askServerOptions(newPrompter(&out, answers(tc.input...)), filepath.Join(t.TempDir(), "absent.conf"), tc.tailscaled(t))
			if err != nil {
				t.Fatal(err)
			}
			tc.values["addr"], tc.values["data-dir"], tc.values["edge-url"], tc.values["session-runtime"] = ":2222", dataDir, edgeagent.DefaultURL, "vm"
			if !maps.Equal(values, tc.values) {
				t.Errorf("values = %v, want %v", values, tc.values)
			}
			for _, say := range append(tc.say, "Setup turns it on.", "client IP addresses", `cloudfield-server config set edge-url ""`) {
				if !strings.Contains(out.String(), say) {
					t.Errorf("setup does not say %q:\n%s", say, out.String())
				}
			}
			for _, asked := range []string{"join without an admin", "Turn on the edge too", "Use Tailscale to reach"} {
				if strings.Contains(out.String(), asked) {
					t.Errorf("asked %q:\n%s", asked, out.String())
				}
			}
			if _, ok := values["web-port"]; !ok && strings.Contains(out.String(), "Dashboard HTTPS port") {
				t.Errorf("asked for the dashboard's port after a no:\n%s", out.String())
			}
		})
	}
}

// The tailnet question defaults to the config's tailnet-sign-in, and to
// yes, keeping it on, where it has none.
func TestAskServerOptionsDefaultsTheTailnetQuestionToTheConfig(t *testing.T) {
	for name, tc := range map[string]struct {
		config map[string]string
		want   string
	}{
		"no config":                         {nil, "yes"},
		"tailnet sign-in off":               {map[string]string{"tailnet-sign-in": "false"}, "no"},
		"retired key requirement, as 1":     {map[string]string{"tailnet-require-key": "1"}, "no"},
		"key required, the edge off":        {map[string]string{"tailnet-require-key": "true", "edge-url": ""}, "no"},
		"tailnet sign-in on":                {map[string]string{"tailnet-sign-in": "true", "edge-url": ""}, "yes"},
		"written by install, no edge-url":   {map[string]string{"addr": ":2222", "data-dir": "/var/lib/cloudfield"}, "yes"},
		"retired auto-join from an upgrade": {map[string]string{"tailnet-auto-join": "true", "edge-url": edgeagent.DefaultURL}, "yes"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "server.conf")
			if tc.config != nil {
				if err := serversetup.WriteConfig(path, tc.config); err != nil {
					t.Fatal(err)
				}
			}
			dataDir, _ := tailnetMemberDir(t)
			var out bytes.Buffer
			_, _ = askServerOptions(newPrompter(&out, answers("", dataDir, "")), path, fakeTailscaled(t, true, startable))
			if want := "Keep signing in members by their Tailscale login (yes/no) [" + tc.want + "]: "; !strings.Contains(out.String(), want) {
				t.Errorf("setup does not ask %q:\n%s", want, out.String())
			}
		})
	}
}

// Pressing Enter through a re-run writes the config the first run wrote,
// whichever way the tailnet question was answered.
func TestAskServerOptionsRerunKeepsTheTailnetAnswer(t *testing.T) {
	for name, tc := range map[string]struct{ first, rerun []string }{
		"no":  {[]string{"", "", "no", "yes"}, []string{"", "", "", "yes"}},
		"yes": {[]string{"", "", "yes", "", "yes"}, []string{"", "", "", "", "yes"}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.first[1], _ = tailnetMemberDir(t)
			path := filepath.Join(t.TempDir(), "server.conf")
			first, err := askServerOptions(newPrompter(io.Discard, answers(tc.first...)), path, fakeTailscaled(t, true, startable))
			if err != nil {
				t.Fatal(err)
			}
			if err = serversetup.WriteConfig(path, first); err != nil {
				t.Fatal(err)
			}
			rerun, err := askServerOptions(newPrompter(io.Discard, answers(tc.rerun...)), path, fakeTailscaled(t, true, startable))
			if err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(rerun, first) {
				t.Errorf("re-run wrote %v, want the first run's %v", rerun, first)
			}
		})
	}
}

// Changing the answer on a re-run gets what the new answer promises: a no
// drops the dashboard, and a yes after a no turns it on.
func TestAskServerOptionsRerunChangesTheTailnetAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		first, rerun []string
		want         map[string]string
	}{
		"yes, then no": {[]string{"", "", "yes", "", "yes"}, []string{"", "", "no", "yes"}, map[string]string{"tailnet-sign-in": "false"}},
		"no, then yes": {[]string{"", "", "no", "yes"}, []string{"", "", "yes", "", "yes"}, map[string]string{"tailnet-sign-in": "true", "web-port": "443"}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.first[1], _ = tailnetMemberDir(t)
			path := filepath.Join(t.TempDir(), "server.conf")
			first, err := askServerOptions(newPrompter(io.Discard, answers(tc.first...)), path, fakeTailscaled(t, true, startable))
			if err != nil {
				t.Fatal(err)
			}
			if err = serversetup.WriteConfig(path, first); err != nil {
				t.Fatal(err)
			}
			rerun, err := askServerOptions(newPrompter(io.Discard, answers(tc.rerun...)), path, fakeTailscaled(t, true, startable))
			if err != nil {
				t.Fatal(err)
			}
			tc.want["addr"], tc.want["data-dir"], tc.want["edge-url"], tc.want["session-runtime"] = ":2222", tc.first[1], edgeagent.DefaultURL, "vm"
			if !maps.Equal(rerun, tc.want) {
				t.Errorf("re-run wrote %v, want %v", rerun, tc.want)
			}
		})
	}
}

// A re-run on a server set up with Tailscale alone, the edge off, does not
// turn the edge on silently: it says what changes, that the tailnet logins
// signing in today keep working, and writes only on a yes.
func TestAskServerOptionsRerunOnATailnetOnlyServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	dataDir, _ := tailnetMemberDir(t)
	saved := map[string]string{"data-dir": dataDir, "edge-url": "", "tailnet-sign-in": "true", "tailnet-auto-join": "false", "web-port": "443"}
	if err := serversetup.WriteConfig(path, saved); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	values, err := askServerOptions(newPrompter(&out, answers("", "", "", "", "yes")), path, fakeTailscaled(t, true, startable))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"addr": ":2222", "data-dir": dataDir, "tailnet-sign-in": "true", "web-port": "443", "edge-url": edgeagent.DefaultURL, "session-runtime": "vm"}
	if !maps.Equal(values, want) {
		t.Errorf("values = %v, want %v", values, want)
	}
	for _, say := range []string{"This server has the edge off, so nobody new can join.",
		"with --force it writes edge-url here, and without it keeps this file and ends on the\ncommand that sets it. " +
			"Tailnet logins and devices that sign in today keep working.",
		"edge-url = " + edgeagent.DefaultURL + "\n", "Write it (yes/no) [yes]: "} {
		if !strings.Contains(out.String(), say) {
			t.Errorf("setup does not say %q:\n%s", say, out.String())
		}
	}
	values, err = askServerOptions(newPrompter(io.Discard, answers("", "", "", "", "no")), path, fakeTailscaled(t, true, startable))
	if err != nil || values != nil {
		t.Errorf("declined re-run = %v, %v; want nothing written", values, err)
	}
}

// A config with the retired tailnet-require-key = true reads as tailnet
// sign-in off: Enter through a re-run answers no and writes tailnet-sign-in
// in its place.
func TestAskServerOptionsRewritesTheRetiredKeyRequirement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	dataDir, _ := tailnetMemberDir(t)
	saved := map[string]string{"data-dir": dataDir, "tailnet-auto-join": "false", "tailnet-require-key": "true", "edge-url": edgeagent.DefaultURL}
	if err := serversetup.WriteConfig(path, saved); err != nil {
		t.Fatal(err)
	}
	values, err := askServerOptions(newPrompter(io.Discard, answers("", "", "", "yes")), path, fakeTailscaled(t, true, startable))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"addr": ":2222", "data-dir": dataDir, "tailnet-sign-in": "false", "edge-url": edgeagent.DefaultURL, "session-runtime": "vm"}
	if !maps.Equal(values, want) {
		t.Errorf("values = %v, want %v", values, want)
	}
}

// A server that required a key on tailnet connections with the edge off
// loads as tailnet sign-in off. Enter through setup --force writes what a
// no writes, the edge on and tailnet sign-in off, so a shared tailnet
// machine does not sign in as its owner's member.
func TestSetupRerunKeepsTailnetSignInOffWhereAKeyWasRequired(t *testing.T) {
	t.Setenv("SUDO_USER", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "server.conf")
	dataDir, _ := tailnetMemberDir(t)
	if err := serversetup.WriteConfig(path, map[string]string{"data-dir": dataDir, "tailnet-require-key": "true", "edge-url": "", "session-runtime": "docker"}); err != nil {
		t.Fatal(err)
	}
	values, err := askServerOptions(newPrompter(io.Discard, answers("", "", "", "", "", "", "")), path, fakeTailscaled(t, true, startable))
	if err != nil {
		t.Fatal(err)
	}
	if err = writeSetup(io.Discard, filepath.Join(dir, "cloudfield-server.service"), path, values, true, false, false); err != nil {
		t.Fatal(err)
	}
	written, err := serversetup.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"addr": ":2222", "data-dir": dataDir, "tailnet-sign-in": "false", "edge-url": edgeagent.DefaultURL, "session-runtime": "docker"}
	if !maps.Equal(written, want) {
		t.Errorf("setup wrote %v, want %v", written, want)
	}
}

func TestAskServerOptionsOffersTheDashboardOnATailnet(t *testing.T) {
	if ln, err := net.Listen("tcp", net.JoinHostPort(startable, strconv.Itoa(dashboardPort))); errors.Is(err, syscall.EADDRINUSE) {
		t.Skipf("the dashboard cannot start at %s on this host: %v", startable, err)
	} else if err == nil {
		_ = ln.Close()
	}
	dataDir, _ := tailnetMemberDir(t)
	var out bytes.Buffer
	values, err := askServerOptions(newPrompter(&out, answers("", dataDir, "yes", "", "yes")), filepath.Join(t.TempDir(), "absent.conf"), fakeTailscaled(t, true, startable))
	if err != nil {
		t.Fatal(err)
	}
	if values["web-port"] != "443" {
		t.Errorf("web-port = %q, want 443 by default where the dashboard can start", values["web-port"])
	}
	if !strings.Contains(out.String(), "HTTPS certificates") || strings.Contains(out.String(), "Defaulting to 0") {
		t.Errorf("dashboard prompt does not name what the tailnet needs, or reports a blocker:\n%s", out.String())
	}

	out.Reset()
	values, err = askServerOptions(newPrompter(&out, answers("", dataDir, "yes", "8443", "yes")), filepath.Join(t.TempDir(), "absent.conf"), fakeTailscaled(t, true, startable))
	if err != nil {
		t.Fatal(err)
	}
	if values["web-port"] != "8443" {
		t.Errorf("web-port = %q, want the typed 8443", values["web-port"])
	}
}

func TestAskServerOptionsDefaultsTheDashboardOffWhereItCannotStart(t *testing.T) {
	for name, tc := range map[string]struct {
		tailscaled func(*testing.T) *reachability.Tailscale
		want       string
	}{
		"no HTTPS certificates": {
			func(t *testing.T) *reachability.Tailscale { return fakeTailscaled(t, false, startable) },
			"Defaulting to 0: HTTPS certificates are off for this tailnet; enable MagicDNS and HTTPS certificates on the DNS page of the Tailscale admin console, then run: sudo cloudfield-server config set web-port 443\n",
		},
		"tailscaled unreachable": {
			func(t *testing.T) *reachability.Tailscale {
				return reachability.NewTailscale(filepath.Join(t.TempDir(), "absent.sock"))
			},
			"connect: no such file or directory; connect this host to the tailnet, then run: sudo cloudfield-server config set web-port 443\n",
		},
		"no tailnet address": {
			func(t *testing.T) *reachability.Tailscale { return fakeTailscaled(t, true) },
			"Defaulting to 0: tailscaled reports no tailnet address for box.tail1234.ts.net; connect this host to the tailnet, then run: sudo cloudfield-server config set web-port 443\n",
		},
		"tailnet address not on this host": {
			func(t *testing.T) *reachability.Tailscale { return fakeTailscaled(t, true, "192.0.2.1") },
			"Defaulting to 0: listen tcp 192.0.2.1:443: bind: cannot assign requested address; tailscaled must put the tailnet addresses on this host's TUN interface, which --tun=userspace-networking does not, then run: sudo cloudfield-server config set web-port 443\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dataDir, _ := tailnetMemberDir(t)
			var out bytes.Buffer
			values, err := askServerOptions(newPrompter(&out, answers("", dataDir, "yes", "", "yes")), filepath.Join(t.TempDir(), "absent.conf"), tc.tailscaled(t))
			if err != nil {
				t.Fatal(err)
			}
			if values["web-port"] != "0" || !strings.Contains(out.String(), tc.want) {
				t.Errorf("web-port = %q, want 0 and the reason %q in:\n%s", values["web-port"], tc.want, out.String())
			}
			if !strings.Contains(out.String(), "Dashboard HTTPS port (0 = off) [0]: ") {
				t.Errorf("the dashboard question is not asked with 0 as the default:\n%s", out.String())
			}

			values, err = askServerOptions(newPrompter(io.Discard, answers("", dataDir, "yes", "443", "yes")), filepath.Join(t.TempDir(), "absent.conf"), tc.tailscaled(t))
			if err != nil {
				t.Fatal(err)
			}
			if values["web-port"] != "443" {
				t.Errorf("web-port = %q, want the typed 443", values["web-port"])
			}
		})
	}
}

func TestAskServerOptionsKeepsAConfiguredDashboardPort(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	dataDir, _ := tailnetMemberDir(t)
	if err := serversetup.WriteConfig(path, map[string]string{"data-dir": dataDir, "web-port": "443"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	values, err := askServerOptions(newPrompter(&out, answers("", "", "", "", "yes")), path, fakeTailscaled(t, false, startable))
	if err != nil {
		t.Fatal(err)
	}
	if values["web-port"] != "443" || strings.Contains(out.String(), "Defaulting to 0") {
		t.Errorf("web-port = %q, want the configured 443 kept without a blocker:\n%s", values["web-port"], out.String())
	}
}

func TestDashboardBlockedByAPortInUse(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	port := held.Addr().(*net.TCPAddr).Port
	err = dashboardBlocked(fakeTailscaled(t, true, "127.0.0.1"), port)
	want := fmt.Sprintf("listen tcp 127.0.0.1:%d: bind: address already in use; answer another port such as 8443 below, or free port %d there", port, port)
	if err == nil || err.Error() != want {
		t.Errorf("dashboardBlocked = %v, want %q", err, want)
	}

	_ = held.Close()
	if err := dashboardBlocked(fakeTailscaled(t, true, "127.0.0.1", "192.0.2.1"), port); err != nil {
		t.Errorf("dashboardBlocked with the port free on one of two addresses = %v, want nil", err)
	}
}

func TestAskServerOptionsSkipsTheDashboardWithoutTailnetIdentity(t *testing.T) {
	for name, tc := range map[string]struct {
		tailnet, tailnetMembers bool
		input                   []string
	}{
		"no tailscaled":     {false, true, []string{"", "", "yes"}},
		"no to the tailnet": {true, true, []string{"", "", "no", "yes"}},
		"no tailnet logins": {true, false, []string{"", "", "yes"}},
	} {
		t.Run(name, func(t *testing.T) {
			var tailscaled *reachability.Tailscale
			if tc.tailnet {
				tailscaled = fakeTailscaled(t, true, startable)
			}
			tc.input[1] = t.TempDir()
			if tc.tailnetMembers {
				tc.input[1], _ = tailnetMemberDir(t)
			}
			var out bytes.Buffer
			values, err := askServerOptions(newPrompter(&out, answers(tc.input...)), filepath.Join(t.TempDir(), "absent.conf"), tailscaled)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := values["web-port"]; ok {
				t.Errorf("web-port = %q, want it left unset", values["web-port"])
			}
			if strings.Contains(out.String(), "Dashboard HTTPS port") {
				t.Errorf("dashboard prompt shown where it cannot start:\n%s", out.String())
			}
		})
	}
}

func TestAskServerOptionsTurnsTheEdgeOnWithoutTailscale(t *testing.T) {
	var out bytes.Buffer
	values, err := askServerOptions(newPrompter(&out, answers("", t.TempDir(), "yes")), filepath.Join(t.TempDir(), "absent.conf"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://edge.cloudfield.ai"; values["edge-url"] != want {
		t.Errorf("edge-url = %q, want %s without Tailscale", values["edge-url"], want)
	}
	for _, want := range []string{"Setup turns it on.", "run by the Cloudfield project", "host name, host key and IP address",
		"client IP addresses", "whoever controls the edge can sign in as any member", `cloudfield-server config set edge-url ""`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("setup does not say %q:\n%s", want, out.String())
		}
	}
}

// A server set up at the hosted edge's first address keeps it when setup
// runs again: only `cloudfield-server edge move` changes it.
func TestAskServerOptionsKeepsTheFormerHostedAddress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := serversetup.WriteConfig(path, map[string]string{"edge-url": "https://edge.cloudfield.ai"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	values, err := askServerOptions(newPrompter(&out, answers("", t.TempDir(), "yes")), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if values["edge-url"] != "https://edge.cloudfield.ai" {
		t.Errorf("edge-url = %q, want the configured https://edge.cloudfield.ai", values["edge-url"])
	}
	if want := "Cloudfield's relay at\nhttps://edge.cloudfield.ai, run by the Cloudfield project."; !strings.Contains(out.String(), want) {
		t.Errorf("setup does not say %q:\n%s", want, out.String())
	}
}

// The edge is how anyone joins, so a re-run without Tailscale turns it on
// over an edge-url left empty.
func TestAskServerOptionsTurnsAnEmptyEdgeOnWithoutTailscale(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := serversetup.WriteConfig(path, map[string]string{"edge-url": ""}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	values, err := askServerOptions(newPrompter(&out, answers("", t.TempDir(), "yes")), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if values["edge-url"] != edgeagent.DefaultURL || !strings.Contains(out.String(), "This server has the edge off") {
		t.Errorf("edge-url = %q, want %s and why:\n%s", values["edge-url"], edgeagent.DefaultURL, out.String())
	}
}

func fakeSysbox(t *testing.T, on bool, install func(io.Writer) error) *int {
	t.Helper()
	oldStatus, oldInstall := sysboxStatus, sysboxInstall
	t.Cleanup(func() { sysboxStatus, sysboxInstall = oldStatus, oldInstall })
	sysboxStatus = func(context.Context) (string, error) {
		if on {
			return protocol.SysboxOn, nil
		}
		return protocol.SysboxOff, nil
	}
	installs := new(int)
	sysboxInstall = func(_ context.Context, w io.Writer) error {
		*installs++
		return install(w)
	}
	return installs
}

func TestAskSysboxDefaultsToYes(t *testing.T) {
	fakeSysbox(t, false, nil)
	for answer, want := range map[string]bool{"": true, "yes": true, "n": false, "no": false} {
		var out bytes.Buffer
		if got := askSysbox(newPrompter(&out, answers(answer)), true); got != want {
			t.Errorf("answer %q = %v, want %v", answer, got, want)
		}
		if !strings.Contains(out.String(), "Let agents use Docker inside their sessions? This installs the Sysbox runtime (Ubuntu/Debian)") {
			t.Errorf("prompt = %q", out.String())
		}
	}
}

func TestAskSysboxIsSilentWhenSysboxIsOn(t *testing.T) {
	fakeSysbox(t, true, nil)
	var out bytes.Buffer
	if askSysbox(newPrompter(&out, answers("yes")), true) || out.Len() != 0 {
		t.Errorf("askSysbox with Sysbox on = prompt %q, want no question", out.String())
	}
}

func TestAskSysboxIsSkippedWithoutDocker(t *testing.T) {
	fakeSysbox(t, false, nil)
	var out bytes.Buffer
	if askSysbox(newPrompter(&out, answers("yes")), false) || out.String() != "\nSkipping Docker inside sessions (Sysbox), which needs Docker; once Docker answers: sudo cloudfield-server sysbox install\n" {
		t.Errorf("askSysbox without Docker = output %q, want the skip line and no question", out.String())
	}
}

// Enter, like no, stops setup before the first option is asked.
func TestAskWithoutDockerDefaultsToStopping(t *testing.T) {
	for answer, stop := range map[string]bool{"": true, "no": true, "yes": false} {
		var out bytes.Buffer
		err := askWithoutDocker(newPrompter(&out, answers(answer)))
		stopped := err != nil && err.Error() == "nothing written; install or start Docker, then run setup again"
		if stopped != stop || (!stop && err != nil) || out.String() != "Continue without Docker (yes/no) [no]: " {
			t.Errorf("answer %q = %v, prompt %q; want stop %v", answer, err, out.String(), stop)
		}
	}
}

// A new server's sessions run in VMs, so setup stops on a host without KVM
// before it writes a server that cannot start.
func TestWriteSetupForANewServerNeedsKVM(t *testing.T) {
	kvmDevice = filepath.Join(t.TempDir(), "kvm")
	t.Cleanup(func() { kvmDevice = "/dev/kvm" })
	dir := t.TempDir()
	unitPath, configPath := filepath.Join(dir, "cloudfield-server.service"), filepath.Join(dir, "server.conf")
	err := writeSetup(io.Discard, unitPath, configPath, map[string]string{"data-dir": filepath.Join(dir, "data")}, false, false, true)
	if err == nil || !strings.Contains(err.Error(), "session VMs need") || !strings.Contains(err.Error(), "install --session-runtime docker") {
		t.Fatalf("setup = %v, want a refusal that names what session VMs need and the way to containers", err)
	}
	for _, path := range []string{unitPath, configPath} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("setup wrote %s: %v", path, err)
		}
	}
}

// A server set up without Docker cannot start, so setup issues no claim
// code to expire meanwhile, and Next: starts on Docker.
func TestWriteSetupWithoutDockerStartsNextOnDocker(t *testing.T) {
	t.Setenv("SUDO_USER", "ubuntu")
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	values := map[string]string{"data-dir": dataDir, "edge-url": edgeagent.DefaultURL, "session-runtime": "docker"}
	configPath := filepath.Join(dir, "server.conf")
	var out bytes.Buffer
	if err := writeSetup(&out, filepath.Join(dir, "cloudfield-server.service"), configPath, values, false, false, false); err != nil {
		t.Fatal(err)
	}
	want := "  1. Start the server here, once Docker runs (https://docs.docker.com/engine/install/):\n" +
		"       sudo systemctl daemon-reload && sudo systemctl enable --now cloudfield-server\n" +
		installStep + claimCodeStep(" --config "+configPath)
	if got := nextSteps(t, out.String()); got != want {
		t.Errorf("next steps:\n%s\nwant:\n%s", got, want)
	}
	if _, ok, err := edgeagent.OpenState(dataDir).ClaimCode(); err != nil || ok || strings.Contains(out.String(), "cloudfield://claim") {
		t.Errorf("claim code issued = %v (%v), want none:\n%s", ok, err, out.String())
	}
}

func TestInstallSysboxReportsWithoutFailingSetup(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"done":        {nil, ""},
		"unsupported": {&sysbox.UnsupportedError{Reason: "kernel 5.4 cannot ID-map bind mounts"}, "Docker inside sessions is unavailable on this host: kernel 5.4 cannot ID-map bind mounts\n"},
		"failure":     {errors.New("sysbox: install: exit status 1: checksum mismatch"), "checksum mismatch\nInstall it later with: sudo cloudfield-server sysbox install\n"},
		"detached": {&sysbox.DetachedError{Unit: "cloudfield-sysbox-install"}, "Stopped waiting for Sysbox: the installer keeps running as the cloudfield-sysbox-install unit; " +
			"`systemctl status cloudfield-sysbox-install` shows whether it has finished\nOnce it has, check Docker inside sessions with: cloudfield-server sysbox status\n"},
	} {
		t.Run(name, func(t *testing.T) {
			installs := fakeSysbox(t, false, func(io.Writer) error { return tc.err })
			var out bytes.Buffer
			installSysbox(&out)
			if *installs != 1 || !strings.Contains(out.String(), tc.want) {
				t.Errorf("installs = %d, output %q; want it to contain %q", *installs, out.String(), tc.want)
			}
		})
	}
}

// The next steps come last, below the Sysbox installer's output: what was
// done, then starting the server, installing the client and claiming it
// with the code issued, with the activation line once and no escape codes
// off a terminal.
func TestWriteSetupEndsOnNextSteps(t *testing.T) {
	fakeSysbox(t, false, func(w io.Writer) error {
		_, err := io.WriteString(w, "sysbox installer output\n")
		return err
	})
	t.Setenv("SUDO_USER", "")
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	values := map[string]string{"data-dir": dataDir, "edge-url": edgeagent.DefaultURL, "session-runtime": "docker"}
	var out bytes.Buffer
	if err := writeSetup(&out, filepath.Join(dir, "cloudfield-server.service"), filepath.Join(dir, "server.conf"), values, false, true, true); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	code := strings.TrimPrefix(lines[len(lines)-3], "       cloudfield link --claim ")
	if claim, ok, err := edgeagent.OpenState(dataDir).ClaimCode(); err != nil || !ok || claim.Hash != edgeproto.HashToken(code) {
		t.Fatalf("line %q does not carry the issued claim code (%v, %v):\n%s", lines[len(lines)-3], ok, err, got)
	}
	id, err := serverID(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if sysboxAt, doneAt := strings.Index(got, "sysbox installer output"), strings.Index(got, "\nDone: the server is set up. Server id "+id+".\nNext:\n"); sysboxAt < 0 || doneAt < sysboxAt {
		t.Errorf("want Sysbox output, then what was done and the next steps:\n%s", got)
	}
	if !strings.HasSuffix(strings.Join(lines[:len(lines)-1], "\n"), "\n       "+serversetup.ActivateCommand+"\n"+installStep+
		"  3. Claim the server. The first GitHub account to claim it owns it:\n"+
		"       cloudfield link --claim "+code+"\n"+
		"     or paste the claim link into the app: cloudfield://claim?edge=https%3A%2F%2Fedge.cloudfield.ai&server="+id+"#"+strings.TrimPrefix(code, id+"-")) {
		t.Errorf("output does not end on starting the server, installing the client and claiming it:\n%s", got)
	}
	zone, _ := time.Now().Zone()
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "     The code is valid for 30 min, until ") ||
		!strings.HasSuffix(last, " "+zone+", 5 attempts. New code: cloudfield-server edge claim-code --config "+filepath.Join(dir, "server.conf")) {
		t.Errorf("last line %q is not the deadline and how to get a new code", last)
	}
	if n := strings.Count(got, "systemctl daemon-reload"); n != 1 {
		t.Errorf("activation line printed %d times, want once:\n%s", n, got)
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("escape codes written to a non-terminal:\n%q", got)
	}
}

// installStep is the second step, which installs the client and signs in.
const installStep = "  2. On your computer, install Cloudfield (Windows: docs/install.md) and sign in with GitHub:\n" +
	"       curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --client\n" +
	"       cloudfield login\n"

// claimCodeStep is the last step when no claim code was issued, with
// config the --config flag the claim-code command carries, if any.
func claimCodeStep(config string) string {
	return "  3. Print a claim code here, then use it on your computer.\n" +
		"     The first GitHub account to claim the server owns it:\n" +
		"       sudo cloudfield-server edge claim-code" + config + "\n" +
		"       cloudfield link --claim <code>\n"
}

// optionsOf is the serve options with values set, as configuredOptions
// returns them. A data-dir left out is a new temporary directory, never the
// flag's default, whose database printNextSteps would read.
func optionsOf(t *testing.T, values map[string]string) *flag.FlagSet {
	t.Helper()
	fs := serveFlagSet()
	if _, ok := values["data-dir"]; !ok {
		values = maps.Clone(values)
		values["data-dir"] = t.TempDir()
	}
	if _, err := serversetup.Apply(fs, values); err != nil {
		t.Fatal(err)
	}
	return fs
}

// A config with the edge off, which only a kept file or config set leaves,
// is told to turn on sign in with GitHub first and restart the server,
// which usually runs, on a tailnet too, and no step names an SSH address
// or a tailnet name: the claim code is the only way to the first admin.
func TestPrintNextStepsTurnsOnGitHubSignInWithoutTheEdge(t *testing.T) {
	t.Setenv("SUDO_USER", "")
	want := "  1. Turn on sign in with GitHub and restart the server here:\n" +
		"       cloudfield-server config set edge-url " + edgeagent.DefaultURL + "\n" +
		"       systemctl daemon-reload && systemctl enable cloudfield-server && systemctl restart cloudfield-server\n" +
		installStep + strings.ReplaceAll(claimCodeStep(""), "sudo ", "")
	for _, values := range []map[string]string{
		{"addr": ":2300", "edge-url": "", "web-port": "443"},
		{"addr": ":2300", "edge-url": "", "tailnet-sign-in": "true"},
		{"addr": ":2300", "edge-url": "", "tailnet-sign-in": "false"},
	} {
		var out bytes.Buffer
		if err := printNextSteps(&out, serversetup.DefaultConfigPath, optionsOf(t, values), true, true); err != nil {
			t.Fatal(err)
		}
		if got := nextSteps(t, out.String()); got != want || strings.Contains(out.String(), "2300") || strings.Contains(out.String(), "ts.net") {
			t.Errorf("%v: next steps:\n%s\nwant:\n%s", values, got, want)
		}
	}
}

// A server whose members signed in by tailnet login refuses a plain claim,
// so setup rerun there issues no claim code: with the edge on or still to
// turn on, the last step claims the server for one of its admins. A
// pending admin is not one: a claim would bind it an account without
// admitting it.
func TestPrintNextStepsClaimsAServerWithMembersForAnAdmin(t *testing.T) {
	t.Setenv("SUDO_USER", "")
	dataDir, tia := tailnetMemberDir(t)
	db, err := storetest.Open(server.StorePath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.CreateMember(context.Background(), &domain.Member{DisplayName: "Pat", TailnetLogin: "pat@example.com", Role: domain.RoleAdmin, Pending: true}); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	want := "  3. The server has members, so claim it for one of its admins, " + string(tia.ID) + " (Tia):\n" +
		"       cloudfield-server edge claim-code --admin <member-id>\n" +
		"     That admin signs in with GitHub and runs the cloudfield link --claim <code> it prints.\n"
	for _, edgeURL := range []string{edgeagent.DefaultURL, ""} {
		var out bytes.Buffer
		if err := printNextSteps(&out, serversetup.DefaultConfigPath, optionsOf(t, map[string]string{"data-dir": dataDir, "edge-url": edgeURL}), true, true); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(out.String(), want) {
			t.Errorf("edge-url %q: next steps:\n%s\nwant them to end on:\n%s", edgeURL, out.String(), want)
		}
		if _, issued, err := edgeagent.OpenState(dataDir).ClaimCode(); err != nil || issued {
			t.Fatalf("edge-url %q: a claim code was issued (%v, %v)", edgeURL, issued, err)
		}
	}
}

// Setup run through sudo gets a command its user can paste; a root shell
// gets the bare one.
func TestPrintNextStepsPrefixesSudoForASudoUser(t *testing.T) {
	for sudoUser, want := range map[string]string{
		"ubuntu": "sudo systemctl daemon-reload && sudo systemctl enable cloudfield-server && sudo systemctl restart cloudfield-server",
		"":       "\n       systemctl daemon-reload && systemctl enable cloudfield-server && systemctl restart cloudfield-server\n",
	} {
		t.Setenv("SUDO_USER", sudoUser)
		var out bytes.Buffer
		if err := printNextSteps(&out, serversetup.DefaultConfigPath, optionsOf(t, map[string]string{"addr": ":2300"}), true, true); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), want) || !strings.HasSuffix(out.String(), "\n       cloudfield link --claim <code>\n") {
			t.Errorf("SUDO_USER=%q: want %q and the claim last:\n%s", sudoUser, want, out.String())
		}
	}
}

// `cloudfield-server install --edge-url` issues no claim code, so on a server
// without an owner the last step prints one and uses it, on a tailnet too,
// and the client commands name the server's edge: a claim code names none.
func TestPrintNextStepsSendsAnUnclaimedEdgeServerToClaimCode(t *testing.T) {
	t.Setenv("SUDO_USER", "ubuntu")
	var out bytes.Buffer
	o := optionsOf(t, map[string]string{"data-dir": t.TempDir(), "edge-url": edgeagent.DefaultURL})
	if err := printNextSteps(&out, serversetup.DefaultConfigPath, o, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), installStep+claimCodeStep("")) {
		t.Errorf("want the last step to issue a claim code and use it:\n%s", out.String())
	}

	out.Reset()
	if err := printNextSteps(&out, "/srv/it's here/server.conf", o, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), claimCodeStep(` --config '/srv/it'\''s here/server.conf'`)) {
		t.Errorf("want the claim command to name the config install wrote, shell-quoted:\n%s", out.String())
	}

	out.Reset()
	o = optionsOf(t, map[string]string{"data-dir": t.TempDir(), "edge-url": "https://edge.cloudfield.ai"})
	if err := printNextSteps(&out, serversetup.DefaultConfigPath, o, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), installStep+claimCodeStep("")) {
		t.Errorf("want no --edge for the hosted edge's first address, which a client reaches at its default:\n%s", out.String())
	}

	out.Reset()
	o = optionsOf(t, map[string]string{"data-dir": t.TempDir(), "edge-url": "https://edge.example"})
	if err := printNextSteps(&out, serversetup.DefaultConfigPath, o, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\n       cloudfield login --edge https://edge.example\n") ||
		!strings.HasSuffix(out.String(), "\n       cloudfield link --claim <code> --edge https://edge.example\n") {
		t.Errorf("want both client commands on the server's edge:\n%s", out.String())
	}
}
