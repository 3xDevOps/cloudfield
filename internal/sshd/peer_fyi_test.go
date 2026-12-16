package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant"
	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestPeerBriefTeamUpdatesCountOnly(t *testing.T) {
	e := newAssistantMemoryEnv(t, true)
	member := e.member.ID
	dev := previewDevice(t, e, member)
	id := connIdentity{member: member, device: dev}
	ctx := context.WithValue(t.Context(), connIdentityKey{}, id)
	service := func(wake bool) {
		svc := assistant.New(assistant.Config{Dir: t.TempDir(), Store: e.db, Host: noHost{}, Wake: wake,
			Caller: func(m domain.MemberID) tools.Caller { return e.srv.AssistantLocal(m) }})
		t.Cleanup(func() { _ = svc.Close() })
		e.srv.cfg.Services.Assistant = svc
	}
	service(true)
	seen := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if err := e.db.SetAssistantBriefSeen(ctx, member, seen); err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`{"v":1}`)
	check := func(c context.Context, extra string) {
		t.Helper()
		got, perr := e.srv.assistantBrief(c, member, raw)
		if perr != nil {
			count := e.srv.cfg.PeerCountFYI
			e.srv.cfg.PeerCountFYI = nil
			_, off := e.srv.assistantBrief(c, member, raw)
			e.srv.cfg.PeerCountFYI = count
			if extra != "" || !sameError(perr, off) {
				t.Fatal(perr)
			}
			return
		}
		data, err := json.Marshal(got)
		want := `{"v":1,"since":"` + seen.Format(time.RFC3339) + `","finished":0,"waiting":0,"at_limit":0,` + extra +
			`"lists":{"at_limit":{"page":"sessions"},"finished":{"page":"timeline"},"waiting":{"page":"needs-you"}}}`
		if err != nil || string(data) != want {
			t.Fatalf("brief = %s, %v, want %s", data, err, want)
		}
	}
	check(ctx, "")
	calls, open := 0, 3
	var countErr error
	e.srv.cfg.PeerCountFYI = func(c context.Context, m domain.MemberID) (int, error) {
		calls++
		if deadline, ok := c.Deadline(); !ok || time.Until(deadline) > 250*time.Millisecond || m != member {
			t.Fatalf("count for %q, deadline %v", m, deadline)
		}
		return open, countErr
	}
	for _, caller := range []context.Context{
		t.Context(), context.WithValue(t.Context(), tailnetNodeKey{}, "node"),
		context.WithValue(ctx, assistantCallKey{}, true), domain.WithVia(ctx, "connector"),
		context.WithValue(ctx, connIdentityKey{}, connIdentity{member: member, device: dev, connector: "app"}),
		context.WithValue(ctx, connIdentityKey{}, connIdentity{member: member, device: dev, connectorClient: "app"}),
		context.WithValue(ctx, connIdentityKey{}, connIdentity{member: member, device: dev, edgeSignIn: true}),
		context.WithValue(ctx, connIdentityKey{}, connIdentity{member: "other", device: dev}),
		context.WithValue(ctx, connIdentityKey{}, connIdentity{member: member, device: "other"}),
	} {
		check(caller, "")
	}
	e.srv.cfg.AssistantMemory = false
	check(ctx, "")
	e.srv.cfg.AssistantMemory = true
	service(false)
	if _, perr := e.srv.assistantBrief(ctx, member, raw); perr == nil || calls != 0 {
		t.Fatalf("brief off = %v, calls %d", perr, calls)
	}
	service(true)
	check(ctx, `"team_updates":3,`)
	seen = seen.Add(time.Minute)
	if err := e.db.SetAssistantBriefSeen(ctx, member, seen); err != nil {
		t.Fatal(err)
	}
	check(ctx, `"team_updates":3,`)
	open = 0
	check(ctx, "")
	open, countErr = 2, errors.New("unavailable")
	check(ctx, "")
	if calls != 4 {
		t.Fatalf("count calls = %d", calls)
	}
	e.srv.cfg.PeerCountFYI = func(c context.Context, m domain.MemberID) (int, error) {
		select {
		case <-c.Done():
		case <-time.After(time.Second):
			t.Fatal("expected the optional count to time out")
		}
		return 1, nil
	}
	check(ctx, "")
	e.srv.cfg.PeerCountFYI = func(c context.Context, m domain.MemberID) (int, error) {
		calls++
		if err := e.db.RevokeDevice(c, dev, domain.DeviceApproved); err != nil {
			t.Fatal(err)
		}
		return 1, nil
	}
	check(ctx, "")
	check(ctx, "")
	if calls != 5 {
		t.Fatalf("count calls = %d", calls)
	}
}
