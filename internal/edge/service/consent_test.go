package edge

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

func hostedHarness(t *testing.T) *harness {
	t.Helper()
	return newHarness(t, func(cfg *Config, _ *fakeProvider) { cfg.RelayOrigin = "https://edge.cloudfield.ai" })
}

func TestConsentFromHostedSignIn(t *testing.T) {
	for _, tc := range []struct {
		name, version, origin string
		accepted              bool
	}{
		{"current", consentVersion, testSignin, true},
		{"stale page", "2026-12-24", testSignin, false},
		{"earlier revision on the same date", "2026-12-26", testSignin, false},
		{"before direct sandbox liability", "2026-12-26.2", testSignin, false},
		{"before free-service liability limit", "2026-12-26.3", testSignin, false},
		{"no notice", "", testSignin, false},
		{"no origin evidence", consentVersion, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := hostedHarness(t)
			h.setGitHubUser(1, "owner", "owner@example.test", true)
			b := h.browser(t)
			resp, _ := b.do(t, http.MethodPost, signinPath+"?next=%2Fdevices", url.Values{"agree": {tc.version}}, http.Header{"Origin": {tc.origin}})
			if resp.StatusCode != http.StatusSeeOther {
				t.Fatal(resp.Status)
			}
			code, state := h.provider.authorize(t, resp.Header.Get("Location"))
			resp, body := b.get(t, signinPath+"/callback?"+url.Values{"code": {code}, "state": {state}}.Encode())
			if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/devices" {
				t.Fatalf("return to devices: %s %s", resp.Status, body)
			}
			if got := sessionVisitor(t, h, b).AcceptedVersion; (got == consentVersion) != tc.accepted {
				t.Errorf("accepted version = %q", got)
			}
			resp, body = b.get(t, "/devices")
			if resp.StatusCode != http.StatusOK || strings.Contains(body, `action="/consent"`) == tc.accepted {
				t.Fatalf("wrong page after sign-in: %s %s", resp.Status, body)
			}
		})
	}
}

func TestConsentRequiresSuccessfulSignInFromTheSameBrowser(t *testing.T) {
	h := hostedHarness(t)
	h.setGitHubUser(1, "owner", "owner@example.test", true)
	b := h.browser(t)
	form := url.Values{"agree": {consentVersion}}
	if resp, _ := b.do(t, http.MethodPost, signinPath, form, http.Header{"Sec-Fetch-Site": {"cross-site"}}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site sign-in: %s", resp.Status)
	}
	resp, _ := b.do(t, http.MethodPost, signinPath, form, http.Header{"Sec-Fetch-Site": {"same-origin"}})
	_, state := h.provider.authorize(t, resp.Header.Get("Location"))
	if resp, _ = b.get(t, signinPath+"/callback?error=access_denied&state="+state); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("denied GitHub sign-in: %s", resp.Status)
	}
	// A later direct sign-in must not inherit an abandoned agreement, even
	// when the same account signs in or the URL contains the version.
	resp, _ = b.get(t, signinPath+"?agree="+consentVersion)
	code, state := h.provider.authorize(t, resp.Header.Get("Location"))
	b.get(t, signinPath+"/callback?"+url.Values{"code": {code}, "state": {state}}.Encode())
	if got := sessionVisitor(t, h, b).AcceptedVersion; got != "" {
		t.Fatalf("agreement recorded after canceled sign-in: %q", got)
	}
}

func TestConsentNotRequiredForSignedOutAccountDeletion(t *testing.T) {
	h := hostedHarness(t)
	h.setGitHubUser(1, "owner", "owner@example.test", true)
	b := h.browser(t)
	resp, _ := b.get(t, "/account")
	_, page := b.get(t, resp.Header.Get("Location"))
	if strings.Contains(page, `name="agree"`) || !strings.Contains(page, `href="/signin/github?next=%2Faccount"`) || !strings.Contains(page, `href="https://cloudfield.ai/privacy"`) {
		t.Fatalf("account-only sign-in: %s", page)
	}
	resp, _ = b.get(t, signinPath+"?next=%2Faccount")
	code, state := h.provider.authorize(t, resp.Header.Get("Location"))
	resp, _ = b.get(t, signinPath+"/callback?"+url.Values{"code": {code}, "state": {state}}.Encode())
	if resp.Header.Get("Location") != "/account" || sessionVisitor(t, h, b).AcceptedVersion != "" {
		t.Fatal("account-only sign-in should return to account without accepting terms")
	}
	if resp, page := b.post(t, "/account/delete", url.Values{"confirm": {"owner"}}); resp.StatusCode != http.StatusOK || !strings.Contains(page, "The account is deleted.") {
		t.Fatalf("delete from account-only sign-in: %s %s", resp.Status, page)
	}
}

func TestConsentBindsGitHubAccount(t *testing.T) {
	h := hostedHarness(t)
	// Direct OAuth, without ever fetching the sign-in page.
	b := signedInBrowser(t, h)
	next := edgeproto.PathMCPChoose + "?state=opaque%2Bstate&client_id=connector"
	resp, page := b.get(t, next)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("consent: %s %s", resp.Status, page)
	}
	for _, want := range []string{`href="https://cloudfield.ai/terms"`, `href="https://cloudfield.ai/acceptable-use"`, `name="agree" value="` + consentVersion + `">I agree and continue`, `name="next" value="` + html.EscapeString(next) + `"`, `action="/signout"`, `href="/account"`} {
		if !strings.Contains(page, want) {
			t.Errorf("consent lacks %q: %s", want, page)
		}
	}
	form := url.Values{"agree": {consentVersion}, "next": {next}}
	if resp, _ := b.do(t, http.MethodPost, "/consent", form, nil); resp.StatusCode != http.StatusForbidden {
		t.Errorf("agreement without CSRF: %s", resp.Status)
	}
	for _, version := range []string{"", "2026-10-01", "2026-12-24", "2026-12-26", "2026-12-26.2", "2026-12-26.3"} {
		if resp, _ := b.post(t, "/consent?agree="+consentVersion, url.Values{"agree": {version}}); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("agreement to %q: %s", version, resp.Status)
		}
	}
	start := startDevice(t, h)
	approve := url.Values{"user_code": {start.UserCode}, "decision": {"approve"}}
	if resp, _ := b.post(t, "/device/confirm", approve); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("approved without agreement: %s", resp.Status)
	}
	if _, _, msg := pollDevice(t, h, start.DeviceCode); msg != edgeproto.DevicePending {
		t.Fatalf("pending authorization changed: %s", msg)
	}
	other := signedInBrowser(t, h)
	if resp, body := b.post(t, "/consent", form); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != next {
		t.Fatalf("agreement: %s next=%q %s", resp.Status, resp.Header.Get("Location"), body)
	}
	if resp, body := other.post(t, "/device/confirm", approve); resp.StatusCode != http.StatusOK || !strings.Contains(body, "is signed in") {
		t.Fatalf("same account: %s %s", resp.Status, body)
	}
	h.setGitHubUser(2, "other", "other@example.test", true)
	other.signIn(t)
	if _, body := other.get(t, "/servers"); !strings.Contains(body, `action="/consent"`) {
		t.Fatal("a different account inherited the agreement")
	}
	if resp, _ := other.do(t, http.MethodPost, "/consent", form, nil); resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-session agreement: %s", resp.Status)
	}
	form.Set("next", "//other.example/")
	if resp, _ := other.post(t, "/consent", form); resp.Header.Get("Location") != "/servers" {
		t.Errorf("unsafe redirect: %q", resp.Header.Get("Location"))
	}
}

func TestConsentUpgradeGatesBrowserNotDevice(t *testing.T) {
	h := hostedHarness(t)
	b := signedInBrowser(t, h)
	v := sessionVisitor(t, h, b)
	if err := h.svc.store.AcceptTerms(t.Context(), v.ID, "2026-12-26.3", h.clock.Now()); err != nil {
		t.Fatal(err)
	}
	// An already approved authorization can still be redeemed and used.
	start := startDevice(t, h)
	code, ok := normalizeUserCode(start.UserCode)
	if !ok {
		t.Fatal("invalid user code")
	}
	if err := h.svc.store.DecideDeviceAuth(t.Context(), edgeproto.HashToken(code), v.AccountID, true, h.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if _, page := b.get(t, "/servers"); !strings.Contains(page, `action="/consent"`) {
		t.Fatal("old agreement let browser continue")
	}
	tok, status, msg := pollDevice(t, h, start.DeviceCode)
	if status != http.StatusOK {
		t.Fatalf("approved device: %d %s", status, msg)
	}
	if status, msg := h.apiCall(t, http.MethodGet, edgeproto.PathServers, tok.Token, nil, nil); status != http.StatusOK {
		t.Fatalf("device with older agreement: %d %s", status, msg)
	}
}

func TestConsentNotNeededToLeave(t *testing.T) {
	h := hostedHarness(t)
	b := signedInBrowser(t, h)
	if resp, _ := b.post(t, "/signout", url.Values{}); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/signin" {
		t.Fatalf("sign out: %s", resp.Status)
	}
	b.signIn(t)
	if _, page := b.get(t, "/account"); !strings.Contains(page, `action="/account/delete"`) {
		t.Fatalf("no deletion option: %s", page)
	}
	if resp, page := b.post(t, "/account/delete", url.Values{"confirm": {"owner"}}); resp.StatusCode != http.StatusOK || !strings.Contains(page, "The account is deleted.") {
		t.Fatalf("delete: %s %s", resp.Status, page)
	}
}

func TestConsentOrigins(t *testing.T) {
	for _, origin := range []string{"https://auth.cloudfield.ai", "https://AUTH.cloudfield.ai:443", testSignin} {
		t.Run(origin, func(t *testing.T) {
			h := newHarness(t, func(cfg *Config, _ *fakeProvider) { cfg.SigninOrigin = origin })
			h.setGitHubUser(1, "owner", "owner@example.test", true)
			b := h.browser(t)
			b.origin = origin
			b.signIn(t)
			resp, page := b.get(t, "/device")
			if resp.StatusCode != http.StatusOK || strings.Contains(page, `action="/consent"`) != (origin != testSignin) {
				t.Fatalf("wrong agreement for %s: %s %s", origin, resp.Status, page)
			}
			if origin == testSignin {
				if resp, _ := b.post(t, "/consent", url.Values{"agree": {consentVersion}}); resp.StatusCode != http.StatusNotFound {
					t.Errorf("self-operated edge accepted Cloudfield agreement: %s", resp.Status)
				}
			}
		})
	}
}
