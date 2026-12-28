package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	mirrorservice "github.com/cloudfield-ai/cloudfield/internal/mirror"
	"github.com/cloudfield-ai/cloudfield/internal/pictures"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/webgate"
)

// The gateway serves a member's picture to whoever sees the member and a
// workspace's icon to whoever reaches the workspace, as the image it is;
// to anyone else either reads exactly as one that does not exist, and a
// caller signed out gets neither.
func TestPictureRoutesAnswerOnlyWhatTheCallerSees(t *testing.T) {
	t.Parallel()
	e := newScopedTestEnv(t, nil)
	ctx := t.Context()
	_, cy := addMember(t, e, "Cy", domain.RoleCollaborator, false)
	_, di := addMember(t, e, "Di", domain.RoleCollaborator, false)
	if err := e.db.GrantWorkspace(ctx, e.ws.ID, cy.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	for _, m := range []*domain.Member{cy, di} {
		if _, err := e.db.StoreMemberPicture(ctx, m.ID, &store.Picture{GitHubID: 7, SHA256: strings.Repeat("c", 64),
			ContentType: "image/png", Bytes: []byte("png of " + m.DisplayName)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.SetWorkspaceIconOwner(ctx, e.ws.ID, "octocat"); err != nil {
		t.Fatal(err)
	}
	icon := &store.Picture{GitHubID: 1, SHA256: strings.Repeat("a", 64), ContentType: "image/gif", Bytes: []byte("gif of octocat")}
	if _, err := e.db.StoreOwnerPicture(ctx, "octocat", icon); err != nil {
		t.Fatal(err)
	}
	get := func(as *domain.Member, path, etag string) *httptest.ResponseRecorder {
		t.Helper()
		g, err := webgate.New(webgate.Config{Authorize: func(*http.Request, bool) (webgate.Backend, *webgate.Refusal) {
			if as == nil {
				return nil, &webgate.Refusal{Status: http.StatusUnauthorized, Error: &protocol.Error{Code: protocol.CodeDenied, Message: "sign in"}}
			}
			return localBackend{e.srv.Local(as.ID)}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = g.Close() })
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req)
		return rec
	}
	iconPath := "/api/v1/workspace/" + string(e.ws.ID) + "/icon"
	picturePath := func(m *domain.Member) string { return "/api/v1/member/" + string(m.ID) + "/picture" }

	rec := get(cy, iconPath, "")
	h := rec.Header()
	if rec.Code != http.StatusOK || rec.Body.String() != "gif of octocat" || h.Get("Content-Type") != "image/gif" ||
		h.Get("ETag") != `"`+icon.SHA256+`"` || h.Get("Cache-Control") != "private" || h.Get("X-Content-Type-Options") != "nosniff" ||
		h.Get("Content-Security-Policy") != "sandbox" {
		t.Fatalf("Cy's workspace icon = %d %v %q", rec.Code, h, rec.Body)
	}
	if rec = get(cy, iconPath, `"`+icon.SHA256+`"`); rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Fatalf("Cy's workspace icon again = %d %q, want 304", rec.Code, rec.Body)
	}
	missing := get(cy, "/api/v1/workspace/ws-missing/icon", "")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("a missing workspace's icon = %d %q", missing.Code, missing.Body)
	}
	if rec = get(di, iconPath, ""); rec.Code != missing.Code || rec.Body.String() != missing.Body.String() {
		t.Fatalf("Di's icon of a workspace Di does not reach = %d %q, want what a missing one gets: %q", rec.Code, rec.Body, missing.Body)
	}
	if rec = get(nil, iconPath, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("the icon signed out = %d %q", rec.Code, rec.Body)
	}

	if rec = get(cy, picturePath(cy), ""); rec.Code != http.StatusOK || rec.Body.String() != "png of Cy" || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("Cy's own picture = %d %q", rec.Code, rec.Body)
	}
	if rec = get(e.member, picturePath(di), ""); rec.Code != http.StatusOK || rec.Body.String() != "png of Di" {
		t.Fatalf("Di's picture to a super admin = %d %q", rec.Code, rec.Body)
	}
	for name, path := range map[string]string{"Di's, whom Cy does not see,": picturePath(di), "Ada's, who has none,": picturePath(e.member),
		"nobody's": "/api/v1/member/mem-nobody/picture"} {
		if rec = get(cy, path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s picture to Cy = %d %q, want 404", name, rec.Code, rec.Body)
		}
	}
	if rec = get(nil, picturePath(cy), ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a picture signed out = %d %q", rec.Code, rec.Body)
	}

	refresh := func(as *domain.Member, of *domain.Member) *protocol.Error {
		params, _ := json.Marshal(protocol.MemberPictureParams{MemberID: string(of.ID)})
		_, perr := e.srv.Local(as.ID).Call(ctx, protocol.MethodMemberPictureRefresh, params)
		return perr
	}
	for name, c := range map[string]struct {
		as, of *domain.Member
		code   int
	}{
		"Cy refreshing Di, whom Cy does not see":        {cy, di, protocol.CodeNotFound},
		"Cy refreshing Ada":                             {cy, e.member, protocol.CodeDenied},
		"Cy refreshing Cy on a server without pictures": {cy, cy, protocol.CodeUnavailable},
	} {
		if perr := refresh(c.as, c.of); perr == nil || perr.Code != c.code {
			t.Errorf("%s = %v, want code %d", name, perr, c.code)
		}
	}
}

// held is a GitHub that answers nothing until it is closed.
type held chan struct{}

func (h held) RoundTrip(r *http.Request) (*http.Response, error) {
	select {
	case <-h:
	case <-r.Context().Done():
	}
	return nil, errors.New("offline")
}

// Setting a workspace's origin answers before GitHub is asked about its
// new owner, so with no icon even when the server has the owner's picture
// for another workspace; the icon follows once GitHub was asked, or at
// once when the origin names no owner, and every member who reaches the
// workspace hears of each change.
func TestWorkspaceOriginAnswersBeforeItsNewIcon(t *testing.T) {
	t.Parallel()
	github := make(held)
	var svc *pictures.Service
	e := newScopedTestEnv(t, func(c *Config) {
		svc = pictures.New(c.Store.(*store.DB), c.Bus, github)
		c.Services.Pictures = svc
	})
	t.Cleanup(func() { _ = svc.Close() })
	ctx := t.Context()
	if _, err := e.db.StoreOwnerPicture(ctx, "octocat", &store.Picture{GitHubID: 1, SHA256: strings.Repeat("a", 64),
		ContentType: "image/png", Bytes: []byte("png of octocat"), CheckedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeWorkspaceIconChanged}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	for _, c := range []struct{ origin, icon string }{{"git@github.com:octocat/app.git", "aaaaaaaaaaaa"}, {"", ""}} {
		params, _ := json.Marshal(protocol.WorkspaceOriginParams{WorkspaceID: string(e.ws.ID), Origin: c.origin})
		raw, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodWorkspaceOrigin, params)
		var out protocol.WorkspaceOriginResult
		if perr != nil || json.Unmarshal(raw, &out) != nil || out.Workspace.Icon != "" {
			t.Fatalf("origin %q answered %s %v, want no icon yet", c.origin, raw, perr)
		}
		if c.icon != "" {
			close(github)
		}
		select {
		case ev := <-sub.Events():
			if p := ev.Payload.(events.WorkspaceIconChangedPayload); ev.WorkspaceID != e.ws.ID || p.Icon != c.icon {
				t.Fatalf("after origin %q: %+v in %s, want icon %q in %s", c.origin, p, ev.WorkspaceID, c.icon, e.ws.ID)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no workspace.icon.changed after origin %q", c.origin)
		}
	}
}

// Importing a workspace from a GitHub repository answers before GitHub is
// asked about its owner, so with no icon even when the server has the
// owner's picture for another workspace.
func TestWorkspaceImportAnswersBeforeItsIcon(t *testing.T) {
	t.Parallel()
	var svc *pictures.Service
	e, _, _, _ := workspaceImportEnv(t, true, func(c *Config, _ *mirrorservice.Config) {
		svc = pictures.New(c.Store.(pictures.Store), c.Bus, make(held))
		c.Services.Pictures = svc
	})
	t.Cleanup(func() { _ = svc.Close() })
	if _, err := e.db.StoreOwnerPicture(t.Context(), "upstream", &store.Picture{GitHubID: 2, SHA256: strings.Repeat("b", 64),
		ContentType: "image/png", Bytes: []byte("png of upstream"), CheckedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	var imported protocol.WorkspaceImportResult
	if err := controlClient(t, e).Call(protocol.MethodWorkspaceImport, workspaceImportParams("iconed"), &imported); err != nil {
		t.Fatal(err)
	}
	if imported.Workspace.Icon != "" {
		t.Fatalf("import answered %+v, want no icon before GitHub answers", imported.Workspace)
	}
}

type pictureCalls struct {
	mu         sync.Mutex
	members    []domain.MemberID
	workspaces []domain.WorkspaceID
	refreshed  []domain.MemberID
}

func (p *pictureCalls) Member(m domain.MemberID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.members = append(p.members, m)
}

func (p *pictureCalls) Workspace(_ context.Context, w domain.WorkspaceID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.workspaces = append(p.workspaces, w)
	return nil
}

func (p *pictureCalls) Refresh(_ context.Context, m domain.MemberID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refreshed = append(p.refreshed, m)
	return errors.New("GitHub answered 503 Service Unavailable")
}

// fetched is the members whose pictures were asked for.
func (p *pictureCalls) fetched() []domain.MemberID {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.members)
}

// A super admin refreshes anyone's picture and hears GitHub's failure as
// it is; setting a workspace's origin fetches its icon; the server says
// it serves pictures.
func TestPictureRefreshAndIconTriggers(t *testing.T) {
	t.Parallel()
	calls := &pictureCalls{}
	e := newScopedTestEnv(t, func(c *Config) { c.Services.Pictures = calls })
	ctx := t.Context()
	_, cy := addMember(t, e, "Cy", domain.RoleCollaborator, false)
	params, _ := json.Marshal(protocol.MemberPictureParams{MemberID: string(cy.ID)})
	_, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodMemberPictureRefresh, params)
	if perr == nil || perr.Code != protocol.CodeUnavailable || perr.Message != "member.picture.refresh: GitHub answered 503 Service Unavailable" {
		t.Fatalf("refresh = %v, want GitHub's failure as it is", perr)
	}
	params, _ = json.Marshal(protocol.WorkspaceOriginParams{WorkspaceID: string(e.ws.ID), Origin: "git@github.com:octocat/app.git"})
	if _, perr = e.srv.Local(e.member.ID).Call(ctx, protocol.MethodWorkspaceOrigin, params); perr != nil {
		t.Fatal(perr)
	}
	if len(calls.refreshed) != 1 || calls.refreshed[0] != cy.ID || len(calls.workspaces) != 1 || calls.workspaces[0] != e.ws.ID {
		t.Fatalf("calls = %+v", calls)
	}
	raw, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodServerInfo, json.RawMessage(`{}`))
	var info protocol.ServerInfoResult
	if perr != nil || json.Unmarshal(raw, &info) != nil || !strings.Contains(strings.Join(info.Features, " "), protocol.FeatureMemberPictures) {
		t.Fatalf("server.info = %s %v, want %s", raw, perr, protocol.FeatureMemberPictures)
	}
}
