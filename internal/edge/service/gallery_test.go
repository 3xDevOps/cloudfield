package edge

import (
	"crypto/ed25519"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	edgestore "github.com/cloudfield-ai/cloudfield/internal/edge/store"
	"golang.org/x/crypto/ssh"
)

// galleryState is one page in one state, rendered from fixture data.
type galleryState struct {
	name, page string
	status     int
	view       view
}

func fixtureKey(t *testing.T, seed byte) ssh.PublicKey {
	t.Helper()
	s := make([]byte, ed25519.SeedSize)
	s[0] = seed
	key, err := ssh.NewPublicKey(ed25519.NewKeyFromSeed(s).Public())
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// galleryStates is every page the edge renders, in every state a person
// can meet, with fixture data and no store.
func galleryStates(t *testing.T) []galleryState {
	t.Helper()
	at := time.Date(2026, 11, 17, 9, 30, 0, 0, time.UTC)
	me := edgeproto.AccountInfo{ID: "acct_" + strings.Repeat("a", 26), Account: edgeproto.Account{
		Provider: "github", Subject: "1001", Login: "octo-dev", Email: "octo@example.com",
	}}
	long := edgeproto.AccountInfo{ID: "acct_" + strings.Repeat("b", 26), Account: edgeproto.Account{
		Provider: "github", Subject: "1002", Email: "a.very.long.address.for.a.person@subdomain.example.com",
	}}
	id := func(seed byte) string { return edgeproto.ServerID(fixtureKey(t, seed)) }
	srv := func(seed byte, name, role string, online bool, policy edgeproto.AccessPolicy, kind edgeproto.ServerKind) edgeproto.ServerInfo {
		return edgeproto.ServerInfo{ID: id(seed), Name: name, Role: role, Online: online, AccessPolicy: policy, Kind: kind}
	}
	moss := srv(1, "moss", "owner", true, edgeproto.PolicyAccount, edgeproto.ServerSelfHosted)
	fern := srv(2, "fern", "admin", false, edgeproto.PolicyApprovedDevices, edgeproto.ServerSelfHosted)
	hosted := srv(3, "team-build-server-in-the-frankfurt-region-number-two", "member", true, edgeproto.PolicyApprovedDevices, edgeproto.ServerHosted)
	invited := srv(7, "build-box", "collaborator", true, edgeproto.PolicyAccount, edgeproto.ServerSelfHosted)
	invited.Invited = true
	rows := []serverRow{{ServerInfo: moss, Owner: true}, {ServerInfo: fern, Member: true}, {ServerInfo: hosted, Member: true}, {ServerInfo: invited}}

	devices := []edgestore.Device{
		{ID: "dev-1", Key: edgeproto.DeviceKeyLine(fixtureKey(t, 4)), Label: "laptop", CreatedAt: at.Add(-72 * time.Hour), LastUsedAt: at},
		{ID: "dev-2", Key: edgeproto.DeviceKeyLine(fixtureKey(t, 5)), Label: "build-runner-07.internal.example.com (linux/arm64)", CreatedAt: at.Add(-30 * 24 * time.Hour), LastUsedAt: at.Add(-26 * time.Hour)},
	}
	confirm := deviceConfirm{
		UserCode: "BCDF-GHJK", Label: "laptop", Fingerprint: keyFingerprint(edgeproto.DeviceKeyLine(fixtureKey(t, 6))),
		Started: 42 * time.Second, From: "203.0.113.7", Here: "203.0.113.7",
	}
	elsewhere := confirm
	elsewhere.From, elsewhere.Here = "198.51.100.23", "2001:db8:4:12::1f"

	fields := []field{
		{"client_id", "https://chatgpt.com/connector/oauth/abc"}, {"code_challenge", "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"},
		{"redirect_uri", "https://chatgpt.com/connector_platform_oauth_redirect"}, {"state", "s1"},
	}
	choose := chooseData{
		Action: "https://relay.example.test" + edgeproto.PathUniversalMCPAuthorize, Client: "chatgpt.com", Fields: fields,
		Ready: []choice{{ServerInfo: moss, Assertion: "fixture"}, {ServerInfo: hosted, Assertion: "fixture"}},
		Other: []choice{{ServerInfo: fern, Reason: "not connected to this edge"}},
	}
	noneReady := chooseData{Action: choose.Action, Client: "claude.ai", Fields: fields,
		Other: []choice{{ServerInfo: fern, Reason: "it runs a Cloudfield version without the universal connector; update it"}}}

	sum := edgeproto.AccountSummary{Account: me, Owned: []edgeproto.ServerInfo{moss}, Member: []edgeproto.ServerInfo{fern, hosted}, Confirm: confirmText(me)}
	empty := edgeproto.AccountSummary{Account: long, Owned: []edgeproto.ServerInfo{}, Member: []edgeproto.ServerInfo{}, Confirm: confirmText(long)}
	acct := func(s edgeproto.AccountSummary, fresh bool) accountPage {
		return accountPage{AccountSummary: s, Fresh: fresh, Reauth: "/signin/github?next=%2Faccount", Window: reauthWindow, Transfer: transferCommand}
	}

	in := func(a edgeproto.AccountInfo, title string, data any) view {
		return view{Title: title, Account: &a, CSRF: "fixture-csrf", Data: data}
	}
	out := func(title string, data any) view { return view{Title: title, Data: data} }
	withErr := func(v view, msg string) view { v.Error = msg; return v }
	retiring := func(v view, address, date string, signin bool) view {
		v.Retiring = &banner{Address: address, Date: date, SignIn: signin}
		return v
	}
	join := struct {
		App  template.URL
		Link string
	}{template.URL("cloudfield://join?edge=https%3A%2F%2Frelay.example.test&server=" + moss.ID + "&invitation=inv-abcdefghjk"),
		"https://relay.example.test/join/" + moss.ID + "/inv-abcdefghjk"}

	return []galleryState{
		{"signin", "signin", 200, out("Sign in", signinData{GitHub: "/signin/github?next=%2Fservers"})},
		{"signin-hosted", "signin", 200, out("Sign in", signinData{GitHub: "/signin/github?next=%2Fservers", Version: consentVersion, Hosted: true})},
		{"signin-account", "signin", 200, out("Sign in", signinData{GitHub: "/signin/github?next=%2Faccount", Account: true, Hosted: true})},
		{"consent", "consent", 200, in(me, consentTitle, consentData{Version: consentVersion, Next: "/device"})},
		{"signin-reviewer", "signin", 200, out("Sign in", signinData{GitHub: "/signin/github?next=%2Fconnectors%2Fchoose", Reviewer: "/connectors/reviewer?state=s1"})},
		{"reviewer", "reviewer", 200, out("Reviewer sign-in", reviewerData{Fields: fields})},
		{"choose", "choose", 200, in(me, "Choose a server", choose)},
		{"choose-none", "choose", 200, in(long, "Choose a server", noneReady)},
		{"choose-empty", "choose", 200, in(long, "Choose a server", chooseData{Action: choose.Action, Client: "chatgpt.com", Fields: fields})},
		{"servers", "servers", 200, in(me, "Servers", rows)},
		{"servers-empty", "servers", 200, in(long, "Servers", []serverRow(nil))},
		{"devices", "devices", 200, in(me, "Devices", devices)},
		{"devices-empty", "devices", 200, in(me, "Devices", []edgestore.Device(nil))},
		{"device", "device", 200, in(me, "Enter a code", nil)},
		{"device-bad-code", "device", 400, withErr(in(me, "Enter a code", nil), "a code has 8 letters, like BCDF-GHJK; check what the app or your terminal shows")},
		{"device-expired", "device", 404, withErr(in(me, "Enter a code", nil), "no sign-in is waiting for code BCDFGHJK; codes expire after 10m0s, so start the sign-in again from the app or with cloudfield login")},
		{"device-confirm", "device_confirm", 200, in(me, "Confirm sign-in", confirm)},
		{"device-confirm-elsewhere", "device_confirm", 200, in(long, "Confirm sign-in", elsewhere)},
		{"device-approved", "device_done", 200, in(me, "Device signed in", struct {
			Approved bool
			Label    string
		}{true, "laptop"})},
		{"device-denied", "device_done", 200, in(me, "Sign-in denied", struct {
			Approved bool
			Label    string
		}{false, "laptop"})},
		{"account", "account_page", 200, in(me, "Account", acct(sum, true))},
		{"account-reauth", "account_page", 200, in(me, "Account", acct(sum, false))},
		{"account-empty", "account_page", 200, in(long, "Account", acct(empty, true))},
		{"account-wrong-confirm", "account_page", 400, withErr(in(me, "Account", acct(sum, true)), "the confirmation does not name this account: type octo-dev")},
		{"account-deleted", "account_deleted", 200, out("Account deleted", sum)},
		{"join", "join", 200, out("Join a Cloudfield server", join)},
		{"join-retiring", "join", 200, retiring(out("Join a Cloudfield server", join), "https://relay2.example.test", "2027-03-01", false)},
		{"join-invalid", "join_invalid", 404, withErr(out("This invitation link is not valid", nil), "the server id or invitation id in this link is malformed, so it opens nothing; ask whoever sent it for a new one")},
		{"signin-retiring", "signin", 200, retiring(out("Sign in", signinData{GitHub: "/signin/github?next=%2Fservers"}), "https://signin2.example.test", "", true)},
		{"servers-retiring", "servers", 200, retiring(in(me, "Servers", rows), "https://signin2.example.test", "2027-03-01", true)},
		{"device-retiring", "device", 200, retiring(in(me, "Enter a code", nil), "https://signin2.example.test", "2027-03-01", true)},
		{"error-csrf", "error", 403, withErr(in(me, http.StatusText(http.StatusForbidden), nil), "this form did not come from this edge page or your session changed; reload the page and try again")},
		{"error-github", "error", 403, withErr(out("GitHub sign-in failed", signinData{GitHub: "/signin/github?next=%2Fservers"}), "403 Forbidden: GitHub answered access_denied: The user has denied your application access.")},
		{"error-server", "error", 500, withErr(out(http.StatusText(500), nil), "edge: store: database is locked")},
	}
}

func renderState(t *testing.T, s *Service, st galleryState) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.render(w, st.status, st.page, st.view)
	return w
}

// externalRef finds a URL that would make a browser load something from
// another host: an absolute or protocol-relative src, a link or a CSS url.
var externalRef = regexp.MustCompile(`(?i)(?:\bsrc\s*=\s*["']?|<link[^>]*\bhref\s*=\s*["']?|url\(\s*["']?|@import\s+["']?)(?:[a-z][a-z0-9+.-]*:|//)`)

func TestEveryPageRenders(t *testing.T) {
	pages, err := parsePages()
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{pages: pages}
	for _, st := range galleryStates(t) {
		t.Run(st.name, func(t *testing.T) {
			w := renderState(t, s, st)
			body := w.Body.String()
			if w.Code != st.status {
				t.Fatalf("status %d, want %d: %s", w.Code, st.status, body)
			}
			if n := strings.Count(body, "<h1"); n != 1 {
				t.Errorf("%d h1 elements, want 1", n)
			}
			if b := st.view.Retiring; b != nil && !strings.Contains(body, "</p>\n<h1>") {
				t.Errorf("page does not show the retiring banner for %s on its own line", b.Address)
			}
			if st.view.Retiring == nil && !strings.Contains(body, "<main>\n<") {
				t.Error("a page with nothing retiring does not open <main> as it did before the banner existed")
			}
			if b := st.view.Retiring; b != nil && !strings.Contains(body, "Its new address is <code>"+b.Address+"</code>") {
				t.Errorf("page does not show the retiring banner for %s", b.Address)
			}
			if st.view.Error != "" && !strings.Contains(body, html.EscapeString(sentence(st.view.Error))) {
				t.Errorf("page does not show the error %q", st.view.Error)
			}
			if m := externalRef.FindString(body); m != "" {
				t.Errorf("page loads from another host: %q", m)
			}
			if strings.Contains(body, "style=") || strings.Contains(body, "<style") {
				t.Error("page carries an inline style, which its CSP refuses")
			}
		})
	}
}

func TestInitials(t *testing.T) {
	for name, want := range map[string]string{
		"octo-dev": "OD", "alice": "A", "a.very.long.address@example.com": "A", "Émile de la Tour": "ÉT", "": "?",
	} {
		if got := initials(name); got != want {
			t.Errorf("initials(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestDeviceConfirmFlagsAnotherAddress(t *testing.T) {
	pages, err := parsePages()
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{pages: pages}
	for _, tt := range []struct {
		from, here string
		flagged    bool
	}{{"203.0.113.7", "203.0.113.7", false}, {"198.51.100.23", "203.0.113.7", true}} {
		w := renderState(t, s, galleryState{page: "device_confirm", status: 200, view: view{Title: "Confirm sign-in", Data: deviceConfirm{UserCode: "BCDF-GHJK", From: tt.from, Here: tt.here}}})
		body := w.Body.String()
		for _, want := range []string{`<div class="mismatch">`, "Not this browser's address", "It came from a different address than this browser."} {
			if strings.Contains(body, want) != tt.flagged {
				t.Errorf("from %s, here %s: page contains %q is %t, want %t", tt.from, tt.here, want, !tt.flagged, tt.flagged)
			}
		}
	}
}

func TestChooseWithNoServerNamesTheWayIn(t *testing.T) {
	pages, err := parsePages()
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{pages: pages}
	const none, empty = "None of your servers can take this connection.",
		"No servers are listed for this GitHub account. Check your account or ask a teammate for an invitation. If you have an invitation, join in Cloudfield, then start the connection again."
	for _, tt := range []struct {
		name  string
		other []choice
		want  string
	}{
		{"no server", nil, empty},
		{"servers not available", []choice{{ServerInfo: edgeproto.ServerInfo{ID: "srv", Name: "fern"}, Reason: "not connected to this edge"}}, none},
	} {
		w := renderState(t, s, galleryState{page: "choose", status: 200, view: view{Title: "Choose a server", Data: chooseData{Client: "chatgpt.com", Other: tt.other}}})
		body := w.Body.String()
		for _, text := range []string{none, empty} {
			if strings.Contains(body, text) != (text == tt.want) {
				t.Errorf("%s: page contains %q is %t", tt.name, text, text != tt.want)
			}
		}
	}
}

func TestSentence(t *testing.T) {
	for msg, want := range map[string]string{
		"a code has 8 letters": "A code has 8 letters", "édition": "Édition", "403 Forbidden": "403 Forbidden", "": "",
	} {
		if got := sentence(msg); got != want {
			t.Errorf("sentence(%q) = %q, want %q", msg, got, want)
		}
	}
}

func TestAssetsLoadNothingFromAnotherHost(t *testing.T) {
	err := fs.WalkDir(templateFS, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, ".woff2") {
			return err
		}
		b, err := templateFS.ReadFile(path)
		if err != nil {
			return err
		}
		if m := externalRef.FindString(string(b)); m != "" {
			t.Errorf("%s loads from another host: %q", path, m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestPageGallery serves every page state at EDGE_GALLERY_ADDR, with the
// headers the edge sends, until the test is stopped:
//
//	EDGE_GALLERY_ADDR=127.0.0.1:8790 go test -run TestPageGallery -timeout 0 ./internal/edge/service
func TestPageGallery(t *testing.T) {
	addr := os.Getenv("EDGE_GALLERY_ADDR")
	if addr == "" {
		t.Skip("EDGE_GALLERY_ADDR is not set")
	}
	pages, err := parsePages()
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{pages: pages, pairs: []*pair{{signin: "http://" + addr}}}
	states := galleryStates(t)
	mux := http.NewServeMux()
	registerAssets(mux)
	mux.HandleFunc("GET /join.js", serveJoinScript)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		b.WriteString("<!doctype html><title>Edge pages</title><ul>")
		for _, st := range states {
			fmt.Fprintf(&b, `<li><a href="/g/%s">%s</a>`, st.name, st.name)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(b.String())) //nolint:errcheck // a test page
	})
	for _, st := range states {
		csp := pageCSP
		switch st.page {
		case "signin":
			if st.view.Data.(signinData).Version != "" {
				csp += " https://github.com"
			}
		case "join":
			csp += "; script-src 'self'"
		case "choose":
			csp += " https://relay.example.test"
		}
		mux.Handle("GET /g/"+st.name, s.pageHeaders(csp, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.render(w, st.status, st.page, st.view)
		})))
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("serving %d page states at http://%s/", len(states), ln.Addr())
	t.Fatal(http.Serve(ln, mux))
}
