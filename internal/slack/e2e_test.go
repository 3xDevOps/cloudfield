package slack

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/cost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"golang.org/x/crypto/ssh"
)

type e2eRuns struct {
	sshd.RunController
	mu       sync.Mutex
	pending  map[domain.RunID][]acphost.Request
	answered []string
}

func (*e2eRuns) LoginUsageUnknown(context.Context, domain.MemberID, domain.Account, string) (bool, error) {
	return false, nil
}

func (r *e2eRuns) set(run domain.RunID, requests ...acphost.Request) {
	r.mu.Lock()
	r.pending[run] = requests
	r.mu.Unlock()
}

func (r *e2eRuns) ACPPending(run domain.RunID) []acphost.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.pending[run])
}

func (r *e2eRuns) ACPPendingReplayed(_ context.Context, run domain.RunID) ([]acphost.Request, error) {
	return r.ACPPending(run), nil
}

func (r *e2eRuns) PendingInputs(run domain.RunID) []domain.RunInputRequest {
	var out []domain.RunInputRequest
	for _, p := range r.ACPPending(run) {
		out = append(out, domain.RunInputRequest{ID: p.ID, SessionID: "s1", Kind: p.Kind})
	}
	return out
}

func (r *e2eRuns) InputState(run domain.RunID) ([]domain.RunInputRequest, bool) {
	return r.PendingInputs(run), r.Paused(run)
}

func (r *e2eRuns) ACPAnswer(run domain.RunID, request, option string, _ map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answered = append(r.answered, request+" "+option)
	r.pending[run] = nil
	return nil
}

func (r *e2eRuns) answers() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.answered)
}

func (*e2eRuns) InputOpened(domain.RunID) map[domain.RunInputRequest]time.Time { return nil }
func (*e2eRuns) Stalled(domain.RunID, domain.RunActivity) domain.Stall         { return "" }
func (*e2eRuns) Warning(domain.RunID, domain.RunActivity) string               { return "" }
func (*e2eRuns) Paused(domain.RunID) bool                                      { return false }
func (*e2eRuns) Sleep(domain.RunID) scheduler.SleepState                       { return scheduler.SleepState{} }
func (*e2eRuns) WakeRun(context.Context, domain.RunID, domain.MemberID) error  { return nil }
func (*e2eRuns) Sandbox(domain.RunID) scheduler.SandboxState                   { return scheduler.SandboxState{} }
func (*e2eRuns) SettleSleep(context.Context, domain.RunID) error               { return nil }
func (*e2eRuns) Switching(domain.RunID) domain.LaunchMode                      { return "" }
func (*e2eRuns) Owned() ([]domain.RunID, error)                                { return nil, nil }
func (*e2eRuns) OpenConversation(context.Context, domain.RunID, domain.MemberID, bool) (bool, error) {
	return false, nil
}

type e2eRooms struct {
	sshd.RoomService
	mu    sync.Mutex
	posts []string
}

func (r *e2eRooms) Post(ctx context.Context, in collab.MessageInput) (collab.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.posts = append(r.posts, fmt.Sprintf("%s via %s: %s", in.ActorID, domain.ViaFrom(ctx), in.Body))
	return collab.Result{Message: &store.RoomMessage{ID: "m1", State: store.RoomMessageSent}}, nil
}

func (r *e2eRooms) posted() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.posts)
}

type (
	noGit struct{ sshd.GitTransport }
	noPTY struct{ sshd.PTYAttacher }
)

// The bot over the real control server and push service: a request
// reaches its owner's DM with its once options as buttons, a press
// answers the agent as the member, the message clears, and a reply in
// the thread reaches the run as the member via Slack.
func TestARunNeedIsAnsweredFromSlack(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := h.db.GrantWorkspace(ctx, h.ws.ID, h.ada.ID, ""); err != nil {
		t.Fatalf("GrantWorkspace: %v", err)
	}
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatalf("bus: %v", err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	runs, rooms := &e2eRuns{pending: map[domain.RunID][]acphost.Request{}}, &e2eRooms{}
	srv, err := sshd.New(sshd.Config{Addr: "127.0.0.1:0", HostKeyPath: filepath.Join(t.TempDir(), "host_ed25519_key"),
		Store: h.db, Bus: bus, Git: noGit{}, PTY: noPTY{}, Runs: runs, Name: "build-box", Services: sshd.Services{Rooms: rooms}})
	if err != nil {
		t.Fatalf("sshd.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	h.svc, err = New(Config{Store: h.db, AppToken: "xapp-test", BotToken: "xoxb-test", Name: "build-box",
		API: h.slack.srv.URL + "/api/", HTTP: h.slack.srv.Client(),
		Local: func(ctx context.Context, grant sshd.ConnectorGrant, id string) (Caller, error) {
			if checkErr := srv.CheckConnectorGrant(ctx, grant); checkErr != nil {
				return nil, checkErr
			}
			return srv.ConnectorLocal(grant, id, Client, Scopes), nil
		}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = h.svc.Close() })
	costs, err := cost.New(cost.Config{Store: h.db, Bus: bus})
	if err != nil {
		t.Fatalf("cost.New: %v", err)
	}
	notices, err := push.New(push.Config{Store: h.db, Bus: bus, Runs: runs, Budgets: costs,
		KeyPath: filepath.Join(t.TempDir(), "vapid_key.pem"), Quiet: time.Millisecond})
	if err != nil {
		t.Fatalf("push.New: %v", err)
	}
	notices.UseSink(h.svc)
	if err = notices.Start(ctx); err != nil {
		t.Fatalf("push Start: %v", err)
	}
	t.Cleanup(func() { _ = notices.Close() })
	h.start()

	code, err := h.svc.Code(sshd.ConnectorGrant{Member: h.ada.ID})
	if err != nil {
		t.Fatalf("Code: %v", err)
	}
	h.slack.send(eventEnvelope("env-link", "Ev1", dm("U1", code.Code)))
	if got := h.slack.waitPosts(1)[0].Text; !strings.Contains(got, "Linked to Ada on build-box") {
		t.Fatalf("link reply = %q", got)
	}

	run := &domain.Run{Title: "Clean the build", WorkspaceID: h.ws.ID, MemberID: h.ada.ID, Harness: "claude",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err = h.db.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	runs.set(run.ID, acphost.Request{ID: "req1", Kind: "permission", Title: "Run rm -rf build?", Options: []acphost.Option{
		{ID: "opt-allow", Name: "Allow", Kind: "allow_once"},
		{ID: "opt-always", Name: "Always allow", Kind: "allow_always"},
		{ID: "opt-reject", Name: "Reject", Kind: "reject_once"},
	}})
	publish := func() {
		t.Helper()
		if _, publishErr := bus.Publish(ctx, events.Event{WorkspaceID: run.WorkspaceID, RunID: run.ID,
			Payload: events.RunInputPayload{PendingInputs: runs.PendingInputs(run.ID)}}); publishErr != nil {
			t.Fatalf("publish: %v", publishErr)
		}
	}
	publish()
	need := h.slack.waitPosts(2)[1]
	l := layoutOf(t, need)
	if need.Channel != "D1" || len(l.buttons) != 2 || l.buttons[0].label != "Allow" || l.buttons[1].label != "Reject" ||
		!strings.Contains(l.sections[0], "Permission requested") || l.sections[1] != "Run rm -rf build?" {
		t.Fatalf("need message = %+v in %s, want Allow and Reject on the request", l, need.Channel)
	}
	var ts string
	eventually(t, "the message to be kept", func() bool {
		m, getErr := h.db.GetSlackMessage(ctx, run.ID)
		if getErr == nil {
			ts = m.TS
		}
		return getErr == nil
	})

	h.slack.send(pressEnvelope(ts, l.buttons[1].value))
	eventually(t, "the agent to get the answer", func() bool { return len(runs.answers()) == 1 })
	if got := runs.answers(); got[0] != "req1 opt-reject" {
		t.Fatalf("agent answered %q, want req1 opt-reject", got)
	}
	reply := h.slack.waitPosts(3)[2]
	if reply.ThreadTS != ts || reply.Text != "Answered: Reject." {
		t.Fatalf("press reply = %+v, want Answered: Reject. in the session's thread", reply)
	}
	// Finishing with an optional question still open must clear the real
	// approval, not replace it with a new DM or a thread notification.
	if err = h.db.SetWorkspaceQuestions(ctx, h.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	q := &store.Question{RunID: run.ID, Source: store.QuestionFromAsk, IdempotencyKey: "cleanup", Text: "Clean again?",
		Options: []store.QuestionOption{{ID: "keep", Label: "Keep"}, {ID: "clean", Label: "Clean"}}, Default: "keep", Urgency: protocol.QuestionUrgencySoon}
	if _, err = h.db.CreateQuestion(ctx, q, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = h.db.FinishRunReported(ctx, run.ID, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	publish()
	eventually(t, "the message to clear", func() bool {
		updates := h.slack.calls("chat.update")
		return len(updates) > 0 && strings.Contains(layoutOf(t, updates[len(updates)-1]).sections[0], "Nothing needs you now.")
	})

	h.slack.send(eventEnvelope("env-reply", "Ev2", threadReply("U1", "use eu-west", ts)))
	eventually(t, "the reply to reach the session", func() bool { return len(rooms.posted()) == 1 })
	if got, want := rooms.posted()[0], fmt.Sprintf("%s via Slack: use eu-west", h.ada.ID); got != want {
		t.Fatalf("session got %q, want %q", got, want)
	}
	if got := h.slack.waitPosts(4)[3]; got.ThreadTS != ts || got.Text != "Sent to the session." {
		t.Fatalf("reply answer = %+v", got)
	}
	for _, id := range []string{"env-link", "env-press", "env-reply"} {
		eventually(t, "the ack of "+id, func() bool { return h.slack.acked(id) })
	}
}

// slackRef is the Slack service a control server built before it serves.
// It records, at each last message, whether the link still worked then:
// its device approved, or no device.
type slackRef struct {
	s      *Service
	db     *store.DB
	mu     sync.Mutex
	before []bool
}

// lookupFails is a store whose Slack link lookups fail while fail is set.
type lookupFails struct {
	*store.DB
	fail atomic.Bool
}

func (l *lookupFails) GetSlackLink(ctx context.Context, member domain.MemberID) (*store.SlackLink, error) {
	if l.fail.Load() {
		return nil, errors.New("slack link lookup refused in this test")
	}
	return l.DB.GetSlackLink(ctx, member)
}

func (r *slackRef) Status(ctx context.Context, member domain.MemberID) (protocol.SlackStatusResult, error) {
	return r.s.Status(ctx, member)
}
func (r *slackRef) Code(grant sshd.ConnectorGrant) (protocol.SlackLinkResult, error) {
	return r.s.Code(grant)
}
func (r *slackRef) Unlink(ctx context.Context, member domain.MemberID) (protocol.SlackLink, error) {
	return r.s.Unlink(ctx, member)
}
func (r *slackRef) UnlinkShown(ctx context.Context, member domain.MemberID, shown func(protocol.SlackLink) bool, why, from string) (protocol.SlackUnlinkResult, error) {
	return r.s.UnlinkShown(ctx, member, shown, why, from)
}
func (r *slackRef) Farewell(ctx context.Context, member domain.MemberID, devices []domain.DeviceID, why, from string) error {
	working := false
	if link, err := r.db.GetSlackLink(ctx, member); err == nil {
		working = link.Device == ""
		if dev, derr := r.db.GetDevice(ctx, link.Device); derr == nil {
			working = dev.Status == domain.DeviceApproved
		}
	}
	r.mu.Lock()
	r.before = append(r.before, working)
	r.mu.Unlock()
	return r.s.Farewell(ctx, member, devices, why, from)
}

// lastWorking reports whether the link worked when the last message was sent.
func (r *slackRef) lastWorking() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.before) > 0 && r.before[len(r.before)-1]
}

// Unlinking Slack, or revoking the device a link was made from, first
// tells the linked Slack user that the link ends and from where, so an
// export after it is not hidden by a quiet link; a last message Slack
// refuses still ends the link, and the caller sees why it was not sent.
func TestAnEndingLinkSaysSoInSlackFirst(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatalf("bus: %v", err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	ref := &slackRef{db: h.db}
	lookups := &lookupFails{DB: h.db}
	srv, err := sshd.New(sshd.Config{Addr: "127.0.0.1:0", HostKeyPath: filepath.Join(t.TempDir(), "host_ed25519_key"),
		Store: h.db, Bus: bus, Git: noGit{}, PTY: noPTY{}, Runs: &e2eRuns{}, Name: "build-box", Services: sshd.Services{Slack: ref}})
	if err != nil {
		t.Fatalf("sshd.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	h.svc, err = New(Config{Store: lookups, AppToken: "xapp-test", BotToken: "xoxb-test", Name: "build-box",
		API: h.slack.srv.URL + "/api/", HTTP: h.slack.srv.Client(),
		Local: func(ctx context.Context, grant sshd.ConnectorGrant, id string) (Caller, error) {
			if checkErr := srv.CheckConnectorGrant(ctx, grant); checkErr != nil {
				return nil, checkErr
			}
			return srv.ConnectorLocal(grant, id, Client, Scopes), nil
		}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = h.svc.Close() })
	ref.s = h.svc
	notice := push.Notice{Title: "Your sign-ins were exported", Body: "At 2026-12-04 09:00 UTC"}
	lastPost := func() string {
		posts := h.slack.posts()
		if len(posts) == 0 {
			return ""
		}
		return posts[len(posts)-1].Text
	}

	h.link()
	var unlinked protocol.SlackUnlinkResult
	if raw, perr := srv.Local(h.ada.ID).Call(ctx, protocol.MethodSlackUnlink, nil); perr != nil {
		t.Fatalf("slack.unlink: %v", perr)
	} else if err = json.Unmarshal(raw, &unlinked); err != nil || unlinked.LastMessageError != "" {
		t.Fatalf("slack.unlink = %s, %v", raw, err)
	}
	if !ref.lastWorking() {
		t.Fatal("the unlink's last message went after the link ended")
	}
	if got := lastPost(); !strings.Contains(got, "Slack is no longer linked to Cloudfield: you unlinked it") ||
		!strings.Contains(got, "from the dashboard this server hosts") || !strings.Contains(got, "sign-in exports and imports") {
		t.Fatalf("last message = %q, want it to say the link ended, how, and what no longer arrives", got)
	}
	posted := len(h.slack.posts())
	if err = h.svc.Notice(ctx, h.ada.ID, notice); !errors.Is(err, push.ErrNoRecipient) || len(h.slack.posts()) != posted {
		t.Fatalf("an export's notice after the unlink = %v, %d new posts; want no link and no post", err, len(h.slack.posts())-posted)
	}

	h.link()
	h.slack.refuseNext("chat.postMessage", "channel_not_found")
	raw, perr := srv.Local(h.ada.ID).Call(ctx, protocol.MethodSlackUnlink, nil)
	if perr != nil || json.Unmarshal(raw, &unlinked) != nil || !strings.Contains(unlinked.LastMessageError, "channel_not_found") {
		t.Fatalf("slack.unlink when the last message fails = %s, %v; want unlinked with Slack's error", raw, perr)
	}
	if _, err = h.db.GetSlackLink(ctx, h.ada.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the link after a failed last message: %v, want it ended", err)
	}
	h.link()
	lookups.fail.Store(true)
	raw, perr = srv.Local(h.ada.ID).Call(ctx, protocol.MethodSlackUnlink, nil)
	lookups.fail.Store(false)
	unlinked = protocol.SlackUnlinkResult{}
	if perr != nil || json.Unmarshal(raw, &unlinked) != nil || !strings.Contains(unlinked.LastMessageError, "slack link lookup refused in this test") {
		t.Fatalf("slack.unlink when the link cannot be read for its last message = %s, %v; want unlinked with the lookup's error", raw, perr)
	}

	deviceKey := func() string {
		pub, _, keyErr := ed25519.GenerateKey(rand.Reader)
		if keyErr != nil {
			t.Fatal(keyErr)
		}
		key, keyErr := ssh.NewPublicKey(pub)
		if keyErr != nil {
			t.Fatal(keyErr)
		}
		return edgeproto.DeviceKeyLine(key)
	}
	identity := &domain.Identity{Member: h.ada.ID, Provider: "github", Subject: "sub-test", Login: "login-test"}
	if err = h.db.BindIdentity(ctx, identity); err != nil {
		t.Fatal(err)
	}
	dev := &domain.Device{Member: h.ada.ID, Provider: "github", Subject: identity.Subject, Login: identity.Login,
		Credential: deviceKey(), Label: "test", Status: domain.DeviceApproved}
	if err = h.db.RegisterDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	if err = h.db.PutSlackLink(ctx, &store.SlackLink{Member: h.ada.ID, Device: dev.ID, TeamID: "T1", UserID: "U1", Channel: "D1", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	raw, perr = srv.Local(h.ada.ID).Call(ctx, protocol.MethodMemberDeviceRevoke, json.RawMessage(`{"device_id":"`+string(dev.ID)+`"}`))
	var revoked protocol.MemberDeviceResult
	if perr != nil || json.Unmarshal(raw, &revoked) != nil || revoked.SlackMessageError != "" {
		t.Fatalf("member.device.revoke = %s, %v", raw, perr)
	}
	if !ref.lastWorking() {
		t.Fatal("the revoke's last message went after the device was revoked")
	}
	if got := lastPost(); !strings.Contains(got, "Slack is no longer linked to Cloudfield: the device it was linked from, "+string(dev.ID)+", was revoked") {
		t.Fatalf("last message = %q, want it to say the device ended the link", got)
	}
	posted = len(h.slack.posts())
	if err = h.svc.Notice(ctx, h.ada.ID, notice); !errors.As(err, new(push.Final)) || len(h.slack.posts()) != posted {
		t.Fatalf("an export's notice after the revoke = %v; want the link refused for good and no post", err)
	}

	dev2 := &domain.Device{Member: h.ada.ID, Provider: "github", Subject: identity.Subject, Login: identity.Login,
		Credential: deviceKey(), Label: "test-2", Status: domain.DeviceApproved}
	if err = h.db.RegisterDevice(ctx, dev2); err != nil {
		t.Fatal(err)
	}
	if err = h.db.PutSlackLink(ctx, &store.SlackLink{Member: h.ada.ID, Device: dev2.ID, TeamID: "T1", UserID: "U1", Channel: "D1", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	h.slack.refuseNext("chat.postMessage", "channel_not_found")
	raw, perr = srv.Local(h.ada.ID).Call(ctx, protocol.MethodMemberDeviceRevoke, json.RawMessage(`{"device_id":"`+string(dev2.ID)+`"}`))
	revoked = protocol.MemberDeviceResult{}
	if perr != nil || json.Unmarshal(raw, &revoked) != nil || revoked.Device.Status != string(domain.DeviceRevoked) ||
		!strings.Contains(revoked.SlackMessageError, "channel_not_found") {
		t.Fatalf("member.device.revoke when the last message fails = %s, %v; want revoked with Slack's error", raw, perr)
	}
	devLookup := &domain.Device{Member: h.ada.ID, Provider: "github", Subject: identity.Subject, Login: identity.Login,
		Credential: deviceKey(), Label: "test-lookup", Status: domain.DeviceApproved}
	if err = h.db.RegisterDevice(ctx, devLookup); err != nil {
		t.Fatal(err)
	}
	lookups.fail.Store(true)
	raw, perr = srv.Local(h.ada.ID).Call(ctx, protocol.MethodMemberDeviceRevoke, json.RawMessage(`{"device_id":"`+string(devLookup.ID)+`"}`))
	lookups.fail.Store(false)
	revoked = protocol.MemberDeviceResult{}
	if perr != nil || json.Unmarshal(raw, &revoked) != nil || revoked.Device.Status != string(domain.DeviceRevoked) ||
		!strings.Contains(revoked.SlackMessageError, "slack link lookup refused in this test") {
		t.Fatalf("member.device.revoke when the link cannot be read = %s, %v; want revoked with the lookup's error", raw, perr)
	}

	dev3 := &domain.Device{Member: h.ada.ID, Provider: "github", Subject: identity.Subject, Login: identity.Login,
		Credential: deviceKey(), Label: "test-3", Status: domain.DeviceApproved}
	if err = h.db.RegisterDevice(ctx, dev3); err != nil {
		t.Fatal(err)
	}
	if err = h.db.PutSlackLink(ctx, &store.SlackLink{Member: h.ada.ID, Device: dev3.ID, TeamID: "T1", UserID: "U1", Channel: "D1", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	raw, perr = srv.Local(h.ada.ID).Call(ctx, protocol.MethodMemberIdentityRemove,
		json.RawMessage(`{"member_id":"`+string(h.ada.ID)+`","provider":"github","subject":"`+identity.Subject+`"}`))
	var removed protocol.MemberIdentityRemoveResult
	if perr != nil || json.Unmarshal(raw, &removed) != nil || removed.SlackMessageError != "" {
		t.Fatalf("member.identity.remove = %s, %v", raw, perr)
	}
	if !ref.lastWorking() {
		t.Fatal("the identity removal's last message went after its devices were revoked")
	}
	if got := lastPost(); !strings.Contains(got, "Slack is no longer linked to Cloudfield: the github account it was linked through was removed from your member") {
		t.Fatalf("last message = %q, want it to say the account's removal ended the link", got)
	}
	posted = len(h.slack.posts())
	if err = h.svc.Notice(ctx, h.ada.ID, notice); !errors.As(err, new(push.Final)) || len(h.slack.posts()) != posted {
		t.Fatalf("an export's notice after the identity removal = %v; want the link refused for good and no post", err)
	}

	identity2 := &domain.Identity{Member: h.ada.ID, Provider: "github", Subject: "sub-test-2", Login: "login-test-2"}
	if err = h.db.BindIdentity(ctx, identity2); err != nil {
		t.Fatal(err)
	}
	dev4 := &domain.Device{Member: h.ada.ID, Provider: "github", Subject: identity2.Subject, Login: identity2.Login,
		Credential: deviceKey(), Label: "test-4", Status: domain.DeviceApproved}
	if err = h.db.RegisterDevice(ctx, dev4); err != nil {
		t.Fatal(err)
	}
	if err = h.db.PutSlackLink(ctx, &store.SlackLink{Member: h.ada.ID, Device: dev4.ID, TeamID: "T1", UserID: "U1", Channel: "D1", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	h.slack.refuseNext("chat.postMessage", "channel_not_found")
	raw, perr = srv.Local(h.ada.ID).Call(ctx, protocol.MethodMemberIdentityRemove,
		json.RawMessage(`{"member_id":"`+string(h.ada.ID)+`","provider":"github","subject":"`+identity2.Subject+`"}`))
	removed = protocol.MemberIdentityRemoveResult{}
	if perr != nil || json.Unmarshal(raw, &removed) != nil || len(removed.Revoked) == 0 || !strings.Contains(removed.SlackMessageError, "channel_not_found") {
		t.Fatalf("member.identity.remove when the last message fails = %s, %v; want removed with Slack's error", raw, perr)
	}
}

// Linking a member to another Slack user first tells the one it was
// linked to, in that user's own DM; a last message Slack refuses still
// links, and the reply says why it was not sent.
func TestRelinkSaysSoToTheOldSlackUserFirst(t *testing.T) {
	h := newHarness(t)
	relink := func(user, channel string) string {
		res, err := h.svc.Code(sshd.ConnectorGrant{Member: h.ada.ID})
		if err != nil {
			t.Fatalf("Code: %v", err)
		}
		ev := dm(user, strings.ToLower(strings.ReplaceAll(res.Code, "-", "")))
		ev["channel"] = channel
		h.svc.handle(bg, eventEnvelope("env-"+user, "Ev-"+user, ev))
		posts := h.slack.posts()
		return posts[len(posts)-1].Text
	}

	h.link()
	if reply := relink("U2", "D2"); !strings.Contains(reply, "Linked to Ada") {
		t.Fatalf("relink reply = %q", reply)
	}
	posts := h.slack.posts()
	if len(posts) != 2 || posts[0].Channel != "D1" || !strings.Contains(posts[0].Text, "Slack is no longer linked to Cloudfield: your Cloudfield member was linked to another Slack user") ||
		!strings.Contains(posts[0].Text, "Slack user U2 sent a link code") || posts[1].Channel != "D2" {
		t.Fatalf("posts = %+v, want the last message in U1's DM, then the reply in U2's", posts)
	}
	if link, err := h.db.GetSlackLink(bg, h.ada.ID); err != nil || link.UserID != "U2" {
		t.Fatalf("link = %+v, %v; want U2", link, err)
	}

	h.slack.refuseNext("chat.postMessage", "channel_not_found")
	if reply := relink("U3", "D3"); !strings.Contains(reply, "Linked to Ada") || !strings.Contains(reply, "The last message to the link this replaced failed") ||
		!strings.Contains(reply, "channel_not_found") {
		t.Fatalf("relink reply when the last message fails = %q", reply)
	}
	if link, err := h.db.GetSlackLink(bg, h.ada.ID); err != nil || link.UserID != "U3" {
		t.Fatalf("link = %+v, %v; want U3", link, err)
	}
}
