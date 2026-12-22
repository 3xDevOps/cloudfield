package scheduler

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/secretstore"
)

func TestProvisioningFailureReasonRedactsSetupDiagnostics(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)
	secret := "workspace-secret-9f4d"
	e.ws.Environment.Variables["AETHER_SECRET"] = secret
	e.ws.Environment.SetupPolicy.Script = "set -x; echo $AETHER_SECRET"
	if err := e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatalf("UpdateWorkspace: %v", err)
	}
	e.rt.startErr = errors.New("runtime: setup script exited 17: + echo " + secret + "\n/srv/aether/run-secret")

	_, launchErr := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "task", "fake", domain.LaunchTUI)
	if launchErr == nil {
		t.Fatal("Launch succeeded despite setup failure")
	}
	if strings.Contains(launchErr.Error(), secret) {
		t.Fatalf("Launch error leaked configured environment value: %q", launchErr)
	}

	prov := waitStatusEvent(t, sub, "", domain.RunProvisioning)
	failed := waitStatusEvent(t, sub, prov.RunID, domain.RunFailed)
	reason := failed.Payload.(events.RunStatusPayload).Reason
	if !strings.Contains(reason, "setup script") {
		t.Fatalf("failure reason lost setup classification: %q", reason)
	}
	for _, leaked := range []string{secret, "set -x", "/srv/aether/run-secret"} {
		if strings.Contains(reason, leaked) {
			t.Fatalf("failure reason leaked %q: %q", leaked, reason)
		}
	}
	if len([]rune(reason)) > maxPublicRunStatusReason {
		t.Fatalf("failure reason length = %d, want <= %d", len([]rune(reason)), maxPublicRunStatusReason)
	}
}

func TestSetupFailureOutputReachesOnlyTheLauncher(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)
	const output = "npm error code E401\n+ curl -H ***\n"
	e.rt.startErr = &runtime.SetupError{ExitCode: 17, Output: output}

	_, launchErr := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "task", "fake", domain.LaunchTUI)
	var setup *SetupFailure
	if !errors.As(launchErr, &setup) || setup.Output != output {
		t.Fatalf("Launch error = %#v, want a SetupFailure carrying the script's output", launchErr)
	}
	const reason = "provisioning: start container: runtime: setup script exited 17"
	prov := waitStatusEvent(t, sub, "", domain.RunProvisioning)
	if want := "session " + string(prov.RunID) + " failed: " + reason; launchErr.Error() != want {
		t.Fatalf("Launch error message = %q, want %q", launchErr, want)
	}
	failed := waitStatusEvent(t, sub, prov.RunID, domain.RunFailed)
	if got := failed.Payload.(events.RunStatusPayload).Reason; got != reason {
		t.Fatalf("published reason = %q, want %q", got, reason)
	}
	if row := e.waitStoreStatus(t, prov.RunID, domain.RunFailed); row.Reason != reason {
		t.Fatalf("stored reason = %q, want %q", row.Reason, reason)
	}
}

func TestWorkspaceSecretsJoinTheRunEnvironment(t *testing.T) {
	t.Parallel()
	secrets := secretstore.New(t.TempDir())
	e := newTestEnv(t, func(cfg *Config) { cfg.Secrets = secrets })
	e.ws.Environment.Variables["API_URL"] = "https://api.example.test"
	e.ws.Environment.Variables["SHADOWED"] = "plain"
	if err := e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatalf("UpdateWorkspace: %v", err)
	}
	if err := secrets.Put(e.ws.ID, map[string]string{"NPM_TOKEN": "token-value", "SHADOWED": "secret"}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	_, c := e.launchFake(t, "task")
	for name, want := range map[string]string{"API_URL": "https://api.example.test", "NPM_TOKEN": "token-value", "SHADOWED": "secret"} {
		if got := c.spec.Env[name]; got != want {
			t.Errorf("container %s = %q, want %q", name, got, want)
		}
	}
	if want := []string{"NPM_TOKEN", "SHADOWED"}; !slices.Equal(c.spec.SecretEnv, want) {
		t.Errorf("SecretEnv = %v, want %v", c.spec.SecretEnv, want)
	}
}

func TestPublicProvisioningReasonPreservesImageFailureClassification(t *testing.T) {
	t.Parallel()
	got := publicRunStatusReason("provisioning: create container: no such image")
	if !strings.Contains(got, "create container") || !strings.Contains(got, "no such image") {
		t.Fatalf("reason = %q, want non-sensitive image classification", got)
	}
}

// The errors are the ones a real Docker daemon and the VM image store
// returned against a local registry refusing both approved names.
func TestPublicProvisioningReasonKeepsWhyTheNewImageNameFailed(t *testing.T) {
	t.Parallel()
	const (
		newRef = "127.0.0.1:43313/x/cloudfield-standard:v0"
		digest = "sha256:c3162659681204b11b91e261a17e5f5a7d812b681f1b1868f041df53ba12518f"
		daemon = `Error response from daemon: unknown: failed to resolve reference "%s": unexpected status from HEAD request to http://127.0.0.1:43313/v2/x/%s: 403 Forbidden`
		store  = "vmimage: pull %s: GET http://127.0.0.1:43313/v2/x/%s: DENIED: requested access to the resource is denied"
	)
	a := runtime.ImageAlias{Name: newRef, Legacy: "127.0.0.1:43313/x/aether-standard:v0", Digest: digest}
	atDigest := "127.0.0.1:43313/x/aether-standard@" + digest
	for _, tc := range []struct{ prefix, refused, first, second string }{
		{"scheduler: resolve environment user: ", "403 Forbidden",
			"runtime: pull image " + newRef + ": " + fmt.Sprintf(daemon, newRef, "cloudfield-standard/manifests/v0"),
			"runtime: pull image " + atDigest + ": " + fmt.Sprintf(daemon, atDigest, "aether-standard/manifests/"+digest)},
		{"scheduler: resolve environment user: vm runtime: image " + newRef + ": ", "requested access to the resource is denied",
			fmt.Sprintf(store, newRef, "cloudfield-standard/manifests/v0"),
			fmt.Sprintf(store, atDigest, "aether-standard/manifests/"+digest)},
	} {
		err := a.BothFailed(errors.New(tc.first), errors.New(tc.second))
		got := publicRunStatusReason("provisioning: " + tc.prefix + err.Error())
		for _, want := range []string{newRef, tc.refused, "aether-standard@sha256:c31626596812"} {
			if !strings.Contains(got, want) {
				t.Errorf("reason = %q; want it to keep %q", got, want)
			}
		}
		for _, want := range []string{tc.first, tc.second} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error = %q; want the full %q for the server log", err, want)
			}
		}
	}
}

func TestAPublicReasonKeepsItsMarkersWhateverItsLetters(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, reason, want string }{
		{"exit code", "runtime: Setup Script exited 17: output", "runtime: Setup Script exited 17"},
		{"gate exit code", "runtime: release setup gate exited 3: output", "runtime: release setup gate exited 3"},
		{"probe", "runtime: probe setup gate: output", "runtime: probe setup gate failed"},
		{"script", "runtime: setup script: output", "runtime: setup script failed"},
		{"gate", "runtime: Release Setup Gate: output", "runtime: Release Setup Gate failed"},
		{"script label", "agent exited 1: Ⱥ Setup Script", "agent exited 1: Ⱥ Setup Script failed"},
		{"script status 17", "ȺȾ SETUP script Exited 17: output", "ȺȾ SETUP script Exited 17"},
		{"gate status 3", "ȺȾ Release Setup Gate exited 3", "ȺȾ Release Setup Gate exited 3"},
		{"probe label", "ȺȾ Probe setup gate", "ȺȾ Probe setup gate failed"},
		{"gate label", "ȺȾ release setup GATE", "ȺȾ release setup GATE failed"},
		{"mixed script label", "İẞK Setup Script: output", "İẞK Setup Script failed"},
		{"mixed script status 17", "İẞK setup script exited 17: output", "İẞK setup script exited 17"},
		{"after the script", "Setup Script: ȺİẞK", "Setup Script failed"},
		{"after the exit code", "setup script exited 17ȺİẞK", "setup script exited 17"},
		{"both sides", "Ⱥİ Probe Setup Gate Ⱥİ", "Ⱥİ Probe Setup Gate failed"},
		{"bytes outside UTF-8", "\xff\xfe setup script", "\xff\xfe setup script failed"},
		{"cleanup note", "ȺȾ setup script; " + evidenceUnavailableReason, "ȺȾ setup script failed; " + evidenceUnavailableReason},
		{"no marker", "agent exited 1: ȺİẞK", "agent exited 1: ȺİẞK"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := publicRunStatusReason(tc.reason); got != tc.want {
				t.Fatalf("the public reason of %q is %q, want %q", tc.reason, got, tc.want)
			}
		})
	}
}

func TestPublicReasonUsesASCIIMarkers(t *testing.T) {
	t.Parallel()
	for reason, want := range map[string]string{
		"probe setup gate SETUP SCRİPT exited 17": "probe setup gate failed",
		"release setup gate SETUP SCRİPT":         "release setup gate failed",
		"SETUP SCRİPT exited 17":                  "SETUP SCRİPT exited 17",
	} {
		if got := publicRunStatusReason(reason); got != want {
			t.Errorf("the public reason of %q is %q, want %q", reason, got, want)
		}
	}
}

func TestPublicRunStatusReasonKeepsTheRuntimeShortForm(t *testing.T) {
	t.Parallel()
	tail := strings.Repeat("t", runtime.ReasonTailRunes)
	if got := publicRunStatusReason(strings.Repeat("h", 400) + tail); !strings.HasSuffix(got, tail) {
		t.Fatalf("reason = %q; want its last %d runes kept whole", got, runtime.ReasonTailRunes)
	}
}

func TestPublicProvisioningReasonFitsProductionImageRefs(t *testing.T) {
	t.Parallel()
	const digest = "sha256:c3162659681204b11b91e261a17e5f5a7d812b681f1b1868f041df53ba12518f"
	timeout := (`Get "https://ghcr.io/v2/": ` + strings.Repeat("net/http: request canceled while waiting for connection (Client.Timeout exceeded while awaiting headers); ", 3))[:300]
	denied := func(ref string) string {
		return "runtime: pull image " + ref + `: Error response from daemon: Head "https://ghcr.io/v2/3xdevops/cloudfield-standard/manifests/v0.11.0": denied`
	}
	twin := "runtime: pull image ghcr.io/3xdevops/aether-standard@" + digest + ": Error response from daemon: "
	longHost := strings.Repeat("a", 108) + ".example.com"
	for _, tc := range []struct{ name, host, first, second, keep string }{
		{"short denial, long timeout", "ghcr.io", denied("ghcr.io/3xdevops/cloudfield-standard:v0.11.0"), twin + timeout, "; new: denied"},
		{"same long error twice", "ghcr.io", "runtime: pull image ghcr.io/3xdevops/cloudfield-standard:v0.11.0: Error response from daemon: " + timeout, twin + timeout, `; new: Get "https://ghcr.io/v2/": net/http: req`},
		{"long registry host", longHost, denied(longHost + "/3xdevops/cloudfield-standard:v0.11.0"), twin + "manifest unknown", "; new: denied"},
		{"multi-byte at the cut", "ghcr.io", "runtime: pull image ghcr.io/3xdevops/cloudfield-standard:v0.11.0: Error response from daemon: Zugriff für dieses Paket verweigert – " + strings.Repeat("ü", 60), twin + "manifest unknown", "; new: Zugriff für dieses Paket verweigert – üüüüüüüü…"},
	} {
		newRef := tc.host + "/3xdevops/cloudfield-standard:v0.11.0"
		a := runtime.ImageAlias{Name: newRef, Legacy: tc.host + "/3xdevops/aether-standard:v0.11.0", Digest: digest}
		err := a.BothFailed(errors.New(tc.first), errors.New(tc.second))
		for _, prefix := range []string{"scheduler: resolve environment user: ", "scheduler: resolve environment user: vm runtime: image " + newRef + ": "} {
			got := publicRunStatusReason("provisioning: " + prefix + err.Error())
			t.Logf("%s: %s", tc.name, got)
			for _, want := range []string{"3xdevops/cloudfield-standard:v0.11.0, old aether-standard@sha256:c31626596812", tc.keep} {
				if !strings.Contains(got, want) || !utf8.ValidString(got) {
					t.Errorf("%s: reason = %q; want it to keep %q", tc.name, got, want)
				}
			}
		}
		for _, want := range []string{tc.first, tc.second} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error = %q; want the full %q for the server log", tc.name, err, want)
			}
		}
	}
}

func TestCleanupDiagnosticIsBoundedDurableAndSafeAfterRecovery(t *testing.T) {
	s := &Scheduler{cfg: Config{StateDir: t.TempDir()}, runs: make(map[domain.RunID]*supervised)}
	run := &domain.Run{ID: "cleanup-diagnostic", Status: domain.RunCompleted}
	entry := &supervised{
		runID: run.ID, containerID: "owned", status: run.Status, destroyPending: true,
	}
	s.runs[run.ID] = entry
	raw := strings.Repeat("/srv/private/token=credential\n", 1000)
	s.recordCleanupError(entry, raw)
	data, err := os.ReadFile(s.sidecarPath(run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "/srv/private") || strings.Contains(string(data), "credential") || len(data) > 1024 {
		t.Fatal("cleanup sidecar persisted unbounded/private runtime diagnostics")
	}
	sc, err := s.readSidecar(run.ID)
	if err != nil || sc.CleanupError != cleanupUnknownError {
		t.Fatalf("durable diagnostic = %+v, %v", sc, err)
	}
	recovered := s.entryFromSidecar(run, sc)
	s.runs[run.ID] = recovered
	if recovered.cleanupError != cleanupUnknownError {
		t.Fatalf("recovered diagnostic = %q", recovered.cleanupError)
	}
	s.recordCleanupError(recovered, cleanupRuntimeError)
	sc, err = s.readSidecar(run.ID)
	if err != nil || sc.CleanupError != cleanupRuntimeError {
		t.Fatalf("safe operation classification was not durable: %+v, %v", sc, err)
	}
}

func TestACleanupDiagnosticIsDurableAndLeavesTheOutcomeAlone(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "fake",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Task: "cleanup event",
	}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	finished := time.Now().UTC()
	const reason = "agent reported success"
	if _, err := e.db.FinishRunReported(ctx, run.ID, domain.RunCompleted, reason, "", nil, &finished); err != nil {
		t.Fatal(err)
	}
	entry := &supervised{
		runID: run.ID, workspaceID: e.ws.ID, status: domain.RunCompleted,
		containerID: "owned", evidencePending: true,
	}
	e.sched.mu.Lock()
	e.sched.runs[run.ID] = entry
	e.sched.mu.Unlock()
	defer func() {
		e.sched.mu.Lock()
		delete(e.sched.runs, run.ID)
		e.sched.mu.Unlock()
	}()
	for _, cause := range []string{cleanupEvidenceError, ""} {
		e.sched.recordCleanupError(entry, cause)
		sc, err := e.sched.readSidecar(run.ID)
		if err != nil || sc.CleanupError != cause {
			t.Fatalf("durable diagnostic = %+v, %v; want %q", sc, err, cause)
		}
		row, err := e.db.GetRun(ctx, run.ID)
		if err != nil || row.Status != domain.RunCompleted || row.Reason != reason ||
			!row.OutcomeUnseen || row.FinishedAt == nil || !row.FinishedAt.Equal(finished) {
			t.Fatalf("cleanup diagnostic mutated durable outcome: %+v, %v", row, err)
		}
	}
}
