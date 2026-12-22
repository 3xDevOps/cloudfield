package sshd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/quota"
)

// Only a login's owner sets its usage limit, in person, to a multiple of 5
// from 5 to 100, and below 100 only on a Claude subscription login.
func TestAgentLoginUsageLimit(t *testing.T) {
	e := newLoginEnv(t)
	ctx := t.Context()
	set := func(member domain.MemberID, agent, id string, percent int) *protocol.Error {
		t.Helper()
		_, perr := e.call(t, member, protocol.MethodAgentLoginUsageLimit, protocol.AgentLoginUsageLimitParams{Agent: agent, LoginID: id, UsageLimit: &percent})
		return perr
	}
	refused := func(what string, perr *protocol.Error, code int, message string) {
		t.Helper()
		if perr == nil || perr.Code != code || perr.Message != message {
			t.Errorf("%s: %v; want code %d, %q", what, perr, code, message)
		}
	}
	if out, raw := e.list(t, e.member.ID); len(out.Logins) != 1 || out.Logins[0].UsageLimit != 100 {
		t.Fatalf("the only login: %s; want usage_limit 100", raw)
	}
	refused("the only login", set(e.member.ID, "claude", "default", 60), protocol.CodeInvalidParams, "you have only the default login; add a login first")
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	_, bo := addMember(t, e.testEnv, "Bo", domain.RoleCollaborator, false)
	if _, err := e.db.ShareAccount(ctx, e.member.ID, bo.ID); err != nil {
		t.Fatal(err)
	}
	e.seed(t, bo.ID, "lgn-bos0000000", "bos", "bo@work.example.test")

	for _, percent := range []int{5, 100, 60} {
		if perr := set(e.member.ID, "claude", "lgn-work000000", percent); perr != nil {
			t.Fatal(perr)
		}
		if out, raw := e.list(t, e.member.ID); out.Logins[0].UsageLimit != 100 || out.Logins[1].UsageLimit != percent || strings.Count(raw, `"usage_limit"`) != 2 {
			t.Fatalf("after setting work to %d: %s; want both logins' usage_limit", percent, raw)
		}
	}

	refused("Bo on Ada's login", set(bo.ID, "claude", "lgn-work000000", 100), protocol.CodeNotFound, `you have no login "lgn-work000000"`)
	refused("codex", set(e.member.ID, "codex", "default", 60), protocol.CodeInvalidParams, `only claude logins have a usage limit, not "codex"`)
	for _, percent := range []int{-5, 0, 4, 62, 101, 105} {
		refused("a value out of range", set(e.member.ID, "claude", "lgn-work000000", percent), protocol.CodeInvalidParams, "usage_limit is a percent from 5 to 100, in steps of 5")
	}
	for _, params := range []string{`{"agent":"claude","login_id":"lgn-work000000"}`, `{"agent":"claude","login_id":"lgn-work000000","usage_limit":null}`} {
		_, perr := e.srv.dispatch(ctx, e.member.ID, protocol.MethodAgentLoginUsageLimit, json.RawMessage(params))
		refused("no value", perr, protocol.CodeInvalidParams, "usage_limit is required: a percent from 5 to 100, in steps of 5")
	}
	params, err := json.Marshal(protocol.AgentLoginUsageLimitParams{Agent: "claude", LoginID: "lgn-work000000", UsageLimit: new(100)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodAgentLoginUsageLimit, params); err == nil {
		t.Error("the Assistant changed the limit")
	}
	if out, _ := e.list(t, e.member.ID); out.Logins[1].UsageLimit != 60 {
		t.Fatalf("after refused requests: %+v; want work's limit still 60", out.Logins[1])
	}

	refused("a default login not signed in", set(e.member.ID, "claude", "default", 60), protocol.CodeInvalidState,
		`login "default" has no Claude subscription sign-in Cloudfield can read, so it has no plan usage to limit; sign it in with a Claude subscription first`)
	if perr := set(e.member.ID, "claude", "default", 100); perr != nil {
		t.Errorf("100 on a default login not signed in: %v", perr)
	}
	for _, kind := range []string{memberhome.LoginConsole, memberhome.LoginAPIKey} {
		if err := e.logins.Settle(e.member.ID, "claude", "lgn-work000000", memberhome.LoginIdentity{Kind: kind}); err != nil {
			t.Fatal(err)
		}
		refused(kind, set(e.member.ID, "claude", "lgn-work000000", 60), protocol.CodeInvalidState, `login "work" is billed per use, so it has no plan usage to limit`)
	}
	if perr := set(e.member.ID, "claude", "lgn-work000000", 100); perr != nil {
		t.Fatalf("100 on a login now billed per use: %v", perr)
	}
	if out, _ := e.list(t, e.member.ID); out.Logins[1].UsageLimit != 100 {
		t.Fatalf("after setting it back: %+v", out.Logins[1])
	}
}

// A usage limit below 100 passes the login over whatever its credits, so the
// list gives no time at which a refusal of them ends.
func TestAUsageLimitHidesACreditsRefusal(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	work := domain.Account{Member: e.member.ID, Login: "lgn-work000000"}
	t.Cleanup(func() { fallback.ForgetRunOuts(e.member.ID, "claude") })
	if err := e.db.SetAgentLoginUsageCredits(t.Context(), e.member.ID, "claude", work.Login, true); err != nil {
		t.Fatal(err)
	}
	fallback.NoteRunOut(work, "claude", time.Now())
	for _, tc := range []struct {
		percent int
		refused bool
	}{{100, true}, {80, false}} {
		if err := e.db.SetAgentLoginUsageLimit(t.Context(), e.member.ID, "claude", work.Login, tc.percent); err != nil {
			t.Fatal(err)
		}
		if out, raw := e.list(t, e.member.ID); (out.Logins[1].CreditsRefusedUntil != nil) != tc.refused {
			t.Errorf("at a usage limit of %d: %s; want credits_refused_until %v", tc.percent, raw, tc.refused)
		}
	}
}

func TestUsageLimitChangeReleasesModelRefusal(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	work := domain.Account{Member: e.member.ID, Login: "lgn-work000000"}
	t.Cleanup(func() { fallback.ForgetRunOuts(e.member.ID, "claude") })
	if err := e.db.SetAgentLoginUsageCredits(t.Context(), work.Member, "claude", work.Login, true); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetAgentLoginUsageLimit(t.Context(), work.Member, "claude", work.Login, 80); err != nil {
		t.Fatal(err)
	}
	reset := time.Now().Add(96 * time.Hour)
	fallback.NoteModelRunOut(work, "fable", []quota.Provider{{Provider: "claude", Status: "ok", Windows: []quota.Window{{Model: "Fable", UsedPercent: 100, ResetsAt: &reset}}}}, time.Now())
	for _, percent := range []int{80, 100} {
		if _, err := e.call(t, work.Member, protocol.MethodAgentLoginUsageLimit, protocol.AgentLoginUsageLimitParams{Agent: "claude", LoginID: string(work.Login), UsageLimit: &percent}); err != nil {
			t.Fatal(err)
		}
		if held := len(fallback.ModelRefusals(work)) != 0; held != (percent == 80) {
			t.Fatalf("at %d%%, held = %v", percent, held)
		}
	}
}
