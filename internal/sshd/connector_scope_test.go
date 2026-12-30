package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func TestConnectorListOnlyShowsPublicScopes(t *testing.T) {
	scopes := []string{ConnectorScopeRead, protocol.ConnectorControlV2, ConnectorScopeWrite, ConnectorScopeControl, protocol.ConnectorControlV3, "private"}
	c := &store.Connector{Scopes: slices.Clone(scopes)}
	if got := connectorToWire(c).Scopes; !slices.Equal(got, []string{"read", "write", "control"}) || !slices.Equal(c.Scopes, scopes) {
		t.Fatalf("listed scopes %v, stored scopes %v", got, c.Scopes)
	}
}

func TestConnectorMethodScopesNameRegisteredMethods(t *testing.T) {
	for method := range connectorMethodScopes {
		if _, ok := methodHandlers[method]; !ok {
			t.Errorf("connectorMethodScopes lists %s, which no handler serves", method)
		}
	}
}

// A connector granted an op's scope, and read, can make every call the op
// declares: the server admits each method under read or under that scope.
// Write and control are separate boxes, so a control op cannot lean on
// write. An assistant read no connector may call is declared only by an
// op that calls it on the assistant's surface alone.
func TestOpsMethodsFitTheirConnectorScope(t *testing.T) {
	for _, o := range ops.Ops {
		if o.Scope == "" {
			continue
		}
		for _, method := range slices.Concat(o.Methods, o.ConnectorMethods) {
			if assistantReads[method] && o.Access {
				continue
			}
			scopes, ok := connectorMethodScopes[method]
			if !ok {
				t.Errorf("%s calls %s, which the server refuses to every connector", o.Name, method)
				continue
			}
			if !slices.Contains(scopes, ConnectorScopeRead) && !slices.Contains(scopes, string(o.Scope)) {
				t.Errorf("%s (scope %s) calls %s, which needs %v", o.Name, o.Scope, method, scopes)
			}
		}
	}
}

// A connector calls a method only under the scope connectorMethodScopes
// gives it, and no unlisted method at all; the dashboard, the CLI and the
// assistant act with the member's role alone.
func TestConnectorScopesGateEachMethod(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.runs.reviewFrom = e.store
	ctx := context.Background()
	run := json.RawMessage(`{"run_id":"` + string(e.run.ID) + `"}`)
	ready := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "reported", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, ready); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.store.SetRunReview(ctx, ready.ID, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	review := func(id domain.RunID, action string) json.RawMessage {
		return json.RawMessage(`{"run_id":"` + string(id) + `","action":"` + action + `"}`)
	}
	read := []string{ConnectorScopeRead}
	write := []string{ConnectorScopeRead, ConnectorScopeWrite}
	all := []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}
	connector := func(scopes []string) *Local {
		return e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", scopes)
	}
	for _, tc := range []struct {
		name   string
		caller *Local
		method string
		params json.RawMessage
		denied string
	}{
		{"read scope reads", connector(read), protocol.MethodRunGet, run, ""},
		{"read scope cannot write", connector(read), protocol.MethodRunPause, run,
			"run.pause needs the write scope, which ChatGPT connector con-test was not granted; select Reconnect next to it in Settings → Connections → MCP connectors and check Launch and message on the consent page"},
		{"read scope cannot launch", connector(read), protocol.MethodRunLaunch, json.RawMessage(`{}`), "run.launch needs the write scope"},
		{"read scope cannot stop", connector(read), protocol.MethodRunKill, run, "run.kill needs the control scope"},
		{"write scope writes", connector(write), protocol.MethodRunPause, run, ""},
		{"write scope cannot stop", connector(write), protocol.MethodRunKill, run, "run.kill needs the control scope, which ChatGPT connector con-test was not granted"},
		{"write scope cannot merge", connector(write), protocol.MethodRunPRMerge, run, "run.pr.merge needs the control scope"},
		{"earlier control grant", connector(all), protocol.MethodRunGitPush, run, "run.git.push needs the control scope"},
		{"read scope cannot push", connector(read), protocol.MethodRunGitPush, run, "run.git.push needs the control scope"},
		{"write scope cannot push", connector(write), protocol.MethodRunGitPush, run, "run.git.push needs the control scope"},
		{"control scope cannot list remotes", connector(all), protocol.MethodRunGitStatus, run, "run.git.status: ChatGPT connector con-test cannot call this method"},
		{"control scope stops", connector(all), protocol.MethodRunKill, run, ""},
		{"unlisted audit history", connector(all), protocol.MethodAuditList, nil, "audit.list: ChatGPT connector con-test cannot call this method"},
		{"write scope cannot complete a live session", connector(write), protocol.MethodRunReview, review(e.run.ID, protocol.RunReviewComplete),
			"run.review complete of a session with no reported success awaiting review needs the control scope"},
		{"write scope puts a review off", connector(write), protocol.MethodRunReview, review(e.run.ID, protocol.RunReviewLater), ""},
		{"write scope says a success is not finished", connector(write), protocol.MethodRunReview, review(e.run.ID, protocol.RunReviewNotYet), ""},
		{"write scope completes a reported success", connector(write), protocol.MethodRunReview, review(ready.ID, protocol.RunReviewComplete), ""},
		{"control scope completes a live session", connector(all), protocol.MethodRunReview, review(e.run.ID, protocol.RunReviewComplete), ""},
		{"read scope reads a room", connector(read), protocol.MethodRunRoomList,
			json.RawMessage(`{"workspace_id":"` + string(e.ws.ID) + `","run_id":"` + string(e.run.ID) + `"}`), ""},
		{"read scope lists members", connector(read), protocol.MethodMemberList, json.RawMessage(`{}`), ""},
		{"write scope protects", connector(write), protocol.MethodRunProtect, json.RawMessage(`{"run_id":"` + string(e.run.ID) + `","protected":false}`), ""},
		{"read scope cannot protect", connector(read), protocol.MethodRunProtect, run, "run.protect needs the write scope"},
		{"read scope cannot archive", connector(read), protocol.MethodRunArchive, run, "run.archive needs the write scope"},
		{"read scope cannot add memory", connector(read), protocol.MethodMemoryAdd, json.RawMessage(`{}`), "memory.add needs the write scope"},
		{"read scope cannot pin", connector(read), protocol.MethodMemoryPin, json.RawMessage(`{}`), "memory.pin needs the write scope"},
		{"read scope cannot unpin", connector(read), protocol.MethodMemoryUnpin, json.RawMessage(`{}`), "memory.unpin needs the write scope"},
		{"read scope cannot watch", connector(read), protocol.MethodWatchCreate, json.RawMessage(`{}`), "watch.create needs the write scope"},
		{"read scope cannot change a watch", connector(read), protocol.MethodWatchUpdate, json.RawMessage(`{}`), "watch.update needs the write scope"},
		{"read scope cannot delete a watch", connector(read), protocol.MethodWatchDelete, json.RawMessage(`{}`), "watch.delete needs the write scope"},
		{"no scope sets notification preferences", connector(all), protocol.MethodNotifyPrefsSet, json.RawMessage(`{}`), "notify.prefs.set: ChatGPT connector con-test cannot call this method"},
		{"write scope cannot switch mode", connector(write), protocol.MethodRunModeSwitch, run, "run.mode.switch needs the control scope"},
		{"no scope switches agents", connector(all), protocol.MethodRunHarnessSwitch, run, "run.harness.switch: ChatGPT connector con-test cannot call this method"},
		{"write scope cannot hand off", connector(write), protocol.MethodRunHandoff, run, "run.handoff needs the control scope"},
		{"unlisted method", connector(all), protocol.MethodMemberRole, json.RawMessage(`{}`),
			"member.role: ChatGPT connector con-test cannot call this method; no connector can, so use the Cloudfield app or the cloudfield CLI"},
		{"dashboard is unscoped", e.srv.Local(e.member.ID), protocol.MethodMemberList, nil, ""},
		{"dashboard stops", e.srv.Local(e.member.ID), protocol.MethodRunKill, run, ""},
		{"assistant is unscoped", e.srv.AssistantLocal(e.member.ID), protocol.MethodRunKill, run, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, perr := tc.caller.Call(ctx, tc.method, tc.params)
			if tc.denied == "" {
				if perr != nil {
					t.Fatalf("%s = %v, want success", tc.method, perr)
				}
				return
			}
			if perr == nil || perr.Code != protocol.CodeDenied || !strings.HasPrefix(perr.Message, tc.denied) {
				t.Fatalf("%s = %v, want CodeDenied %q", tc.method, perr, tc.denied)
			}
		})
	}
}

// A connector answers a permission request only under control and a
// question only under write, so either scope reaches run.input.respond.
func TestConnectorAnswerNeedsTheRequestsScope(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {
		{ID: "perm", Kind: acphost.RequestPermission, Status: acphost.RequestPending},
		{ID: "ask", Kind: acphost.RequestQuestion, Status: acphost.RequestPending},
	}}
	connector := func(scopes ...string) *Local {
		return e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", append([]string{ConnectorScopeRead}, scopes...))
	}
	for _, tc := range []struct {
		name    string
		caller  *Local
		request string
		denied  string
	}{
		{"read cannot answer", connector(), "ask", "run.input.respond needs the write or control scope"},
		{"write answers a question", connector(ConnectorScopeWrite), "ask", ""},
		{"write cannot decide a permission", connector(ConnectorScopeWrite), "perm",
			"run.input.respond needs the control scope, which ChatGPT connector con-test was not granted; select Reconnect next to it in Settings → Connections → MCP connectors and check Stop and approve on the consent page"},
		{"control decides a permission", connector(ConnectorScopeControl), "perm", ""},
		{"control cannot answer a question", connector(ConnectorScopeControl), "ask", "run.input.respond needs the write scope"},
		{"dashboard decides a permission", e.srv.Local(e.member.ID), "perm", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: tc.request, OptionID: "allow"})
			_, perr := tc.caller.Call(t.Context(), protocol.MethodRunInputRespond, params)
			switch {
			case tc.denied == "" && perr != nil:
				t.Fatalf("respond = %v", perr)
			case tc.denied != "" && (perr == nil || perr.Code != protocol.CodeDenied || !strings.HasPrefix(perr.Message, tc.denied)):
				t.Fatalf("respond = %v, want CodeDenied %q", perr, tc.denied)
			}
		})
	}
}

// A session that sleeps holds its request on an agent the server may not be
// attached to: the scope an answer needs is read once the session is settled.
func TestConnectorAnswerToASleepingSessionNeedsTheRequestsScope(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.onSettle = func() {
		e.runs.mu.Lock()
		defer e.runs.mu.Unlock()
		e.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {{ID: "perm", Kind: acphost.RequestPermission, Status: acphost.RequestPending}}}
	}
	params, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: "perm", OptionID: "allow"})
	answers := func() (n int) {
		e.runs.mu.Lock()
		defer e.runs.mu.Unlock()
		for _, call := range e.runs.calls {
			if strings.HasPrefix(call, "acp.answer:") {
				n++
			}
		}
		return n
	}
	for _, tc := range []struct {
		scope   string
		answers int
	}{{ConnectorScopeWrite, 0}, {ConnectorScopeControl, 1}} {
		e.runs.mu.Lock()
		e.runs.acpPending = nil
		e.runs.mu.Unlock()
		caller := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, tc.scope})
		_, perr := caller.Call(t.Context(), protocol.MethodRunInputRespond, params)
		if denied := perr != nil && perr.Code == protocol.CodeDenied; denied != (tc.answers == 0) || answers() != tc.answers {
			t.Fatalf("a %s connector's answer to the sleeping session's permission request: %v, %d delivered; want %d", tc.scope, perr, answers(), tc.answers)
		}
	}
}

// After a restart or a wake the agent sends its unanswered requests again a
// moment after its session is attached. The scope an answer needs is that
// of the request once it is there, and both for a request the agent does
// not hold.
func TestConnectorAnswerWaitsForTheRequestItsAgentSendsAgain(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpReplayed = map[domain.RunID][]acphost.Request{run.ID: {{ID: "perm", Kind: acphost.RequestPermission, Status: acphost.RequestPending}}}
	answers := func() (n int) {
		e.runs.mu.Lock()
		defer e.runs.mu.Unlock()
		for _, call := range e.runs.calls {
			if strings.HasPrefix(call, "acp.answer:") {
				n++
			}
		}
		return n
	}
	for _, tc := range []struct {
		name, request string
		scopes        []string
		answers       int
	}{
		{"write, a permission request not sent again yet", "perm", []string{ConnectorScopeWrite}, 0},
		{"write, a request the agent does not hold", "gone", []string{ConnectorScopeWrite}, 0},
		{"control, a request the agent does not hold", "gone", []string{ConnectorScopeControl}, 0},
		{"control, the permission request", "perm", []string{ConnectorScopeControl}, 1},
		{"both, a request the agent does not hold", "gone", []string{ConnectorScopeWrite, ConnectorScopeControl}, 2},
	} {
		caller := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", append([]string{ConnectorScopeRead}, tc.scopes...))
		params, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(run.ID), RequestID: tc.request, OptionID: "allow"})
		before := answers()
		_, perr := caller.Call(t.Context(), protocol.MethodRunInputRespond, params)
		if denied := perr != nil && perr.Code == protocol.CodeDenied; denied == (answers() > before) || answers() != tc.answers {
			t.Fatalf("%s: %v, %d answers handed on in all; want %d", tc.name, perr, answers(), tc.answers)
		}
	}
}

func TestAuditRecordsConnectorWritesForTheirMemberAndAdmins(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	_, bo := addMember(t, e, "Bo", domain.RoleCollaborator, false)
	_, cy := addMember(t, e, "Cy", domain.RoleCollaborator, false)
	run := json.RawMessage(`{"run_id":"` + string(e.run.ID) + `"}`)
	boConnector := e.srv.ConnectorLocal(ConnectorGrant{Member: bo.ID}, "con-bo", "Claude", []string{ConnectorScopeRead})
	adaConnector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-ada", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite})

	if _, perr := boConnector.Call(ctx, protocol.MethodRunGet, run); perr != nil {
		t.Fatalf("run.get: %v", perr)
	}
	if _, perr := boConnector.Call(ctx, protocol.MethodRunKill, run); perr == nil {
		t.Fatal("run.kill through a read-scoped connector succeeded")
	}
	if _, perr := adaConnector.Call(ctx, protocol.MethodRunInject,
		json.RawMessage(`{"run_id":"`+string(e.run.ID)+`","message":"secret plan","idempotency_key":"k1"}`)); perr != nil {
		t.Fatalf("run.inject: %v", perr)
	}
	if _, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodRunPause, run); perr != nil {
		t.Fatalf("dashboard run.pause: %v", perr)
	}
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodRunResume, run); perr != nil {
		t.Fatalf("assistant run.resume: %v", perr)
	}
	if _, perr := e.srv.Local(bo.ID).Call(ctx, protocol.MethodPermissionPromptsSet, repoParams(t, protocol.PermissionPromptsSetParams{State: protocol.PermissionPromptsAsk, Was: protocol.PermissionPromptsAllow, Client: protocol.ClientDashboard})); perr != nil {
		t.Fatalf("permission prompts: %v", perr)
	}

	list := func(l *Local, params string) protocol.AuditListResult {
		t.Helper()
		raw, perr := l.Call(ctx, protocol.MethodAuditList, json.RawMessage(params))
		if perr != nil {
			t.Fatalf("audit.list %s: %v", params, perr)
		}
		var out protocol.AuditListResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	type row struct{ member, via, connector, method, target, outcome string }
	rows := func(res protocol.AuditListResult) []row {
		var out []row
		for _, e := range res.Entries {
			out = append(out, row{e.MemberID, e.Via, e.ConnectorID, e.Method, e.Target, e.Outcome})
		}
		return out
	}
	runID := string(e.run.ID)
	wantAll := []row{
		{string(bo.ID), ViaDashboard, "", protocol.MethodPermissionPromptsSet, protocol.PermissionPromptsAsk, "ok"},
		{string(e.member.ID), ViaAssistant, "", protocol.MethodRunResume, runID, "ok"},
		{string(e.member.ID), ViaConnector, "con-ada", protocol.MethodRunInject, runID, "ok"},
		{string(bo.ID), ViaConnector, "con-bo", protocol.MethodRunKill, runID, "error"},
	}
	// A workspace admin sees the session writes but not Bo's personal setting.
	if got := rows(list(e.srv.Local(e.member.ID), `{}`)); !slices.Equal(got, wantAll[1:]) {
		t.Fatalf("workspace audit.list = %+v, want %+v", got, wantAll[1:])
	}
	asSuperAdmin(t, e)
	if got := rows(list(e.srv.Local(e.member.ID), `{}`)); !slices.Equal(got, wantAll) {
		t.Fatalf("admin audit.list = %+v, want %+v", got, wantAll)
	}
	if got, want := rows(list(e.srv.Local(bo.ID), `{}`)), []row{wantAll[0], wantAll[3]}; !slices.Equal(got, want) {
		t.Fatalf("bo's audit.list = %+v, want only bo's %+v", got, want)
	}
	if got := list(e.srv.Local(cy.ID), `{}`); len(got.Entries) != 0 {
		t.Fatalf("cy's audit.list = %+v, want none of bo's or ada's entries", got.Entries)
	}
	if got, want := rows(list(e.srv.Local(e.member.ID), `{"connector_id":"con-ada"}`)), wantAll[2:3]; !slices.Equal(got, want) {
		t.Fatalf("audit.list for con-ada = %+v, want %+v", got, want)
	}
	page := list(e.srv.Local(e.member.ID), `{"limit":3}`)
	if !slices.Equal(rows(page), wantAll[:3]) || page.NextBefore == 0 {
		t.Fatalf("first page = %+v next_before %d", rows(page), page.NextBefore)
	}
	rest := list(e.srv.Local(e.member.ID), `{"limit":3,"before":`+strconv.FormatInt(page.NextBefore, 10)+`}`)
	if !slices.Equal(rows(rest), wantAll[3:]) || rest.NextBefore != 0 {
		t.Fatalf("second page = %+v next_before %d", rows(rest), rest.NextBefore)
	}
	raw, _ := json.Marshal(list(e.srv.Local(e.member.ID), `{}`))
	if strings.Contains(string(raw), "secret plan") {
		t.Fatalf("audit entries hold a message body: %s", raw)
	}
	if _, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodAuditList, json.RawMessage(`{"limit":201}`)); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("audit.list limit 201 = %v, want invalid params", perr)
	}
}

// Removing a member records the removal and the deletion of each of the
// member's connectors, which the connector filter finds.
func TestAuditRecordsConnectorsRemovedWithTheirMember(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	ctx := context.Background()
	_, bo := addMember(t, e, "Bo", domain.RoleCollaborator, false)
	now := time.Now()
	conn := &store.Connector{Member: bo.ID, ClientID: "client", ClientName: "Claude", RedirectHost: "claude.ai", Resource: "https://cloudfield.test/mcp",
		Scopes: []string{ConnectorScopeRead}, CreatedAt: time.Now()}
	if err := e.store.(store.ConnectorStore).CreateConnector(ctx, conn, store.ConnectorTokens{Access: "a", AccessExpiresAt: now.Add(time.Hour),
		Refresh: "r", RefreshExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	admin := e.srv.Local(e.member.ID)
	if _, perr := admin.Call(ctx, protocol.MethodMemberRemove, json.RawMessage(`{"member_id":"`+string(bo.ID)+`"}`)); perr != nil {
		t.Fatalf("member.remove: %v", perr)
	}
	asSuperAdmin(t, e)
	var got []string
	for _, params := range []string{`{"limit":2}`, `{"connector_id":"` + conn.ID + `"}`} {
		raw, perr := admin.Call(ctx, protocol.MethodAuditList, json.RawMessage(params))
		if perr != nil {
			t.Fatal(perr)
		}
		var res protocol.AuditListResult
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatal(err)
		}
		for _, a := range res.Entries {
			got = append(got, strings.Join([]string{a.MemberID, a.Via, a.ConnectorID, a.Method, a.Target, a.Outcome}, " "))
		}
	}
	removed := strings.Join([]string{string(bo.ID), ViaConnector, conn.ID, MethodConnectorRemoved, conn.ID, "ok"}, " ")
	want := []string{
		strings.Join([]string{string(e.member.ID), ViaDashboard, "", protocol.MethodMemberRemove, string(bo.ID), "ok"}, " "),
		removed,
		removed,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("audit.list = %q, want %q", got, want)
	}
}

// A connector without control asks the scheduler to complete a run only if
// its reported success awaits review, so the scheduler judges the state it
// acts on; a connector with control and the dashboard ask without that
// limit.
func TestConnectorReviewLimitReachesTheScheduler(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	params := json.RawMessage(`{"run_id":"` + string(e.run.ID) + `","action":"complete"}`)
	for _, tc := range []struct {
		caller *Local
		want   string
	}{
		{e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite}), ":true"},
		{e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeWrite, ConnectorScopeControl}), ":false"},
		{e.srv.Local(e.member.ID), ":false"},
	} {
		before := len(e.runs.Calls())
		_, _ = tc.caller.Call(ctx, protocol.MethodRunReview, params)
		calls := e.runs.Calls()
		if len(calls) != before+1 || !strings.HasPrefix(calls[before], "review:"+string(e.run.ID)) || !strings.HasSuffix(calls[before], tc.want) {
			t.Fatalf("run.review reached the scheduler as %v, want one review ending %s", calls[before:], tc.want)
		}
	}
}

// An entry names the object a write returned and the workspace of the run
// it acted on, and only a call that changed something is a security entry.
func TestAuditNamesTargetsAndKeepsOnlyChangesSecure(t *testing.T) {
	t.Parallel()
	e, _, _ := newMemoryEnv(t)
	ctx := context.Background()
	_, cy := addMember(t, e, "Cy", domain.RoleCollaborator, false)
	ada := e.srv.Local(e.member.ID)
	assistant := e.srv.AssistantLocal(e.member.ID)
	if _, perr := assistant.Call(ctx, protocol.MethodRunPause, json.RawMessage(`{"run_id":"`+string(e.run.ID)+`"}`)); perr != nil {
		t.Fatalf("run.pause: %v", perr)
	}
	raw, perr := assistant.Call(ctx, protocol.MethodMemoryAdd, json.RawMessage(`{"workspace_id":"`+string(e.ws.ID)+`","kind":"gotcha","text":"Flaky on CI."}`))
	if perr != nil {
		t.Fatalf("memory.add: %v", perr)
	}
	var added protocol.MemoryAddResult
	if err := json.Unmarshal(raw, &added); err != nil {
		t.Fatal(err)
	}
	if _, perr = assistant.Call(ctx, protocol.MethodMemoryPin, json.RawMessage(`{"workspace_id":"`+string(e.ws.ID)+`","id":"`+added.Item.ID+`"}`)); perr != nil {
		t.Fatalf("memory.pin: %v", perr)
	}
	asSuperAdmin(t, e)
	for _, role := range []domain.Role{domain.RoleCollaborator, domain.RoleViewer, domain.RoleViewer, domain.RoleCollaborator} {
		if _, perr = ada.Call(ctx, protocol.MethodMemberRole, repoParams(t, protocol.MemberRoleParams{MemberID: string(cy.ID), Role: string(role)})); perr != nil {
			t.Fatalf("set role %s: %v", role, perr)
		}
	}
	entries, err := e.store.(store.AuditStore).ListAudit(ctx, store.AuditQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range entries {
		got = append(got, strings.Join([]string{a.Method, a.Target, a.WorkspaceID, strconv.FormatBool(a.Security)}, " "))
	}
	ws, cyID := string(e.ws.ID), string(cy.ID)
	want := []string{
		protocol.MethodMemberRole + " " + cyID + "  true",
		protocol.MethodMemberRole + " " + cyID + "  false",
		protocol.MethodMemberRole + " " + cyID + "  true",
		protocol.MethodMemberRole + " " + cyID + "  false",
		protocol.MethodMemoryPin + " " + added.Item.ID + " " + ws + " false",
		protocol.MethodMemoryAdd + " " + added.Item.ID + " " + ws + " false",
		protocol.MethodRunPause + " " + string(e.run.ID) + " " + ws + " false",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("audit = %q, want %q", got, want)
	}
}

// memberLookupFails is a store that cannot read members while failing is
// set.
type memberLookupFails struct {
	storetest.Unscoped
	failing *atomic.Bool
}

func (m memberLookupFails) GetMember(ctx context.Context, id domain.MemberID) (*domain.Member, error) {
	if m.failing.Load() {
		return nil, errors.New("database is locked in this test")
	}
	return m.Unscoped.GetMember(ctx, id)
}

// CheckConnectorGrant tells a grant it refuses for good, whose member or
// device is gone, from a failure to check it, which trying again can cure.
func TestCheckConnectorGrantTellsARefusalFromAFailure(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var failing atomic.Bool
	e := newTestEnv(t, func(c *Config) {
		c.Store = memberLookupFails{Unscoped: c.Store.(storetest.Unscoped), failing: &failing}
	})
	for name, g := range map[string]ConnectorGrant{
		"a removed member": {Member: "mem-gone-test"},
		"a removed device": {Member: e.member.ID, Device: "dev-gone-test"},
	} {
		if err := e.srv.CheckConnectorGrant(ctx, g); !errors.As(err, new(GrantRefused)) {
			t.Errorf("a grant of %s = %v, want GrantRefused", name, err)
		}
	}
	failing.Store(true)
	if err := e.srv.CheckConnectorGrant(ctx, ConnectorGrant{Member: e.member.ID}); err == nil || errors.As(err, new(GrantRefused)) || !strings.Contains(err.Error(), "database is locked") {
		t.Fatalf("a grant the store cannot check = %v, want the store's error, not a refusal", err)
	}
}
