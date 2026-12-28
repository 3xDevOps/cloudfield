package sshd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/linear/api"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// farewells is a SlackService that records each last message and whether
// its member was still in the store when it was sent.
type farewells struct {
	SlackService
	db   *store.DB
	err  error
	mu   sync.Mutex
	sent []farewell
}

type farewell struct {
	member domain.MemberID
	why    string
	there  bool
}

func (f *farewells) Farewell(ctx context.Context, member domain.MemberID, _ []domain.DeviceID, why, _ string) error {
	_, err := f.db.GetMember(ctx, member)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, farewell{member: member, why: why, there: err == nil})
	return f.err
}

func (f *farewells) all() []farewell {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]farewell(nil), f.sent...)
}

func putLink(t *testing.T, db *store.DB, member domain.MemberID, user string) {
	t.Helper()
	if err := db.PutSlackLink(context.Background(), &store.SlackLink{Member: member, TeamID: "T1", UserID: user, Channel: "D" + user, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// Removing a member sends its Slack link's last message while the member
// still exists, and a message Slack refuses is reported once the member
// is removed.
func TestMemberRemoveSendsTheSlackLinksLastMessageFirst(t *testing.T) {
	t.Parallel()
	slack := &farewells{err: errors.New("slack refused in this test")}
	e := newTestEnv(t, func(c *Config) { c.Services.Slack = slack })
	slack.db = e.db
	asSuperAdmin(t, e)
	_, target := addMember(t, e, "Target", domain.RoleCollaborator, false)
	putLink(t, e.db, target.ID, "U1")
	err := controlClient(t, e).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(target.ID)}, nil)
	wantRefusal(t, err, "the member is removed, but the last message to your Slack link failed: slack refused in this test")
	if sent := slack.all(); len(sent) != 1 || sent[0].member != target.ID || !sent[0].there || sent[0].why != "your Cloudfield member was removed" {
		t.Fatalf("last messages = %+v, want one to the removed member, sent before it was removed", sent)
	}
	if _, gerr := e.store.GetMember(context.Background(), target.ID); gerr == nil {
		t.Error("member still exists, want removed")
	}
}

// A refused last message is reported with every other cleanup failure of
// the removal, each named.
func TestMemberRemoveReportsEachFailure(t *testing.T) {
	t.Parallel()
	slack := &farewells{err: errors.New("slack refused in this test")}
	dir := t.TempDir()
	e := newTestEnv(t, func(c *Config) {
		c.Services.Slack = slack
		c.Services.Linear = &api.Service{Keys: api.NewKeys(dir)}
	})
	slack.db = e.db
	asSuperAdmin(t, e)
	_, target := addMember(t, e, "Target", domain.RoleCollaborator, false)
	putLink(t, e.db, target.ID, "U1")
	if err := os.MkdirAll(filepath.Join(dir, string(target.ID)+".key", "stuck"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := controlClient(t, e).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(target.ID)}, nil)
	wantRefusal(t, err, "the last message to your Slack link failed: slack refused in this test")
	wantRefusal(t, err, "its Linear key is not")
}

// When both merged members have a Slack link, the absorbed member's gets
// its last message before the merge commits, and a refused one is
// reported after it; with one link, it moves and no message is sent.
func TestMergeSendsTheAbsorbedLinksLastMessageFirst(t *testing.T) {
	t.Parallel()
	slack := &farewells{err: errors.New("slack refused in this test")}
	e, whois := mergeEnv(t, func(c *Config) { c.Services.Slack = slack })
	slack.db = e.db
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleSuperAdmin)
	tc := tailnetDial(t, e, whois, tina.TailnetLogin)
	admin := controlClient(t, e)
	putLink(t, e.db, tina.ID, "U1")
	putLink(t, e.db, e.member.ID, "U2")

	proposal := mustPropose(t, tc, mergeStart(t, admin), string(e.member.ID))
	_, err := mergeAccept(admin, proposal, false)
	wantRefusal(t, err, "the members are merged, but the last message to your Slack link failed: slack refused in this test")
	if sent := slack.all(); len(sent) != 1 || sent[0].member != tina.ID || !sent[0].there ||
		!strings.Contains(sent[0].why, "merged into member "+string(e.member.ID)) {
		t.Fatalf("last messages = %+v, want one to the absorbed member, sent before the merge", sent)
	}
	if link, lerr := e.db.GetSlackLink(context.Background(), e.member.ID); lerr != nil || link.UserID != "U2" {
		t.Fatalf("kept member's link = %+v, %v; want its own", link, lerr)
	}

	one := &farewells{}
	e2, whois2 := mergeEnv(t, func(c *Config) { c.Services.Slack = one })
	one.db = e2.db
	ann := addTailnetMember(t, e2, "ann@example.com", domain.RoleSuperAdmin)
	ac := tailnetDial(t, e2, whois2, ann.TailnetLogin)
	admin2 := controlClient(t, e2)
	putLink(t, e2.db, ann.ID, "U3")
	if _, err = mergeAccept(admin2, mustPropose(t, ac, mergeStart(t, admin2), string(e2.member.ID)), false); err != nil {
		t.Fatalf("merge with one link = %v", err)
	}
	if link, lerr := e2.db.GetSlackLink(context.Background(), e2.member.ID); lerr != nil || link.UserID != "U3" {
		t.Fatalf("the absorbed member's only link = %+v, %v; want it moved to the kept member", link, lerr)
	}
	if sent := one.all(); len(sent) != 0 {
		t.Fatalf("a merge whose link moves sent %+v", sent)
	}
}
