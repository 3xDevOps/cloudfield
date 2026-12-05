package sshd

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// The notice an export or import tells a member's devices also reaches the
// assistant panel once, with the device notice's text and no session, when
// the member has an assistant conversation, and does not when they have
// none.
func TestSignInsNoticeReachesAssistantPanel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	notices := &informPush{}
	e := newTestEnv(t, func(c *Config) { c.Services.Push = notices })
	_, talker := addMember(t, e, "Talker", domain.RoleCollaborator, false)
	_, quiet := addMember(t, e, "Quiet", domain.RoleCollaborator, false)
	if err := e.store.PutAssistantSession(ctx, &store.AssistantSession{MemberID: talker.ID}); err != nil {
		t.Fatal(err)
	}
	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeAssistantNotice}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })

	for _, tell := range []func(context.Context, domain.MemberID) error{
		func(ctx context.Context, m domain.MemberID) error {
			return errors.Join(e.srv.tellSignInsExported(ctx, m))
		},
		func(ctx context.Context, m domain.MemberID) error {
			return errors.Join(e.srv.tellSignInsImported(ctx, m))
		},
	} {
		for _, m := range []domain.MemberID{quiet.ID, talker.ID} {
			if err := tell(ctx, m); err != nil {
				t.Fatalf("telling %s = %v", m, err)
			}
		}
		told := notices.notices()
		device := told[len(told)-1]
		select {
		case ev := <-sub.Events():
			p := ev.Payload.(events.AssistantNoticePayload)
			if p.MemberID != talker.ID || p.RunID != "" || "sign-ins: "+p.Title != device.Title || p.Body != device.Body {
				t.Fatalf("panel notice %+v, want %q %q for %s with no session", p, device.Title, device.Body, talker.ID)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("telling %s of %q published no panel notice", talker.ID, device.Title)
		}
		select {
		case ev := <-sub.Events():
			t.Fatalf("a second panel notice %+v for %q, want one for the member with a conversation", ev.Payload, device.Title)
		case <-time.After(50 * time.Millisecond):
		}
	}
}
