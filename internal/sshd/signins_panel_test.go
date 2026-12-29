package sshd

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The notice an export or import tells a member's devices also reaches the
// assistant panel once, with the device notice's text and no session, when
// the member has an assistant conversation, and does not when they have
// none or turned the assistant off.
func TestSignInsNoticeReachesAssistantPanel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	notices := &informPush{}
	e := newTestEnv(t, func(c *Config) { c.Services.Push = notices })
	_, talker := addMember(t, e, "Talker", domain.RoleCollaborator, false)
	_, quiet := addMember(t, e, "Quiet", domain.RoleCollaborator, false)
	_, off := addMember(t, e, "Off", domain.RoleCollaborator, false)
	for _, m := range []domain.MemberID{talker.ID, off.ID} {
		if err := e.store.PutAssistantSession(ctx, &store.AssistantSession{MemberID: m}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.store.PutAssistantSettings(ctx, off.ID, store.AssistantSettings{Off: true}); err != nil {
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
		for _, m := range []domain.MemberID{quiet.ID, off.ID, talker.ID} {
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

type failingBus struct {
	events.Bus
	err error
}

func (b failingBus) Publish(context.Context, events.Event) (events.Event, error) {
	return events.Event{}, b.err
}

// A panel notice that cannot be published, or that is not tried because the
// member has no assistant conversation, never refuses the telling: the
// devices were told, and the error comes back for the result.
func TestSignInsPanelFailureHoldsNothingBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	notices := &informPush{}
	e := newTestEnv(t, func(c *Config) { c.Services.Push = notices })
	_, talker := addMember(t, e, "Talker", domain.RoleCollaborator, false)
	_, quiet := addMember(t, e, "Quiet", domain.RoleCollaborator, false)
	if err := e.store.PutAssistantSession(ctx, &store.AssistantSession{MemberID: talker.ID}); err != nil {
		t.Fatal(err)
	}
	e.srv.cfg.Bus = failingBus{Bus: e.srv.cfg.Bus, err: errors.New("bus unreachable in this test")}

	slackErr, panelErr, err := e.srv.tellSignInsImported(ctx, quiet.ID)
	if slackErr != nil || panelErr != nil || err != nil {
		t.Fatalf("telling a member without the Assistant = %v, %v, %v; want no panel attempt and no error", slackErr, panelErr, err)
	}
	slackErr, panelErr, err = e.srv.tellSignInsExported(ctx, talker.ID)
	if slackErr != nil || err != nil || panelErr == nil || !strings.Contains(panelErr.Error(), "bus unreachable in this test") {
		t.Fatalf("telling a member whose panel notice fails = %v, %v, %v; want only the panel error, with the real cause", slackErr, panelErr, err)
	}
	if told := notices.notices(); len(told) != 2 {
		t.Fatalf("devices told %+v, want both members told", told)
	}
}
