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
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

func TestInstallControllerChecksLiveBinding(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.OpenDurable(filepath.Join(dir, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	objects, err := artifact.OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "editor", TailnetLogin: "editor@", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	if err = db.BindIdentity(ctx, &domain.Identity{Member: member.ID, Provider: "github", Subject: "10"}); err != nil {
		t.Fatal(err)
	}
	binding, err := db.LookupMembership(ctx, "github", "10")
	if err != nil || binding == nil {
		t.Fatal(err)
	}
	owner := draft.Owner{Cluster: "cluster", Team: "team", Member: string(member.ID)}
	evidence := InstallWitness{Access: assistant.InstallAccess{InstallAuthority: assistant.InstallAuthority{
		Member: member.ID, Team: owner.Team, Cluster: owner.Cluster, Session: "editor", ControllerRevision: 2, PermissionRevision: 3}, Granted: true},
		Subject: "10", Binding: *binding, WriterGeneration: 2}
	witness := evidence
	pin := draft.Request{Owner: owner, Version: 1, ControllerRevision: 2, MembershipRevision: 1, AuthorizationRevision: 4, Session: "run", Draft: "draft",
		Operation: "launch", Action: "pin", Scope: "launch", Expected: 1, ArgumentDigest: strings.Repeat("a", 64), Expires: time.Now().Add(time.Hour).Unix()}
	launch := draftterminal.Launch{Edit: draftterminal.Edit{Owner: owner, Draft: pin.Draft, Generation: 1, Operation: "install-proposal"}, Pin: pin, Dir: filepath.Join(dir, "pin")}
	control := InstallController{Cluster: owner.Cluster,
		AuthorizeInterrupt: func(context.Context, *sql.Tx, draft.Request, draft.Request) (assistant.InterruptGrant, error) {
			return assistant.InterruptGrant{}, errInstallScope
		},
		Observe: func(_ context.Context, _ *sql.Tx, _ domain.MemberID) (InstallWitness, error) { return witness, nil },
		Reserve: func(context.Context, *sql.Tx, assistant.InstallJob) error {
			t.Fatal("reserved without approval")
			return nil
		},
		Current: func(context.Context, *sql.Tx, draft.Request, draftterminal.Transfer) (int64, workerrecovery.Target, error) {
			t.Fatal("unexpected edit")
			return 0, workerrecovery.Target{}, nil
		},
		Source: stagedPublication{pin: pin},
		Resolve: func(context.Context, string, string) (InstallLaunch, error) {
			return InstallLaunch{Launch: launch, ImageDigest: strings.Repeat("b", 64), Stage: func(context.Context, draft.Result, vmimage.Disk) error { t.Fatal("staged missing draft"); return nil }}, nil
		}}
	workers := &WorkerSessions{Team: owner.Team, Environment: func(context.Context, string, string) (string, error) { t.Fatal("unconfirmed program"); return "", nil }}
	cfg := Config{Workers: workers, DurableCommits: true, AssistantSandbox: true}
	s := &Server{db: db}
	if _, err = control.prepare(ctx, s, &cfg, objects); err == nil || cfg.Workers != workers {
		t.Fatal("enabled without membership history")
	}
	if err = db.StartMembershipHistory(ctx); err != nil {
		t.Fatal(err)
	}
	cfg.AssistantSandbox = false
	if _, err = control.prepare(ctx, s, &cfg, objects); err == nil {
		t.Fatal("enabled without isolation")
	}
	cfg.AssistantSandbox = true
	if s.installs, err = control.prepare(ctx, s, &cfg, objects); err != nil || cfg.Workers == workers {
		t.Fatal("prepare", err)
	}
	if _, _, err = s.ReserveInstall(ctx, launch.Edit); err == nil {
		t.Fatal("picked up missing proposal")
	}
	check := func(allowed bool) {
		t.Helper()
		digest, launchErr := cfg.Workers.Environment(ctx, "run", "image")
		var missing *WorkerPublicationError
		if launchErr == nil || digest != "" || (errors.As(launchErr, &missing) && missing.Result.Failure == "missing") != allowed {
			t.Fatalf("launch allowed=%t, got %v", allowed, launchErr)
		}
	}
	check(true)
	for _, change := range []func(){
		func() { witness.Access.Granted = false },
		func() { witness.Access.OutsideRead = true },
		func() { witness.WriterGeneration++ },
		func() { witness.Access.Team = "other" },
		func() { witness.Access.Member = "another" },
		func() { witness.Access.MembershipRevision = 2 },
		func() { witness.Subject = "11" },
	} {
		witness = evidence
		change()
		check(false)
	}
	witness = evidence
	if _, err = db.SetMemberRole(ctx, member.ID, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	check(false)
}
