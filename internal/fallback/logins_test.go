package fallback

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

type loginWorld struct {
	db  *store.DB
	ids map[string]domain.MemberID
	ws  domain.WorkspaceID
}

func newLoginWorld(t *testing.T) *loginWorld {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "fallback.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	w := &loginWorld{db: db, ids: map[string]domain.MemberID{}}
	ws := &domain.Workspace{Name: "app"}
	if err := db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	w.ws = ws.ID
	for _, name := range []string{"Lena", "Ada", "Bo"} {
		m := &domain.Member{DisplayName: name, TailnetLogin: strings.ToLower(name) + "@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
		if err := db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		if err := db.GrantWorkspace(ctx, ws.ID, m.ID, ""); err != nil {
			t.Fatal(err)
		}
		w.ids[name] = m.ID
	}
	return w
}

func TestNamedCodexResume(t *testing.T) {
	w := newLoginWorld(t)
	ctx := t.Context()
	member := w.ids["Ada"]
	login, err := w.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: member, ID: "lgn-work000000", Agent: "codex", Name: "work", CreatedAt: time.Now()}, "")
	if err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{MemberID: member, AccountMemberID: member, HomeMemberID: member, AccountLogin: login.ID, Harness: "codex"}
	workspaces := []domain.WorkspaceID{w.ws}
	chosen := run.Account()
	if got, err := ResolveRunResume(ctx, w.db, member, run, workspaces, nil); err != nil || got != chosen {
		t.Fatal("did not retain named login")
	}
	if _, err := ResolveRunResume(ctx, w.db, w.ids["Lena"], run, workspaces, nil); err == nil {
		t.Fatal("another member reached a named login")
	}
	def := domain.AccountOf(member)
	for _, target := range []domain.Account{chosen, def} {
		if _, err := ResolveRunResume(ctx, w.db, member, run, workspaces, &target); err == nil {
			t.Fatal("reselected on resume")
		}
	}
	if err := w.db.DeleteAgentLogin(ctx, member, "codex", login.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveRunResume(ctx, w.db, member, run, workspaces, nil); err == nil {
		t.Fatal("missing login fell back")
	}
}
