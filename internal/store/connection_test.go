package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const (
	firstTool = `{"name":"fetch","description":"First","annotations":{"readOnlyHint":true}}`
	nextTool  = `{"name":"fetch","description":"Next","annotations":{"readOnlyHint":true}}`
	otherTool = `{"name":"save"}`
)

type connectionFixture struct {
	*DB
	context.Context
	domain.Connection
	admin, user domain.MemberID
}

func connectionOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func connectionReason(t *testing.T, err error, reason string) {
	t.Helper()
	var e *domain.ConnectionError
	if !errors.As(err, &e) || e.Reason != reason || e.Action == "" {
		t.Fatalf("want %s with action, got %v", reason, err)
	}
}

func newConnectionFixture(t *testing.T) connectionFixture {
	t.Helper()
	db, ctx := openTestDB(t), t.Context()
	a, u := mustCreateMember(t, db), mustCreateTeammate(t, db)
	_, err := db.SetMemberRole(ctx, a.ID, domain.RoleSuperAdmin, "")
	connectionOK(t, err)
	c, err := db.CreateConnection(ctx, a.ID, domain.ConnectionConfig{Label: "Start", Transport: "http", Endpoint: "https://example.invalid/mcp", AuthKind: "bearer"})
	connectionOK(t, err)
	return connectionFixture{db, ctx, c, a.ID, u.ID}
}

func (f connectionFixture) signIn(t *testing.T, actor domain.MemberID) domain.ConnectionMember {
	t.Helper()
	m, err := f.SignInConnection(f.Context, actor, f.ID, f.Generation, "", "epoch-"+string(actor))
	connectionOK(t, err)
	return m
}

func projection(name, descriptor string) domain.ConnectionTool {
	return domain.ConnectionTool{Name: name, Pin: fmt.Sprintf("%x", sha256.Sum256([]byte(descriptor)))}
}

func (f connectionFixture) publish(t *testing.T, m domain.ConnectionMember, descriptors ...string) (domain.ConnectionMember, []domain.ConnectionTarget) {
	t.Helper()
	var tools []domain.ConnectionTool
	for _, descriptor := range descriptors {
		name := "fetch"
		if descriptor == otherTool {
			name = "save"
		}
		tools = append(tools, projection(name, descriptor))
	}
	m, err := f.ReplaceConnectionTools(f.Context, m.MemberID, m, tools)
	connectionOK(t, err)
	targets, err := f.ListConnectionTools(f.Context, m.MemberID, m)
	connectionOK(t, err)
	if len(targets) != len(tools) {
		t.Fatalf("published %v, got %v", tools, targets)
	}
	return m, targets
}

func (f connectionFixture) share(t *testing.T, m domain.ConnectionMember, target domain.ConnectionTarget) domain.ConnectionReviewRequest {
	t.Helper()
	r, err := f.RequestConnectionReview(f.Context, m.MemberID, m, target, []byte(firstTool), []domain.MemberID{f.admin})
	connectionOK(t, err)
	return r
}

func (f connectionFixture) pending(t *testing.T, count int) {
	t.Helper()
	var n int
	mustScan(t, f.DB, &n, "SELECT count(*) FROM connection_review_requests")
	if n != count {
		t.Fatalf("pending requests = %d, want %d", n, count)
	}
}

func TestConnectionMigrationFromPreviousVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, len(migrations)-1)
	_, err := raw.Exec(`INSERT INTO members (id,display_name,tailnet_login,color,role,created_at) VALUES ('m1','Ada','ada@','#e6194b','super_admin',1)`)
	connectionOK(t, err)
	connectionOK(t, raw.Close())
	db, err := Open(path)
	connectionOK(t, err)
	defer func() { connectionOK(t, db.Close()) }()
	c, err := db.CreateConnection(t.Context(), "m1", domain.ConnectionConfig{Label: "One", Transport: "http", Endpoint: "https://example.invalid", AuthKind: "none"})
	connectionOK(t, err)
	got, err := db.ListConnections(t.Context(), "m1")
	connectionOK(t, err)
	if c.Generation != 1 || c.ID == "" || c.UpdatedAt.IsZero() || !slices.Equal(got, []domain.Connection{c}) {
		t.Fatalf("catalog %v", got)
	}
}

func TestConnectionEditRequiresCurrentSuperAdmin(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	m, tools := f.publish(t, f.signIn(t, f.admin), firstTool)
	_, err := f.SetMemberRole(ctx, f.user, domain.RoleSuperAdmin, f.admin)
	connectionOK(t, err)
	_, err = f.SetMemberRole(ctx, f.admin, domain.RoleAdmin, f.user)
	connectionOK(t, err)
	for _, actor := range []domain.MemberID{"", f.admin} {
		_, err = f.CreateConnection(ctx, actor, f.ConnectionConfig)
		connectionReason(t, err, "forbidden")
		_, err = f.UpdateConnection(ctx, actor, f.ID, 1, f.ConnectionConfig)
		connectionReason(t, err, "forbidden")
		_, err = f.ReviewConnectionTool(ctx, actor, m, tools[0], "", "read")
		connectionReason(t, err, "forbidden")
		_, err = f.ListConnectionReviewRequests(ctx, actor)
		connectionReason(t, err, "forbidden")
	}
	_, err = f.db.Exec("UPDATE members SET pending=1 WHERE id=?", f.user)
	connectionOK(t, err)
	_, err = f.GetConnection(ctx, f.user, f.ID)
	connectionReason(t, err, "forbidden")
	_, err = f.CreateConnection(ctx, f.user, f.ConnectionConfig)
	connectionReason(t, err, "forbidden")
}

func TestConnectionConfiguration(t *testing.T) {
	f := newConnectionFixture(t)
	http := f.ConnectionConfig
	for _, edit := range []func(*domain.ConnectionConfig){
		func(c *domain.ConnectionConfig) { c.Label = " " },
		func(c *domain.ConnectionConfig) { c.Endpoint = "" },
		func(c *domain.ConnectionConfig) { c.Endpoint = "https://example.invalid/path?q=1" },
		func(c *domain.ConnectionConfig) { c.Endpoint = "https://person@example.invalid/" },
		func(c *domain.ConnectionConfig) { c.RunnerRef = "image" },
		func(c *domain.ConnectionConfig) { c.Transport = "stdio" },
		func(c *domain.ConnectionConfig) { c.Transport = "other" },
		func(c *domain.ConnectionConfig) { c.AuthKind = "other" },
		func(c *domain.ConnectionConfig) { c.OAuthMode = "dynamic" },
		func(c *domain.ConnectionConfig) { c.OAuthDigest = "digest" },
		func(c *domain.ConnectionConfig) { c.AuthKind = "oauth"; c.OAuthMode = "dynamic" },
		func(c *domain.ConnectionConfig) { c.AuthKind = "oauth"; c.OAuthDigest = strings.Repeat("a", 64) },
	} {
		cfg := http
		edit(&cfg)
		_, err := f.UpdateConnection(f.Context, f.admin, f.ID, 1, cfg)
		connectionReason(t, err, "invalid")
	}
	http.AuthKind, http.OAuthMode, http.OAuthDigest = "oauth", "registered", strings.Repeat("a", 64)
	c, err := f.UpdateConnection(f.Context, f.admin, f.ID, 1, http)
	connectionOK(t, err)
	if c.Generation != 2 || c.ConnectionConfig != http {
		t.Fatalf("oauth config = %+v", c)
	}
	stdio := domain.ConnectionConfig{Label: "Runner", Transport: "stdio", RunnerRef: "sha256:" + strings.Repeat("b", 64), AuthKind: "none"}
	_, err = f.CreateConnection(f.Context, f.admin, stdio)
	connectionOK(t, err)
	stdio.AuthKind = "bearer"
	_, err = f.CreateConnection(f.Context, f.admin, stdio)
	connectionReason(t, err, "invalid")
	stdio.AuthKind, stdio.RunnerRef = "none", "runner:latest"
	_, err = f.CreateConnection(f.Context, f.admin, stdio)
	connectionReason(t, err, "invalid")
}

func TestConnectionCatalogListsOnlyMyTools(t *testing.T) {
	f := newConnectionFixture(t)
	m, tools := f.publish(t, f.signIn(t, f.user), firstTool)
	a, _ := f.publish(t, f.signIn(t, f.admin), otherTool)
	_, err := f.ListConnectionTools(f.Context, f.admin, m)
	connectionReason(t, err, "forbidden")
	_, err = f.ReplaceConnectionTools(f.Context, f.admin, m, nil)
	connectionReason(t, err, "forbidden")
	_, err = f.ReviewConnectionTool(f.Context, f.admin, a, tools[0], "", "read")
	connectionReason(t, err, "target_changed")
	got, err := f.ListConnectionTools(f.Context, f.user, m)
	connectionOK(t, err)
	if !slices.Equal(got, tools) || got[0].MemberID != f.user {
		t.Fatal(got)
	}
	_, err = f.db.Exec("UPDATE members SET pending=1 WHERE id=?", f.user)
	connectionOK(t, err)
	_, err = f.ListConnectionTools(f.Context, f.user, m)
	connectionReason(t, err, "forbidden")
	connectionOK(t, f.SignOutConnection(f.Context, f.user, f.ID, m.Epoch))
}

func TestConnectionReviewBindsExactDescriptor(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	m, tools := f.publish(t, f.signIn(t, f.admin), firstTool, otherTool)
	for i, target := range tools {
		if target.Class != "write" || target.ReviewRevision != 0 {
			t.Fatal(target)
		}
		connectionReason(t, f.CheckConnectionTarget(ctx, f.admin, m, target), "review_needed")
		got, err := f.ReviewConnectionTool(ctx, f.admin, m, target, "", "read")
		connectionOK(t, err)
		if got.Class != "read" || got.ReviewRevision != 1 {
			t.Fatal(got)
		}
		connectionReason(t, f.CheckConnectionTarget(ctx, f.admin, m, target), "target_changed")
		connectionOK(t, f.CheckConnectionTarget(ctx, f.admin, m, got))
		tools[i] = got
	}
	m, changed := f.publish(t, m, nextTool, otherTool)
	if changed[1] != tools[1] || changed[0].ToolRevision == tools[0].ToolRevision || changed[0].ReviewRevision != 0 || changed[0].Class != "write" {
		t.Fatal(changed)
	}
	connectionReason(t, f.CheckConnectionTarget(ctx, f.admin, m, changed[0]), "review_needed")
	_, err := f.ReviewConnectionTool(ctx, f.admin, m, tools[0], "", "read")
	connectionReason(t, err, "target_changed")
}

func TestConnectionReviewPerAccountAndRollingPins(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	a, tools := f.publish(t, f.signIn(t, f.admin), firstTool)
	u, second := f.publish(t, f.signIn(t, f.user), nextTool)
	_, err := f.ReviewConnectionTool(ctx, f.admin, a, tools[0], "", "read")
	connectionOK(t, err)
	connectionReason(t, f.CheckConnectionTarget(ctx, f.user, u, second[0]), "review_needed")
	a, tools = f.publish(t, a, nextTool)
	_, err = f.ReviewConnectionTool(ctx, f.admin, a, tools[0], "", "write")
	connectionOK(t, err)
	u, second = f.publish(t, u, nextTool)
	if second[0].ReviewRevision != 1 || second[0].Class != "write" {
		t.Fatal(second)
	}
	connectionOK(t, f.CheckConnectionTarget(ctx, f.user, u, second[0]))
	_, first := f.publish(t, u, firstTool)
	if first[0].ReviewRevision != 1 || first[0].Class != "read" {
		t.Fatal(first)
	}
}

func TestConnectionReviewRequiresCurrentReviewer(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	m, tools := f.publish(t, f.signIn(t, f.user), firstTool)
	request := func(reviewers ...domain.MemberID) error {
		_, err := f.RequestConnectionReview(ctx, f.user, m, tools[0], []byte(firstTool), reviewers)
		return err
	}
	other := &domain.Member{DisplayName: "Other", Role: domain.RoleSuperAdmin, Pending: true}
	connectionOK(t, f.CreateMember(ctx, other))
	connectionReason(t, request(), "no_reviewer")
	connectionReason(t, request(f.user, other.ID), "no_reviewer")
	connectionOK(t, f.PutAssistantSettings(ctx, f.admin, AssistantSettings{Off: true}))
	connectionReason(t, request(f.admin), "no_reviewer")
	other.Pending = false
	connectionOK(t, f.UpdateMember(ctx, other))
	connectionOK(t, f.PutAssistantSettings(ctx, f.admin, AssistantSettings{}))
	_, err := f.SetMemberRole(ctx, f.admin, domain.RoleAdmin, "")
	connectionOK(t, err)
	connectionReason(t, request(f.admin), "no_reviewer")
	f.pending(t, 0)
	connectionOK(t, request(f.admin, other.ID))
	f.pending(t, 1)
}

func TestConnectionReviewWithoutReviewerAccount(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	m, tools := f.publish(t, f.signIn(t, f.user), firstTool)
	for _, descriptor := range [][]byte{nil, []byte(nextTool)} {
		if _, err := f.RequestConnectionReview(ctx, f.user, m, tools[0], descriptor, []domain.MemberID{f.admin}); err == nil {
			t.Fatal("expected descriptor check")
		}
	}
	r := f.share(t, m, tools[0])
	if r.ID == "" || time.Until(r.ExpiresAt) > 24*time.Hour || time.Until(r.ExpiresAt) < 23*time.Hour {
		t.Fatal(r)
	}
	next, err := f.ExpireConnectionReviewRequests(ctx)
	connectionOK(t, err)
	if !next.Equal(r.ExpiresAt) {
		t.Fatalf("next expiry %v, want %v", next, r.ExpiresAt)
	}
	got, err := f.ListConnectionReviewRequests(ctx, f.admin)
	connectionOK(t, err)
	if len(got) != 1 || got[0].ID != r.ID || got[0].Target != tools[0] || string(got[0].Descriptor) != firstTool {
		t.Fatal(got)
	}
	_, err = f.ListConnectionReviewRequests(ctx, f.user)
	connectionReason(t, err, "forbidden")
	var empty domain.ConnectionMember
	stale := r.Target
	stale.ReviewRevision++
	_, err = f.ReviewConnectionTool(ctx, f.admin, empty, stale, r.ID, "read")
	connectionReason(t, err, "request_changed")
	_, err = f.ReviewConnectionTool(ctx, f.admin, empty, r.Target, "", "read")
	if err == nil {
		t.Fatal("expected consent check")
	}
	_, err = f.ReviewConnectionTool(ctx, f.admin, empty, r.Target, r.ID, "read")
	connectionOK(t, err)
	f.pending(t, 0)
	approved, err := f.ListConnectionTools(ctx, f.user, m)
	connectionOK(t, err)
	if approved[0].ReviewRevision != 1 || approved[0].Class != "read" {
		t.Fatal(approved)
	}
}

func TestConnectionReviewDescriptorBound(t *testing.T) {
	f := newConnectionFixture(t)
	m := f.signIn(t, f.user)
	for _, size := range []int{1 << 20, 1<<20 + 1} {
		descriptor := append([]byte(firstTool), bytes.Repeat([]byte(" "), size-len(firstTool))...)
		var tools []domain.ConnectionTarget
		m, tools = f.publish(t, m, string(descriptor))
		_, err := f.RequestConnectionReview(f.Context, f.user, m, tools[0], descriptor, []domain.MemberID{f.admin})
		if size == 1<<20 {
			connectionOK(t, err)
		} else {
			connectionReason(t, err, "invalid")
		}
	}
}

func TestConnectionReviewSnapshotLifetime(t *testing.T) {
	for _, event := range []string{"withdraw", "supersede", "change", "remove", "signout", "signin", "needs_signin", "disable", "expire", "pending", "digest"} {
		t.Run(event, func(t *testing.T) {
			f := newConnectionFixture(t)
			ctx := f.Context
			m, tools := f.publish(t, f.signIn(t, f.user), firstTool)
			r := f.share(t, m, tools[0])
			m, _ = f.publish(t, m, firstTool, otherTool)
			own, err := f.ListOwnConnectionReviewRequests(ctx, f.user)
			connectionOK(t, err)
			if len(own) != 1 || own[0].ID != r.ID {
				t.Fatal(own)
			}
			other, err := f.ListOwnConnectionReviewRequests(ctx, f.admin)
			connectionOK(t, err)
			if len(other) != 0 {
				t.Fatal(other)
			}
			if withdrawErr := f.WithdrawConnectionReview(ctx, f.admin, r.ID); withdrawErr == nil {
				t.Fatal("expected owner check")
			}
			var keep int
			switch event {
			case "withdraw":
				err = f.WithdrawConnectionReview(ctx, f.user, r.ID)
			case "supersede":
				f.share(t, m, tools[0])
				keep = 1
			case "change":
				f.publish(t, m, nextTool)
			case "remove":
				f.publish(t, m)
			case "signout":
				err = f.SignOutConnection(ctx, f.user, f.ID, m.Epoch)
			case "signin":
				_, err = f.SignInConnection(ctx, f.user, f.ID, 1, m.Epoch, "new")
			case "needs_signin":
				err = f.ConnectionNeedsSignIn(ctx, f.user, m)
			case "disable":
				cfg := f.ConnectionConfig
				cfg.Disabled = true
				_, err = f.UpdateConnection(ctx, f.admin, f.ID, 1, cfg)
			case "expire":
				_, err = f.db.Exec("UPDATE connection_review_requests SET expires_at=1")
			case "pending":
				_, err = f.db.Exec("UPDATE members SET pending=1 WHERE id=?", f.user)
				keep = 1
			case "digest":
				_, err = f.db.Exec("UPDATE connection_review_requests SET descriptor=?", []byte(nextTool))
				keep = 1
			}
			connectionOK(t, err)
			_, err = f.ReviewConnectionTool(ctx, f.admin, domain.ConnectionMember{}, r.Target, r.ID, "read")
			connectionReason(t, err, "request_changed")
			if event == "expire" {
				got, e := f.ListConnectionReviewRequests(ctx, f.admin)
				connectionOK(t, e)
				if len(got) > 0 {
					t.Fatal(got)
				}
				next, err := f.ExpireConnectionReviewRequests(ctx)
				connectionOK(t, err)
				if !next.IsZero() {
					t.Fatalf("expected idle cleanup, got %v", next)
				}
			}
			f.pending(t, keep)
		})
	}
}

func TestConnectionReviewComparesRevision(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	m, tools := f.publish(t, f.signIn(t, f.admin), firstTool)
	u, shared := f.publish(t, f.signIn(t, f.user), firstTool)
	f.share(t, u, shared[0])
	_, err := f.ReviewConnectionTool(ctx, f.admin, m, tools[0], "", "other")
	connectionReason(t, err, "invalid")
	review, err := f.ReviewConnectionTool(ctx, f.admin, m, tools[0], "", "write")
	connectionOK(t, err)
	f.pending(t, 0)
	_, err = f.ReviewConnectionTool(ctx, f.admin, m, tools[0], "", "read")
	connectionReason(t, err, "target_changed")
	again, err := f.ReviewConnectionTool(ctx, f.admin, m, review, "", "write")
	connectionOK(t, err)
	if again.ReviewRevision != 2 {
		t.Fatal(again)
	}
	connectionReason(t, f.CheckConnectionTarget(ctx, f.admin, m, review), "target_changed")
	for _, edit := range []func(*domain.ConnectionTarget){
		func(c *domain.ConnectionTarget) { c.Generation++ },
		func(c *domain.ConnectionTarget) { c.MemberID = f.user },
		func(c *domain.ConnectionTarget) { c.ConnectionID += "1" },
		func(c *domain.ConnectionTarget) { c.Epoch += "1" },
		func(c *domain.ConnectionTarget) { c.Name += "1" },
		func(c *domain.ConnectionTarget) { c.ToolRevision++ },
		func(c *domain.ConnectionTarget) { c.Pin += "1" },
		func(c *domain.ConnectionTarget) { c.Class = "read" },
	} {
		stale := again
		edit(&stale)
		connectionReason(t, f.CheckConnectionTarget(ctx, f.admin, m, stale), "target_changed")
	}
}

func TestConnectionAuthorityAndAuditCommitTogether(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	m, tools := f.publish(t, f.signIn(t, f.admin), firstTool)
	review, err := f.ReviewConnectionTool(ctx, f.admin, m, tools[0], "", "read")
	connectionOK(t, err)
	entries, err := f.ListAudit(ctx, AuditQuery{Member: f.admin, Security: true, Limit: 10})
	connectionOK(t, err)
	if len(entries) != 3 || entries[0].Method != "connection.review.read" || entries[0].Target != f.ID+"/1/"+review.Pin+"/1" {
		t.Fatalf("audit %+v", entries)
	}
	for _, e := range entries {
		if strings.ContainsAny(e.Method, " \n") || e.At.IsZero() || e.Member != f.admin {
			t.Fatal(e)
		}
		for _, private := range []string{f.Label, f.Endpoint, m.Epoch, firstTool} {
			if strings.Contains(fmt.Sprint(e), private) {
				t.Fatal(e)
			}
		}
	}
	_, err = f.db.Exec(`CREATE TRIGGER reject_audit BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT,'audit test'); END`)
	connectionOK(t, err)
	if _, err = f.ReviewConnectionTool(ctx, f.admin, m, review, "", "write"); err == nil {
		t.Fatal("expected audit error")
	}
	cfg := f.ConnectionConfig
	cfg.Label = "Changed"
	if _, err = f.UpdateConnection(ctx, f.admin, f.ID, 1, cfg); err == nil {
		t.Fatal("expected audit error")
	}
	if err = f.SignOutConnection(ctx, f.admin, f.ID, m.Epoch); err == nil {
		t.Fatal("expected audit error")
	}
	connectionOK(t, f.CheckConnectionTarget(ctx, f.admin, m, review))
}

func TestConnectionListPublishesOneCompleteVersion(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	before := f.signIn(t, f.user)
	m, tools := f.publish(t, before, firstTool, otherTool)
	_, err := f.ReplaceConnectionTools(ctx, f.user, before, nil)
	connectionReason(t, err, "refresh_required")
	_, err = f.ListConnectionTools(ctx, f.user, before)
	connectionReason(t, err, "refresh_required")
	one := projection("fetch", nextTool)
	_, err = f.ReplaceConnectionTools(ctx, f.user, m, []domain.ConnectionTool{one, one})
	connectionReason(t, err, "invalid")
	got, err := f.ListConnectionTools(ctx, f.user, m)
	connectionOK(t, err)
	if !slices.Equal(got, tools) || m.ListRevision != 1 || m.ListedAt.IsZero() {
		t.Fatal(m, got)
	}
	m, got = f.publish(t, m, nextTool)
	if len(got) != 1 || got[0].Pin != one.Pin {
		t.Fatal(got)
	}
	empty, _ := f.publish(t, m)
	connectionReason(t, f.CheckConnectionTarget(ctx, f.user, empty, got[0]), "target_changed")
}

func TestConnectionTargetChangesOnRemovalAndReturn(t *testing.T) {
	f := newConnectionFixture(t)
	m, tools := f.publish(t, f.signIn(t, f.admin), firstTool)
	approved, err := f.ReviewConnectionTool(f.Context, f.admin, m, tools[0], "", "read")
	connectionOK(t, err)
	m, _ = f.publish(t, m)
	connectionReason(t, f.CheckConnectionTarget(f.Context, f.admin, m, approved), "target_changed")
	m, tools = f.publish(t, m, firstTool)
	if tools[0].ToolRevision <= approved.ToolRevision || tools[0].ReviewRevision != approved.ReviewRevision {
		t.Fatal(tools)
	}
	connectionReason(t, f.CheckConnectionTarget(f.Context, f.admin, m, approved), "target_changed")
}

func TestConnectionGenerationAndSignInFenceCalls(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	m, tools := f.publish(t, f.signIn(t, f.admin), firstTool)
	target, err := f.ReviewConnectionTool(ctx, f.admin, m, tools[0], "", "read")
	connectionOK(t, err)
	_, err = f.SignInConnection(ctx, f.admin, f.ID, 1, "", "other")
	connectionReason(t, err, "signin_required")
	_, err = f.SignInConnection(ctx, f.admin, f.ID, 1, m.Epoch, m.Epoch)
	connectionReason(t, err, "invalid")
	connectionOK(t, f.ConnectionNeedsSignIn(ctx, f.admin, m))
	connectionReason(t, f.CheckConnectionTarget(ctx, f.admin, m, target), "signin_required")
	configs, members, err := f.ConnectionFiles(ctx)
	connectionOK(t, err)
	if !slices.Equal(configs, []domain.Connection{f.Connection}) || len(members) != 1 || members[0].State != "needs_signin" || members[0].Epoch != m.Epoch {
		t.Fatal(configs, members)
	}
	next, err := f.SignInConnection(ctx, f.admin, f.ID, 1, m.Epoch, "new")
	connectionOK(t, err)
	connectionReason(t, f.SignOutConnection(ctx, f.admin, f.ID, m.Epoch), "signin_required")
	connectionReason(t, f.ConnectionNeedsSignIn(ctx, f.admin, m), "signin_required")
	next, _ = f.publish(t, next, firstTool)
	connectionReason(t, f.CheckConnectionTarget(ctx, f.admin, next, target), "target_changed")
	cfg := f.ConnectionConfig
	cfg.Label = "Next"
	c, err := f.UpdateConnection(ctx, f.admin, f.ID, 1, cfg)
	connectionOK(t, err)
	if c.Generation != 2 {
		t.Fatal(c)
	}
	connectionReason(t, f.CheckConnectionTarget(ctx, f.admin, next, target), "connection_changed")
	_, err = f.UpdateConnection(ctx, f.admin, f.ID, 1, cfg)
	connectionReason(t, err, "connection_changed")
	cfg.Disabled = true
	_, err = f.UpdateConnection(ctx, f.admin, f.ID, 2, cfg)
	connectionOK(t, err)
	_, err = f.SignInConnection(ctx, f.admin, f.ID, 3, "", "newer")
	connectionReason(t, err, "disabled")
	configs, members, err = f.ConnectionFiles(ctx)
	connectionOK(t, err)
	if len(configs) != 1 || !configs[0].Disabled || len(members) != 0 {
		t.Fatal(configs, members)
	}
	cfg.Disabled = false
	_, err = f.UpdateConnection(ctx, f.admin, f.ID, 3, cfg)
	connectionOK(t, err)
	disconnected, err := f.GetConnectionMember(ctx, f.admin, f.ID, 4)
	connectionOK(t, err)
	if disconnected.State != "" || disconnected.Epoch != "" {
		t.Fatal(disconnected)
	}
	next, err = f.SignInConnection(ctx, f.admin, f.ID, 4, "", "fresh")
	connectionOK(t, err)
	_, tools = f.publish(t, next, firstTool)
	if tools[0].ReviewRevision != 0 {
		t.Fatal(tools)
	}
}

func TestConnectionSignOutDropsToolsAndKeepsReview(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	m, tools := f.publish(t, f.signIn(t, f.admin), firstTool)
	old, err := f.ReviewConnectionTool(ctx, f.admin, m, tools[0], "", "write")
	connectionOK(t, err)
	connectionOK(t, f.SignOutConnection(ctx, f.admin, f.ID, m.Epoch))
	connectionReason(t, f.CheckConnectionTarget(ctx, f.admin, m, old), "signin_required")
	fresh, err := f.SignInConnection(ctx, f.admin, f.ID, 1, "", "fresh")
	connectionOK(t, err)
	list, err := f.ListConnectionTools(ctx, f.admin, fresh)
	connectionOK(t, err)
	if len(list) != 0 {
		t.Fatal(list)
	}
	fresh, tools = f.publish(t, fresh, firstTool)
	connectionReason(t, f.CheckConnectionTarget(ctx, f.admin, fresh, old), "target_changed")
	connectionOK(t, f.CheckConnectionTarget(ctx, f.admin, fresh, tools[0]))
}

func TestConnectionMemberRemovalAndMergeDropAccess(t *testing.T) {
	for _, event := range []string{"remove", "merge"} {
		t.Run(event, func(t *testing.T) {
			f := newConnectionFixture(t)
			ctx := f.Context
			m, tools := f.publish(t, f.signIn(t, f.user), firstTool)
			f.share(t, m, tools[0])
			if event == "remove" {
				connectionOK(t, f.DeleteMember(ctx, f.user, f.admin))
			} else {
				survivor := &domain.Member{DisplayName: "Cy", TailnetLogin: "cy@", Role: domain.RoleCollaborator}
				connectionOK(t, f.CreateMember(ctx, survivor))
				now := time.Now()
				connectionOK(t, f.CreateMergeCode(ctx, survivor.ID, "code", now, now.Add(time.Minute)))
				plan, err := f.PlanMerge(ctx, "code", f.user, "", now)
				connectionOK(t, err)
				p, err := f.ProposeMerge(ctx, MergeProposal{CodeHash: "code", Proposer: f.user, Keep: survivor.ID, Digest: plan.Digest, Now: now, Expires: now.Add(time.Minute)})
				connectionOK(t, err)
				_, err = f.AcceptMerge(ctx, MergeAccept{ProposalID: p.ProposalID, Caller: survivor.ID, Digest: plan.Digest, Now: now})
				connectionOK(t, err)
			}
			f.pending(t, 0)
			_, states, err := f.ConnectionFiles(ctx)
			connectionOK(t, err)
			if len(states) != 0 {
				t.Fatal(states)
			}
			_, err = f.SignInConnection(ctx, f.user, f.ID, 1, "", "fresh")
			connectionReason(t, err, "forbidden")
		})
	}
}

func TestConnectionNeedsSignInSurvivesConcurrentListPublish(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	m, tools := f.publish(t, f.signIn(t, f.user), firstTool)
	f.share(t, m, tools[0])
	current, _ := f.publish(t, m, firstTool)
	connectionOK(t, f.ConnectionNeedsSignIn(ctx, f.user, m))
	f.pending(t, 0)
	state, err := f.GetConnectionMember(ctx, f.user, f.ID, f.Generation)
	connectionOK(t, err)
	if state.State != "needs_signin" || !state.ListedAt.IsZero() {
		t.Fatal(state)
	}
	_, err = f.ListConnectionTools(ctx, f.user, current)
	connectionReason(t, err, "signin_required")
	entries, err := f.ListAudit(ctx, AuditQuery{Member: f.user, Security: true, Limit: 1})
	connectionOK(t, err)
	if len(entries) != 1 || entries[0].Method != "connection.needs_signin" {
		t.Fatalf("audit %+v", entries)
	}
	next, err := f.SignInConnection(ctx, f.user, f.ID, f.Generation, m.Epoch, "renewed")
	connectionOK(t, err)
	connectionReason(t, f.ConnectionNeedsSignIn(ctx, f.user, current), "signin_required")
	f.publish(t, next, firstTool)
}

func TestConnectionFailedRefreshPreservesUnchangedReviewRequest(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	m, tools := f.publish(t, f.signIn(t, f.user), firstTool, otherTool)
	r := f.share(t, m, tools[0])
	approved, err := f.ReviewConnectionTool(ctx, f.admin, domain.ConnectionMember{}, tools[0], r.ID, "read")
	connectionOK(t, err)
	r = f.share(t, m, approved)
	connectionOK(t, f.InvalidateConnectionTools(ctx, f.user, m))
	f.pending(t, 1)
	visible, err := f.ListConnectionReviewRequests(ctx, f.admin)
	connectionOK(t, err)
	own, err := f.ListOwnConnectionReviewRequests(ctx, f.user)
	connectionOK(t, err)
	if len(visible) != 0 || len(own) != 1 || own[0].ID != r.ID {
		t.Fatal(visible, own)
	}
	stopped, err := f.GetConnectionMember(ctx, f.user, f.ID, m.Generation)
	connectionOK(t, err)
	if !stopped.ListedAt.IsZero() || stopped.ListRevision <= m.ListRevision {
		t.Fatal(stopped)
	}
	for _, snapshot := range []domain.ConnectionMember{m, stopped} {
		connectionReason(t, f.CheckConnectionTarget(ctx, f.user, snapshot, approved), "refresh_required")
		_, err = f.ListConnectionTools(ctx, f.user, snapshot)
		connectionReason(t, err, "refresh_required")
	}
	_, err = f.ReviewConnectionTool(ctx, f.admin, domain.ConnectionMember{}, approved, r.ID, "write")
	connectionReason(t, err, "request_changed")
	retry, after := f.publish(t, stopped, firstTool, otherTool)
	if after[0] != approved || after[1] != tools[1] {
		t.Fatal(after)
	}
	connectionReason(t, f.InvalidateConnectionTools(ctx, f.user, stopped), "refresh_required")
	connectionOK(t, f.CheckConnectionTarget(ctx, f.user, retry, approved))
	requests, err := f.ListConnectionReviewRequests(ctx, f.admin)
	connectionOK(t, err)
	if len(requests) != 1 || requests[0].ID != r.ID || requests[0].ExpiresAt != r.ExpiresAt {
		t.Fatal(requests)
	}
	empty, _ := f.publish(t, retry)
	connectionReason(t, f.CheckConnectionTarget(ctx, f.user, empty, approved), "target_changed")
	f.pending(t, 0)
}

func TestConnectionSignInCommitsInitialToolsWithEpoch(t *testing.T) {
	f := newConnectionFixture(t)
	ctx := f.Context
	tool := projection("fetch", firstTool)
	m, err := f.SignInConnection(ctx, f.user, f.ID, f.Generation, "", "first", tool)
	connectionOK(t, err)
	if m.ListRevision != 1 || m.ListedAt.IsZero() {
		t.Fatal(m)
	}
	_, err = f.db.Exec(`CREATE TRIGGER stop_publish BEFORE INSERT ON connection_tools
		BEGIN SELECT RAISE(ABORT, 'stop'); END`)
	connectionOK(t, err)
	_, err = f.SignInConnection(ctx, f.user, f.ID, f.Generation, m.Epoch, "second", projection("save", otherTool))
	if err == nil {
		t.Fatal("expected publication error")
	}
	current, err := f.GetConnectionMember(ctx, f.user, f.ID, f.Generation)
	connectionOK(t, err)
	tools, err := f.ListConnectionTools(ctx, f.user, current)
	connectionOK(t, err)
	if current != m || len(tools) != 1 || tools[0].Pin != tool.Pin {
		t.Fatal(current, tools)
	}
	empty, err := f.SignInConnection(ctx, f.user, f.ID, f.Generation, m.Epoch, "third", []domain.ConnectionTool{}...)
	connectionOK(t, err)
	if empty.ListRevision != 1 || empty.ListedAt.IsZero() {
		t.Fatal(empty)
	}
}

func TestConnectionReviewRequiresParticipatingRequester(t *testing.T) {
	f := newConnectionFixture(t)
	m, tools := f.publish(t, f.signIn(t, f.user), firstTool)
	connectionOK(t, f.PutAssistantSettings(f.Context, f.user, AssistantSettings{Off: true}))
	_, err := f.RequestConnectionReview(f.Context, f.user, m, tools[0], []byte(firstTool), []domain.MemberID{f.admin})
	connectionReason(t, err, "forbidden")
	f.pending(t, 0)
}
