package server

import (
	"context"
	"log/slog"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/reachability"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/distribution/reference"
)

// TestDefaultStandardImageIsValidDockerReference guards the standard image
// default the same way: lowercase repository, explicit tag.
func TestDefaultStandardImageIsValidDockerReference(t *testing.T) {
	if _, err := reference.ParseNormalizedNamed(DefaultStandardImage); err != nil {
		t.Fatalf("DefaultStandardImage %q is not a valid Docker reference: %v", DefaultStandardImage, err)
	}
	repo, _, ok := strings.Cut(DefaultStandardImage, ":")
	if !ok {
		t.Fatalf("DefaultStandardImage %q has no explicit tag", DefaultStandardImage)
	}
	if repo != strings.ToLower(repo) {
		t.Fatalf("DefaultStandardImage repository %q must be lowercase", repo)
	}
}

func TestReleaseImageTag(t *testing.T) {
	cases := []struct {
		version, want string
	}{
		{"v0.1.2-alpha.1", "v0.1.2-alpha.1"},
		{"v0.1.2", "v0.1.2"},
		{"v0.1.2-alpha.1-3-g35e2990", "v0.1.2-alpha.1"},
		{"v0.1.2-alpha.1-3-g35e2990-dirty", "v0.1.2-alpha.1"},
		{"v0.1.2-dirty", "v0.1.2"},
		{"v1.2.3-rc-1", "v1.2.3-rc-1"},
		{"v1.2.3-rc-1-5-gabcdef0", "v1.2.3-rc-1"},
		{"dev", "latest"},
		{"35e2990", "latest"},
		{"", "latest"},
	}
	for _, tc := range cases {
		if got := releaseImageTag(tc.version); got != tc.want {
			t.Errorf("releaseImageTag(%q) = %q, want %q", tc.version, got, tc.want)
		}
	}
}

type runTitleSetterSpy struct {
	run   domain.RunID
	title string
	calls int
}

func (s *runTitleSetterSpy) SetRunTitle(run domain.RunID, title string) {
	s.run = run
	s.title = title
	s.calls++
}

type runSteerRecorderSpy struct {
	runs []domain.RunID
}

func (s *runSteerRecorderSpy) RecordSteer(_ context.Context, run domain.RunID, _ domain.MemberID) {
	s.runs = append(s.runs, run)
}

// Only the run's own agent terminal makes someone a co-author. A shell tab
// inside the same container is a different session, and opening one in
// another member's run is not steering their agent.
func TestForwardRunSteerIgnoresShellAndTerminalSessions(t *testing.T) {
	spy := &runSteerRecorderSpy{}
	for _, key := range []ptyhost.SessionKey{
		ptyhost.TerminalSession("member-1", "main"),
		ptyhost.RunShellSession("run-1", "tab-1"),
	} {
		forwardRunSteer(spy, key, "member-1")
		if len(spy.runs) != 0 {
			t.Fatalf("%q recorded a steerer on %v", key, spy.runs)
		}
	}

	forwardRunSteer(spy, ptyhost.RunSession("run-1"), "member-1")
	if len(spy.runs) != 1 || spy.runs[0] != "run-1" {
		t.Fatalf("run session recorded %v, want one call for run-1", spy.runs)
	}
}

func TestForwardRunTitleIgnoresNonRunSession(t *testing.T) {
	spy := &runTitleSetterSpy{}
	forwardRunTitle(spy, ptyhost.TerminalSession("member-1", "main"), "terminal title")
	if spy.calls != 0 {
		t.Fatalf("terminal title forwarded %d times, want 0", spy.calls)
	}

	forwardRunTitle(spy, ptyhost.RunSession("run-1"), "run title")
	if spy.calls != 1 || spy.run != "run-1" || spy.title != "run title" {
		t.Fatalf("run title forwarding = %#v, want one call for run-1", spy)
	}
}

// A server that no person can sign in to, or nobody new can join, logs
// the fix, and each member without a GitHub account the command that
// gives it one.
func TestWarnSignInsNamesTheFixes(t *testing.T) {
	var logs strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	warnSignIns(context.Background(), db, false, true)
	for _, want := range []string{
		"server: this server has no members yet, and with edge-url empty nobody can join it",
		"then=\"sudo cloudfield-server edge claim-code\" and=\"cloudfield login && cloudfield link --claim <code>\"",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs lack %q:\n%s", want, logs.String())
		}
	}
	logs.Reset()
	kay := &domain.Member{DisplayName: "Kay", TailnetLogin: "kay@example.com", Role: domain.RoleSuperAdmin}
	if err = db.CreateMember(context.Background(), kay); err != nil {
		t.Fatal(err)
	}
	warnSignIns(context.Background(), db, false, false)
	if strings.Contains(logs.String(), "no members yet") {
		t.Errorf("a server with a member logged:\n%s", logs.String())
	}
	for _, want := range []string{
		"server: nobody can sign in: edge-url is empty",
		"config set edge-url https://edge.cloudfield.ai && sudo systemctl restart",
		"server: this member can no longer sign in: no GitHub account is linked to it",
		"member=" + string(kay.ID) + " name=Kay fix=\"sudo cloudfield-server member link " + string(kay.ID) + " --github <login>\"",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs lack %q:\n%s", want, logs.String())
		}
	}

	// With tailnet sign-in on, Kay signs in by a tailnet login alone and is
	// told to get a GitHub account before a later release; a member a
	// tailnet login left pending, kept because it owns something, is listed
	// apart; and the edge off is spelled out.
	pat := &domain.Member{DisplayName: "Pat", TailnetLogin: "pat@example.com", Role: domain.RoleViewer, Pending: true}
	if err = db.CreateMember(context.Background(), pat); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	warnSignIns(context.Background(), db, false, true)
	link := func(m *domain.Member) string {
		return "fix=\"sudo cloudfield-server member link " + string(m.ID) + " --github <login>\""
	}
	for _, want := range []string{
		"server: edge-url is empty, so nobody new can join, and only tailnet logins and devices that signed in before reach this server, at its address",
		"server: this member signs in by a tailnet login alone, which a later release stops accepting",
		"member=" + string(kay.ID) + " name=Kay login=kay@example.com " + link(kay) + " or_themselves=\"cloudfield member link --github <login>\"",
		"server: this member was never admitted, and was kept because it owns",
		"member=" + string(pat.ID) + " name=Pat login=pat@example.com " + link(pat),
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs lack %q:\n%s", want, logs.String())
		}
	}
	logs.Reset()
	warnSignIns(context.Background(), db, true, true)
	if strings.Contains(logs.String(), "edge-url is empty") || strings.Contains(logs.String(), "can no longer sign in") {
		t.Errorf("a server with the edge and tailnet sign-in logged:\n%s", logs.String())
	}
}

// The direct route server.info announces is the SSH listener at this
// host's MagicDNS name, with its port, and only where the listener answers
// on the tailnet: on every address or on one of this node's tailnet ones.
func TestTailnetAddrIsTheListenerOnTheTailnet(t *testing.T) {
	box := reachability.Node{DNSName: "box.tail1234.ts.net",
		Addrs: []netip.Addr{netip.MustParseAddr("100.101.102.103"), netip.MustParseAddr("fd7a:115c:a1e0::1")}}
	for _, tc := range []struct {
		addr string
		node reachability.Node
		want string
	}{
		{":2222", box, "box.tail1234.ts.net:2222"},
		{"0.0.0.0:2300", box, "box.tail1234.ts.net:2300"},
		{"100.101.102.103:2222", box, "box.tail1234.ts.net:2222"},
		{"[fd7a:115c:a1e0::1]:2300", box, "box.tail1234.ts.net:2300"},
		{"192.168.1.10:2222", box, ""},
		{"127.0.0.1:2222", box, ""},
		{":2222", reachability.Node{}, ""},
	} {
		if got := tailnetAddr(tc.addr, tc.node); got != tc.want {
			t.Errorf("tailnetAddr(%q, %q) = %q, want %q", tc.addr, tc.node.DNSName, got, tc.want)
		}
	}
}
