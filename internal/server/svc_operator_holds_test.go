package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestOperatorHoldRefusesAResumeUntilItsRelease(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	root := t.TempDir()
	s, err := New(ctx, Config{DataDir: root, Runtime: carryRuntime{}, StandardImage: "busybox:1.36"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	admin := &domain.Member{DisplayName: "Admin", TailnetLogin: "admin@example.test", Role: domain.RoleSuperAdmin}
	if err = s.db.CreateMember(ctx, admin); err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "held", BaseBranch: "main", OwnerID: admin.ID}
	if err = s.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if _, err = s.git.InitWorkspaceRepo(ctx, ws.ID); err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.sched.Start(ctx) }()
	select {
	case <-s.Recovered():
	case <-time.After(30 * time.Second):
		t.Fatal("the server did not recover its sessions")
	}
	dev := &domain.Member{DisplayName: "Dev", TailnetLogin: "dev@example.test", Role: domain.RoleCollaborator}
	if err = s.db.CreateMember(ctx, dev); err != nil {
		t.Fatal(err)
	}
	if err = s.db.GrantWorkspace(ctx, ws.ID, dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	finished := time.Now().UTC()
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: dev.ID, Task: "task", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunCompleted, FinishedAt: &finished}
	if err = s.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	svc := &operatorService{d: Deps{Store: s.db, Runs: s.sched, DataDir: root}}
	post := func(handler http.HandlerFunc, body string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.SetPathValue("run", string(run.ID))
		w := httptest.NewRecorder()
		handler(w, r)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	resumeAs := func(member domain.MemberID, account string) *protocol.Error {
		t.Helper()
		params, merr := json.Marshal(protocol.RunResumeParams{RunID: string(run.ID), AccountMemberID: account})
		if merr != nil {
			t.Fatal(merr)
		}
		_, perr := s.ssh.Local(member).Call(ctx, protocol.MethodRunResume, params)
		return perr
	}
	resume := func(member domain.MemberID) *protocol.Error { return resumeAs(member, "") }
	adminReleases := func() int {
		t.Helper()
		releases, lerr := s.db.ListAudit(ctx, store.AuditQuery{Method: "operator.release", Limit: 10})
		if lerr != nil {
			t.Fatal(lerr)
		}
		n := 0
		for _, r := range releases {
			switch {
			case r.Member == "" && r.Via == "operator":
			case r.Member == admin.ID && r.Via == sshd.ViaDashboard:
				n++
			default:
				t.Fatalf("release audit: %+v", r)
			}
		}
		return n
	}

	for body, want := range map[string]int{
		`{"source":"provider"}`:                    http.StatusConflict,
		`{"source":"other","reason":"r"}`:          http.StatusConflict,
		`{"source":"provider","reason":"r","x":1}`: http.StatusBadRequest,
	} {
		if code, text := post(svc.holdSession, body); code != want {
			t.Fatalf("hold %s: %d %s, want %d", body, code, text, want)
		}
	}
	if code, text := post(svc.holdSession, `{"source":"provider","reason":"report 1"}`); code != http.StatusNoContent {
		t.Fatalf("hold: %d %s", code, text)
	}
	list := httptest.NewRecorder()
	svc.listHolds(list, httptest.NewRequest(http.MethodGet, "/", nil))
	var holds []heldSession
	if err = json.Unmarshal(list.Body.Bytes(), &holds); err != nil || len(holds) != 1 || holds[0].RunID != string(run.ID) ||
		holds[0].Source != store.HoldProvider || holds[0].Reason != "report 1" {
		t.Fatalf("holds: %s, %v", list.Body, err)
	}
	const providerRefusal = "Paused by the operator: report 1. Only the operator can resume it."
	for who, member := range map[string]domain.MemberID{"the owner": dev.ID, "an admin": admin.ID} {
		if perr := resume(member); perr == nil || perr.Code != protocol.CodeInvalidState || perr.Message != providerRefusal {
			t.Fatalf("resume by %s of a session held for a provider: %+v", who, perr)
		}
	}
	if code, text := post(svc.holdSession, `{"source":"detector","reason":"weaker"}`); code != http.StatusConflict {
		t.Fatalf("a detector's hold over a provider's: %d %s", code, text)
	}
	if code, text := post(svc.releaseSession, `{}`); code != http.StatusConflict {
		t.Fatalf("release with no reason: %d %s", code, text)
	}
	if code, text := post(svc.releaseSession, `{"reason":"report withdrawn"}`); code != http.StatusNoContent {
		t.Fatalf("release: %d %s", code, text)
	}

	if code, text := post(svc.holdSession, `{"source":"detector","reason":"review 2"}`); code != http.StatusNoContent {
		t.Fatalf("a detector's hold: %d %s", code, text)
	}
	if perr := resume(dev.ID); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != "Paused by the operator: review 2. An admin can resume it." {
		t.Fatalf("resume by a member who is not an admin: %+v", perr)
	}
	if _, held := s.sched.OperatorHold(run.ID); !held {
		t.Fatal("a refused resume ended the hold")
	}
	// An admin's resume that is refused for another reason keeps the hold.
	if perr := resumeAs(admin.ID, "mem-unknown"); perr == nil || strings.HasPrefix(perr.Message, "Paused by the operator") {
		t.Fatalf("an admin's resume on an unknown member's login: %+v", perr)
	}
	if _, held := s.sched.OperatorHold(run.ID); !held || adminReleases() != 0 {
		t.Fatalf("an admin's refused resume: held %v, %d releases in the admin's name", held, adminReleases())
	}
	perr := resume(admin.ID)
	if perr != nil && strings.HasPrefix(perr.Message, "Paused by the operator") {
		t.Fatalf("an admin's resume of a detector's hold: %+v", perr)
	}
	// The hold ends exactly when the resume worked.
	want := 0
	if perr == nil {
		want = 1
	}
	if _, held := s.sched.OperatorHold(run.ID); held != (perr != nil) || adminReleases() != want {
		t.Fatalf("an admin's resume answered %+v: held %v, %d releases in the admin's name", perr, held, adminReleases())
	}
}
