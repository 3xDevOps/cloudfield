package scheduler

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A teammate's message held for the member in control joins the running turn
// once it is approved or its wait ends. A slash command, and any message to
// a paused session or an agent that cannot steer, waits for the turn's end.
func TestAReleasedMessageJoinsTheRunningTurn(t *testing.T) {
	t.Parallel()
	const joins, waits = acphost.OutcomeInjected, acphost.OutcomeQueued
	for _, tc := range []struct {
		name, body, want       string
		expires, paused, plain bool
	}{
		{name: "approved", body: "use the new schema", want: joins},
		{name: "wait ended", body: "use the new schema", want: joins, expires: true},
		{name: "approved command", body: "/clear", want: waits},
		{name: "wait ended for a command", body: " /compact", want: waits, expires: true},
		{name: "paused", body: "use the new schema", want: waits, paused: true},
		{name: "no steering", body: "use the new schema", want: waits, plain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, rt := newACPEnv(t)
			if tc.plain {
				rt.fixture.Initialize = bytes.Replace(rt.fixture.Initialize, []byte(`"supported": true`), []byte(`"supported": false`), 1)
			}
			run := e.launchACP(t, acpmock.PromptWait)
			e.waitAgentWorking(t, run.ID)
			now, ctl := time.Now().UTC(), control.New(control.Config{})
			room, _ := roomSender(t, e, run, func(cfg *collab.Config) {
				cfg.Control, cfg.Now = ctl, func() time.Time { return now }
			})
			lease, _, err := ctl.Acquire(string(run.ID), string(e.member.ID), "tab", false)
			if err != nil {
				t.Fatal(err)
			}
			posted, err := room.Post(t.Context(), collab.MessageInput{
				WorkspaceID: e.ws.ID, RunID: run.ID, ActorID: addMember(t, e, "Bob", domain.RoleCollaborator).ID,
				Kind: store.RoomMessageSteerRequest, Body: tc.body, IdempotencyKey: "k",
			})
			if err != nil || posted.Message.State != store.RoomMessageQueued {
				t.Fatalf("post = %+v, %v; want it held for the member in control", posted, err)
			}
			if tc.paused {
				if err = e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
					t.Fatal(err)
				}
			}
			if tc.expires {
				now = now.Add(collab.SteeringDelay)
				if n, dueErr := room.DeliverDue(t.Context(), 0); n != 1 || dueErr != nil {
					t.Fatalf("DeliverDue = %d, %v; want the message", n, dueErr)
				}
			} else if r, approveErr := room.ApproveNow(t.Context(), posted.Message.ID, e.member.ID, lease.SessionID, lease.Generation); approveErr != nil || r.Outcome != tc.want {
				t.Fatalf("approve = %+v, %v; want outcome %q", r, approveErr, tc.want)
			}
			agent, times := store.AgentDelivered, 1
			if tc.want == waits {
				agent, times = store.AgentQueued, 0
			}
			m, err := e.db.GetRoomMessage(t.Context(), posted.Message.ID)
			if err != nil || m.State != store.RoomMessageSent || m.AgentDelivery != agent {
				t.Fatalf("message = %+v, %v; want sent and %s", m, err, agent)
			}
			if n := sentTimes(t, e, run.ID, strings.TrimSpace(tc.body)); n != times {
				t.Fatalf("the agent got the message %d times during the turn, want %d", n, times)
			}
		})
	}
}

// The member in control delivers a teammate's queued message into the turn;
// it stays the teammate's, and the teammate, who does not control the
// session, cannot.
func TestTheMemberInControlDeliversATeammatesQueuedMessageNow(t *testing.T) {
	t.Parallel()
	const body = "/review the schema"
	e, _ := newACPEnv(t)
	run := e.launchACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	ctl := control.New(control.Config{})
	room, _ := roomSender(t, e, run, func(cfg *collab.Config) { cfg.Control = ctl })
	lease, _, err := ctl.Acquire(string(run.ID), string(e.member.ID), "tab", false)
	if err != nil {
		t.Fatal(err)
	}
	bob := addMember(t, e, "Bob", domain.RoleCollaborator)
	posted, err := room.Post(t.Context(), collab.MessageInput{
		WorkspaceID: e.ws.ID, RunID: run.ID, ActorID: bob.ID, Kind: store.RoomMessageSteerRequest, Body: body, IdempotencyKey: "k",
	})
	if err != nil {
		t.Fatal(err)
	}
	deliver := func(by domain.MemberID) collab.Result {
		t.Helper()
		r, deliverErr := room.DeliverNow(t.Context(), posted.Message.ID, by, lease.SessionID, lease.Generation)
		if deliverErr != nil {
			t.Fatal(deliverErr)
		}
		return r
	}
	if r := deliver(e.member.ID); r.Message.State != store.RoomMessageQueued || r.Outcome != "" {
		t.Fatalf("deliver before the decision = %+v; want it still held", r)
	}
	if _, err = room.ApproveNow(t.Context(), posted.Message.ID, e.member.ID, lease.SessionID, lease.Generation); err != nil {
		t.Fatal(err)
	}
	if r := deliver(bob.ID); r.Outcome != "" || !strings.Contains(r.NotDelivered, "only the member in control") {
		t.Fatalf("deliver by the author = %+v; want it refused", r)
	}
	if r := deliver(e.member.ID); r.Outcome != acphost.OutcomeInjected || r.Message.AgentDelivery != store.AgentDelivered || r.Message.ActorID != bob.ID {
		t.Fatalf("deliver by the member in control = %+v; want Bob's message delivered", r)
	}
	if r := deliver(e.member.ID); r.Outcome != "" || r.Message.AgentDelivery != store.AgentDelivered {
		t.Fatalf("deliver again = %+v; want nothing sent", r)
	}
	endTurnSendsNothing(t, e, run.ID, body)
}
