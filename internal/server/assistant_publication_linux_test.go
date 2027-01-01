package server

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

func TestInstallLaunchRequest(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, edit, job := newApprovedEditor(t)
	i := s.installs
	ws := &domain.Workspace{Name: "project"}
	member := domain.MemberID(edit.Member)
	must(s.db.CreateWorkspace(ctx, ws))
	must(s.db.GrantWorkspace(ctx, ws.ID, member, ""))
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: member, Task: "test", Harness: "fake", Branch: "work", Mode: domain.LaunchTUI, Status: domain.RunProvisioning}
	must(s.db.CreateRun(ctx, run))
	pin := job.Edit
	pin.Action, pin.Scope, pin.Operation, pin.Session = "pin", "launch", "launch", string(run.ID)
	pin.Expected = edit.Generation
	grant := InstallLaunchGrant{Launch: draftterminal.Launch{Edit: edit, Pin: pin, Dir: t.TempDir()},
		EditorRevision: job.Edit.AuthorizationRevision, Image: "image", ImageDigest: strings.Repeat("b", 64)}
	want := InstallLaunchRequest{Cluster: edit.Cluster, Team: edit.Team, Member: edit.Member, Workspace: string(ws.ID), Session: pin.Session, Image: grant.Image,
		ControllerRevision: pin.ControllerRevision, MembershipRevision: pin.MembershipRevision, PermissionRevision: grant.EditorRevision}
	var calls int
	i.grants.RequestLaunch = func(ctx context.Context, got InstallLaunchRequest) error {
		calls++
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 10*time.Second || got != want {
			t.Fatalf("unexpected launch request %+v, deadline %v", got, deadline)
		}
		return nil
	}
	if _, err := i.resolve(ctx, pin.Session, grant.Image); !errors.Is(err, assistant.ErrInstallDenied) || calls != 1 {
		t.Fatalf("request without grant: %v, calls %d", err, calls)
	}
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	i.grants.RequestLaunch = func(ctx context.Context, _ InstallLaunchRequest) error {
		cancel()
		return ctx.Err()
	}
	if _, err := i.resolve(wait, pin.Session, grant.Image); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request: %v", err)
	}
	i.grants.RequestLaunch = func(ctx context.Context, _ InstallLaunchRequest) error {
		return s.GrantInstallLaunch(ctx, grant)
	}
	got, err := i.resolve(ctx, pin.Session, grant.Image)
	must(err)
	if got.Launch != grant.Launch {
		t.Fatal("did not use the committed grant")
	}
	i.grants.RequestLaunch = func(context.Context, InstallLaunchRequest) error {
		t.Fatal("requested another launch grant")
		return nil
	}
	_, err = i.resolve(ctx, pin.Session, grant.Image)
	must(err)
	grant.Launch.Pin.Expires = time.Now().Unix() - 1
	_, err = i.db.ExecContext(ctx, "UPDATE install_grants SET terms=? WHERE scope='launch' AND subject=?", mustJSON(t, grant), pin.Session)
	must(err)
	if _, err = i.resolve(ctx, pin.Session, grant.Image); !errors.Is(err, errInstallScope) {
		t.Fatalf("expired grant: %v", err)
	}
	must(s.RevokeInstallGrant(ctx, "launch", pin.Session, pin.AuthorizationRevision))
	if _, err = i.resolve(ctx, pin.Session, grant.Image); !errors.Is(err, assistant.ErrInstallDenied) {
		t.Fatalf("revoked grant: %v", err)
	}
	other := &domain.Member{DisplayName: "other", TailnetLogin: "other@", Role: domain.RoleCollaborator}
	must(s.db.CreateMember(ctx, other))
	shared := &domain.Run{WorkspaceID: ws.ID, MemberID: member, AccountMemberID: other.ID, Task: "test", Harness: "fake", Branch: "shared", Mode: domain.LaunchTUI, Status: domain.RunProvisioning}
	must(s.db.CreateRun(ctx, shared))
	if _, err = i.resolve(ctx, string(shared.ID), grant.Image); !errors.Is(err, assistant.ErrInstallDenied) {
		t.Fatalf("another account: %v", err)
	}
}

func TestInstallControllerChecksLiveBinding(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	db, err := store.OpenDurable(filepath.Join(dir, "server.db"))
	must(err)
	defer func() { _ = db.Close() }()
	objects, err := artifact.OpenLocal(dir)
	must(err)
	member := &domain.Member{DisplayName: "editor", TailnetLogin: "editor@", Color: "#3cb44b", Role: domain.RoleCollaborator}
	must(db.CreateMember(ctx, member))
	must(db.BindIdentity(ctx, &domain.Identity{Member: member.ID, Provider: "github", Subject: "10"}))
	ws := &domain.Workspace{Name: "project"}
	must(db.CreateWorkspace(ctx, ws))
	must(db.GrantWorkspace(ctx, ws.ID, member.ID, ""))
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "test", Harness: "fake", Branch: "work", Mode: domain.LaunchTUI, Status: domain.RunQueued}
	must(db.CreateRun(ctx, run))
	owner := draft.Owner{Cluster: "cluster", Team: "team", Member: string(member.ID)}
	var witness InstallIdentity
	var fence, released bool
	grants := InstallGrants{
		FenceEditor: func(_ context.Context, tx *sql.Tx, j assistant.InstallJob) error {
			if !fence || tx == nil || j.Edit.Operation != "reserved" {
				return errInstallScope
			}
			return nil
		},
		Released: func(_ context.Context, _ *sql.Tx, _ draft.Request, stop draft.Request) (assistant.InterruptGrant, error) {
			if !released {
				return assistant.InterruptGrant{}, errInstallScope
			}
			return assistant.InterruptGrant{Request: stop, WriterGeneration: witness.WriterGeneration, EditorReleased: true}, nil
		},
		Observe: func(context.Context, domain.MemberID) (InstallIdentity, error) { return witness, nil },
		Current: func(context.Context, *sql.Tx, draft.Request, draftterminal.Transfer) (int64, workerrecovery.Target, error) {
			t.Fatal("unexpected edit")
			return 0, workerrecovery.Target{}, nil
		},
		Images: stagedPublication{},
	}
	for _, remove := range []func(*InstallGrants){
		func(g *InstallGrants) { g.Observe = nil },
		func(g *InstallGrants) { g.Current = nil },
		func(g *InstallGrants) { g.FenceEditor = nil },
		func(g *InstallGrants) { g.Released = nil },
		func(g *InstallGrants) { g.Images = nil },
	} {
		partial := grants
		remove(&partial)
		if c, createErr := NewInstallController(owner.Cluster, owner.Team, &partial); createErr == nil || c != nil {
			t.Fatal("enabled with incomplete controller inputs")
		}
	}
	control, err := NewInstallController(owner.Cluster, owner.Team, &grants)
	must(err)
	workers := &WorkerSessions{Team: owner.Team, Environment: func(context.Context, string, string) (string, error) { t.Fatal("unconfirmed program"); return "", nil }}
	cfg := Config{Workers: workers, DurableCommits: true, AssistantSandbox: true}
	s := &Server{db: db, assistant: assistant.New(assistant.Config{Sandbox: true, Store: db})}
	defer s.assistant.BeginClose()
	if _, err = control.prepare(ctx, s, &cfg, objects); err == nil || cfg.Workers != workers {
		t.Fatal("enabled without membership history")
	}
	must(db.StartMembershipHistory(ctx))
	cfg.AssistantSandbox = false
	if _, err = control.prepare(ctx, s, &cfg, objects); err == nil || cfg.Workers != workers {
		t.Fatal("enabled without isolation")
	}
	cfg.AssistantSandbox = true
	workers.Team = "other"
	if _, err = control.prepare(ctx, s, &cfg, objects); err == nil || cfg.Workers != workers {
		t.Fatal("enabled on another team's workers")
	}
	workers.Team = owner.Team
	s.installs, err = control.prepare(ctx, s, &cfg, objects)
	must(err)
	if cfg.Workers == workers {
		t.Fatal("missing publication resolver")
	}

	_, changes, err := db.MembershipHistory(ctx, nil)
	must(err)
	if len(changes) != 1 || changes[0].After == nil {
		t.Fatal("missing membership")
	}
	binding := changes[0]
	evidence := InstallIdentity{Cluster: owner.Cluster, Team: owner.Team, Member: member.ID, Subject: binding.Subject, Binding: *binding.After, WriterGeneration: 2}
	witness = evidence
	expires := time.Now().Add(time.Hour).Unix()
	editor := InstallEditorGrant{InstallAuthority: assistant.InstallAuthority{
		Member: member.ID, Team: owner.Team, Cluster: owner.Cluster, Session: "editor", ControllerRevision: evidence.WriterGeneration, MembershipRevision: binding.Sequence, PermissionRevision: 3}, Expires: expires}
	pin := draft.Request{Owner: owner, Version: 1, ControllerRevision: evidence.WriterGeneration, MembershipRevision: binding.Sequence, AuthorizationRevision: 4, Session: string(run.ID), Draft: "draft",
		Operation: "launch", Action: "pin", Scope: "launch", Expected: 1, ArgumentDigest: strings.Repeat("a", 64), Expires: expires}
	edit := draftterminal.Edit{Owner: owner, Draft: pin.Draft, Generation: pin.Expected, Operation: "install-proposal"}
	launch := InstallLaunchGrant{EditorRevision: editor.PermissionRevision, Launch: draftterminal.Launch{Edit: edit, Pin: pin, Dir: filepath.Join(dir, "pin")}, Image: "image", ImageDigest: strings.Repeat("b", 64)}
	check := func(session, image string, allowed bool) {
		t.Helper()
		digest, launchErr := cfg.Workers.Environment(ctx, session, image)
		var missing *WorkerPublicationError
		if launchErr == nil || digest != "" || (errors.As(launchErr, &missing) && missing.Result.Failure == "missing") != allowed {
			t.Fatalf("session %q image %q allowed=%t, got %v", session, image, allowed, launchErr)
		}
	}
	check(pin.Session, launch.Image, false)
	if s.GrantInstallLaunch(ctx, launch) == nil {
		t.Fatal("granted launch without editor")
	}
	stale := editor
	stale.MembershipRevision++
	if s.GrantInstallEditor(ctx, stale) == nil {
		t.Fatal("accepted stale membership revision")
	}
	must(s.RevokeInstallGrant(ctx, "edit", owner.Member, editor.PermissionRevision-1))
	late := editor
	late.PermissionRevision--
	if s.GrantInstallEditor(ctx, late) == nil {
		t.Fatal("accepted a grant after its revocation")
	}
	must(s.GrantInstallEditor(ctx, editor))
	check(pin.Session, launch.Image, false)
	other := &domain.Member{DisplayName: "other", TailnetLogin: "other@", Role: domain.RoleCollaborator}
	must(db.CreateMember(ctx, other))
	must(db.GrantWorkspace(ctx, ws.ID, other.ID, ""))
	otherRun := &domain.Run{WorkspaceID: ws.ID, MemberID: other.ID, Task: "test", Harness: "fake", Branch: "other", Mode: domain.LaunchTUI, Status: domain.RunQueued}
	must(db.CreateRun(ctx, otherRun))
	foreign := launch
	foreign.Launch.Pin.Session = string(otherRun.ID)
	if s.GrantInstallLaunch(ctx, foreign) == nil {
		t.Fatal("granted another member's run")
	}
	must(s.GrantInstallLaunch(ctx, launch))
	check(pin.Session, launch.Image, true)
	check(pin.Session, "other", false)
	check(foreign.Launch.Pin.Session, launch.Image, false)
	if _, _, err = s.ReserveInstall(ctx, edit); err == nil {
		t.Fatal("picked up missing proposal")
	}
	job := assistant.InstallJob{Edit: draft.Request{Owner: owner, Version: 1, Action: "edit", Scope: "edit", Operation: "reserved",
		Session: editor.Session, Draft: edit.Draft, ControllerRevision: editor.ControllerRevision, MembershipRevision: editor.MembershipRevision,
		AuthorizationRevision: editor.PermissionRevision, Expires: expires, ArgumentDigest: pin.ArgumentDigest}}
	reserve := func(commit bool) error {
		tx, txErr := s.installs.db.BeginTx(ctx, nil)
		if txErr != nil {
			t.Fatal(txErr)
		}
		defer func() { _ = tx.Rollback() }()
		if reserveErr := s.installs.reserve(ctx, tx, job); reserveErr != nil {
			return reserveErr
		}
		if commit {
			return tx.Commit()
		}
		return nil
	}
	if !errors.Is(reserve(true), errInstallScope) {
		t.Fatal("reserved without a worker")
	}
	fence = true
	must(reserve(false))
	must(reserve(true))
	if reserve(true) == nil {
		t.Fatal("reserved the same operation twice")
	}
	job.Edit.Session = "other"
	tx, err := s.installs.db.BeginTx(ctx, nil)
	must(err)
	_, _, routeErr := s.installs.current(ctx, tx, job.Edit, draftterminal.Transfer{})
	must(tx.Rollback())
	if routeErr == nil {
		t.Fatal("accepted a different editor")
	}

	for _, change := range []func(){
		func() { witness.WriterGeneration = 0 },
		func() { witness.WriterGeneration++ },
		func() { witness.Cluster = "other" },
		func() { witness.Team = "other" },
		func() { witness.Member = "another" },
		func() { witness.Subject = "11" },
	} {
		witness = evidence
		change()
		check(pin.Session, launch.Image, false)
	}
	witness = evidence
	check(pin.Session, launch.Image, true)
	altered := launch
	altered.Image = "another"
	if s.GrantInstallLaunch(ctx, altered) == nil {
		t.Fatal("replaced launch terms at the same revision")
	}
	resolved, err := s.installs.resolve(ctx, pin.Session, launch.Image)
	must(err)
	unapproved := draft.Result{Owner: owner, Version: 1, Draft: pin.Draft, Operation: pin.Operation, Generation: pin.Expected, Status: "pinned", Digest: launch.ImageDigest, Total: 1}
	if resolved.Check(ctx, unapproved) == nil {
		t.Fatal("accepted a pin without an approved install")
	}
	must(s.RevokeInstallGrant(ctx, "launch", pin.Session, pin.AuthorizationRevision))
	check(pin.Session, launch.Image, false)
	if _, _, err = resolved.Publisher.Pin(ctx, resolved.Launch, resolved.ImageDigest); err == nil {
		t.Fatal("used a grant revoked after resolution")
	}
	if s.GrantInstallLaunch(ctx, launch) == nil {
		t.Fatal("revived revoked launch")
	}
	previous := launch
	previous.Launch.Pin.AuthorizationRevision++
	previous.Launch.Pin.Operation = "previous"
	previous.Launch.Pin.Expected++
	previous.Launch.Pin.PreviousGeneration = pin.Expected
	previous.Launch.Pin.PreviousDigest = launch.ImageDigest
	if s.GrantInstallLaunch(ctx, previous) == nil {
		t.Fatal("selected a previous version without consent")
	}
	previous.AllowPrevious = true
	must(s.GrantInstallLaunch(ctx, previous))
	must(s.RevokeInstallGrant(ctx, "launch", pin.Session, pin.AuthorizationRevision))
	if s.GrantInstallLaunch(ctx, launch) == nil {
		t.Fatal("accepted reordered launch grant")
	}
	check(pin.Session, launch.Image, true)
	must(s.RevokeInstallGrant(ctx, "edit", owner.Member, editor.PermissionRevision))
	check(pin.Session, launch.Image, false)
	if s.GrantInstallEditor(ctx, editor) == nil {
		t.Fatal("revived revoked editor")
	}
	newer := editor
	newer.PermissionRevision++
	must(s.GrantInstallEditor(ctx, newer))
	check(pin.Session, launch.Image, false)
	previous.EditorRevision = newer.PermissionRevision
	previous.Launch.Pin.AuthorizationRevision++
	previous.Launch.Pin.Operation = "renew"
	must(s.GrantInstallLaunch(ctx, previous))
	check(pin.Session, launch.Image, true)
	if s.GrantInstallEditor(ctx, editor) == nil {
		t.Fatal("accepted reordered editor grant")
	}
	_, err = db.SetMemberRole(ctx, member.ID, domain.RoleViewer, "")
	must(err)
	check(pin.Session, launch.Image, false)
	_, changes, err = db.MembershipHistory(ctx, nil)
	must(err)
	last := changes[len(changes)-1]
	witness.Binding = *last.After
	newer.MembershipRevision = last.Sequence
	newer.PermissionRevision++
	if s.GrantInstallEditor(ctx, newer) == nil {
		t.Fatal("viewer received edit permission")
	}
	start := job.Edit
	start.Session = editor.Session
	stop := start
	stop.Action, stop.Operation, stop.Expected = "interrupt", "retire", 1
	stop.MembershipRevision, stop.AuthorizationRevision = last.Sequence, newer.PermissionRevision
	tx, err = s.installs.db.BeginTx(ctx, nil)
	must(err)
	defer func() { _ = tx.Rollback() }()
	if _, err = s.installs.interrupt(ctx, tx, start, stop); err == nil {
		t.Fatal("retired active editor")
	}
	released = true
	got, err := s.installs.interrupt(ctx, tx, start, stop)
	must(err)
	if !got.EditorReleased || got.Request != stop {
		t.Fatal("missing editor release")
	}
}
