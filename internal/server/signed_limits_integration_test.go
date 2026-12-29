//go:build integration

package server

import (
	"context"
	"crypto/ed25519"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/provision"
	"github.com/cloudfield-ai/cloudfield/internal/provision/provisiontest"
	limitsv1 "github.com/cloudfield-ai/cloudfield/wire/limits/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestIntegrationSignedLimitListsAwakeHolders(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	t.Setenv("CLOUDFIELD_FAKE_AGENT", "fake-agent {task}")
	dir := shortTempDir(t)
	path := filepath.Join(dir, "provision.json")
	issuer := provisiontest.New(t)
	_, signer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	global := *issuer
	global.CellID = ""
	doc := limitsv1.Document{Version: 1, MinReader: 1, Operator: issuer.Operator, TeamID: issuer.TeamID, Seq: 1,
		IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(time.Hour)), Limits: operator.Limits{AwakeSessions: 2}}
	provisiontest.Write(t, path, provision.File{
		Version: 1, Operator: issuer.Operator, TeamID: issuer.TeamID, CellID: issuer.CellID, Anchor: provisiontest.Key(issuer.Root),
		KeyCertificates: []string{global.Certificate(t, signer, provision.PurposeLimits, 1, now)},
		LimitsDocument:  provisiontest.Sign(t, signer, "limits", doc),
	})
	e := &coordEnv{rt: newE2ERuntime(), image: "e2e/fake", dataDir: filepath.Join(dir, "data"),
		tune: func(cfg *Config) {
			cfg.ProvisioningFile = path
			cfg.AwakeSettings = true
		}}
	srv := e.seed(ctx, t, false)
	ctrl, _ := srv.control(t, e.ada.key)
	release := make(chan struct{})
	defer close(release)
	for _, task := range []string{"first", "second", "third"} {
		e.e2e(t).script(task, func(c *e2eContainer) { coordAgent{release: release}.run(ctx, c) })
	}
	one := e.launch(t, ctrl, "first", "fake")
	two := e.launch(t, ctrl, "second", "fake")
	var third protocol.RunLaunchResult
	if err = ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(e.ws.ID), Task: "third", Harness: "fake", Mode: string(domain.LaunchTUI),
		Wait: true, IdempotencyKey: "waiting-third",
	}, &third); err != nil {
		t.Fatal(err)
	}
	if third.Run.ID != "" || third.Waiting == nil || !strings.Contains(third.Waiting.Refusal, "2 of 2 awake") {
		t.Fatalf("third launch = %+v, waiting = %+v", third.Run, third.Waiting)
	}
	var awake protocol.ServerAwake
	if err = ctrl.Call(protocol.MethodServerAwake, struct{}{}, &awake); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{one.ID: "first", two.ID: "second"}
	if awake.Awake != 2 || awake.Limit != 2 || len(awake.Holding) != 2 {
		t.Fatalf("expected both holders at the signed limit: %+v", awake)
	}
	for _, h := range awake.Holding {
		if h.Title == "" || h.Title != want[h.RunID] {
			t.Fatalf("unexpected holder: %+v", h)
		}
		delete(want, h.RunID)
	}
	t.Logf("%s Holders: %s, %s", third.Waiting.Refusal, awake.Holding[0].Title, awake.Holding[1].Title)
}
