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

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/secretstore"
)

func TestProvisioningFailureReasonRedactsSetupDiagnostics(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)
	secret := "workspace-secret-9f4d"
	e.ws.Environment.Variables["CLOUDFIELD_SECRET"] = secret
	e.ws.Environment.SetupPolicy.Script = "set -x; echo $CLOUDFIELD_SECRET"
	if err := e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatalf("UpdateWorkspace: %v", err)
	}
	e.rt.startErr = errors.New("runtime: setup script exited 17: + echo " + secret + "\n/srv/cloudfield/run-secret")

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
	for _, leaked := range []string{secret, "set -x", "/srv/cloudfield/run-secret"} {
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

func TestPublicProvisioningReasonKeepsImagePullRefusals(t *testing.T) {
	t.Parallel()
	const ref = "ghcr.io/cloudfield-ai/cloudfield-standard:v0.11.0"
	for _, tc := range []struct{ reason, refused string }{
		{"runtime: pull image " + ref + ": Error response from daemon: unknown: failed to resolve reference " + ref + ": unexpected status from HEAD request to https://ghcr.io/v2/cloudfield-ai/cloudfield-standard/manifests/v0.11.0: 403 Forbidden", "403 Forbidden"},
		{"vm runtime: image " + ref + ": vmimage: pull " + ref + ": GET https://ghcr.io/v2/cloudfield-ai/cloudfield-standard/manifests/v0.11.0: DENIED: requested access to the resource is denied", "requested access to the resource is denied"},
	} {
		got := publicRunStatusReason("provisioning: scheduler: image user: " + tc.reason)
		if !strings.Contains(got, ref) || !strings.Contains(got, tc.refused) {
			t.Errorf("reason = %q, want %s and %s", got, ref, tc.refused)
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

func TestPublicRunStatusReasonShortensReasonsAndKeepsNotes(t *testing.T) {
	t.Parallel()
	steps := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "step %d é, ", i)
		}
		return b.String() + "last"
	}
	for _, tc := range []struct{ name, reason, want string }{
		{"empty", "  ", ""},
		{"ordinary", " agent exited 1 ", "agent exited 1"},
		{"idle", "agent idle", "turn ended without a report"},
		{"idle with a note", "agent idle; " + evidenceUnavailableReason,
			"turn ended without a report; evidence unavailable: session checkout missing"},
		{"waiting prefix with a note", waitingCIReasonPrefix + "checks run; " + evidenceOverLimitReason,
			"checks run; evidence unavailable: evidence storage limit exceeded"},
		{"script exit code", "setup script exited 17: output; " + evidenceUnavailableReason,
			"setup script exited 17; evidence unavailable: session checkout missing"},
		{"release gate exit code", "release setup gate exited 3: output; " + evidenceOverLimitReason,
			"release setup gate exited 3; evidence unavailable: evidence storage limit exceeded"},
		{"probe gate", "probe setup gate: output; " + workUncapturedReason,
			"probe setup gate failed; work could not be captured: the session VM stopped before its final commit and is gone"},
		{"script", "setup script: output; " + workLostReason,
			"setup script failed; work could not be captured: the session VM stopped before its final commit and is gone; the checkout's changes since the branch's last published commit are lost"},
		{"release gate", "release setup gate: output; " + evidenceUnavailableReason,
			"release setup gate failed; evidence unavailable: session checkout missing"},
		{"only a note", evidenceUnavailableReason, "evidence unavailable: session checkout missing"},
		{"two notes", "agent exited 1; " + evidenceUnavailableReason + " ; " + workUncapturedReason,
			"agent exited 1; evidence unavailable: session checkout missing; work could not be captured: the session VM stopped before its final commit and is gone"},
		{"note twice and nothing else", evidenceUnavailableReason + "; " + evidenceUnavailableReason,
			"evidence unavailable: session checkout missing; evidence unavailable: session checkout missing"},
		{"long", steps(40),
			"step 0 é, step 1 é, step 2 é, step 3 é, step 4 é, step 5 é, step 6 é, step 7 é, step 8 é, step 9 é, st ... , step 27 é, step 28 é, step 29 é, step 30 é, step 31 é, step 32 é, step 33 é, step 34 é, step 35 é, step 36 é, step 37 é, step 38 é, step 39 é, last"},
		{"long with a note", steps(40) + "; " + evidenceUnavailableReason,
			"step 0 é, step 1 é, step 2 é, step 3 é, step 4 é, step 5 é, step 6 é, step 7 é, ste ... 29 é, step 30 é, step 31 é, step 32 é, step 33 é, step 34 é, step 35 é, step 36 é, step 37 é, step 38 é, step 39 é, last; evidence unavailable: session checkout missing"},
		{"long with two notes", steps(40) + "; " + workLostReason + "; " + evidenceOverLimitReason,
			"step 0 é, step 1 é, step 2 é, step 3  ...  é, step 36 é, step 37 é, step 38 é, s ... topped before its final commit and is gone; the checkout's changes since the branch's last published commit are lost; evidence unavailable: evidence storage limit exceeded"},
		{"long question", needsInputReasonPrefix + steps(40), needsInputReasonPrefix + steps(40)},
		{"long question with a note", needsInputReasonPrefix + steps(40) + "; " + workUncapturedReason,
			"needs input: step 0 é, step 1 é, step 2 é, step 3 é, step 4 é, step ...  é, step 32 é, step 33 é, step 34 é, step 35 é, step 36 é, step 37 é, step 38 é, step 39 é, last; work could not be captured: the session VM stopped before its final commit and is gone"},
		{"letters of several bytes", "ȺİẞK 日本語; " + evidenceUnavailableReason,
			"ȺİẞK 日本語; evidence unavailable: session checkout missing"},
		{"bytes outside UTF-8", "\xff exited", "\xff exited"},
		{"bytes outside UTF-8 with a note", "\xff exited; " + evidenceUnavailableReason,
			"\uFFFD exited; evidence unavailable: session checkout missing"},
		{"many notes", "agent exited 1" + strings.Repeat("; "+evidenceUnavailableReason+"; "+evidenceOverLimitReason, 30),
			"agent exited 1; evidence unavailable: session checkout missing; evidence unavail ... ckout missing; evidence unavailable: evidence storage limit exceeded; evidence unavailable: session checkout missing; evidence unavailable: evidence storage limit exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := publicRunStatusReason(tc.reason); got != tc.want {
				t.Errorf("the public reason of %q is\n%q, want\n%q", tc.reason, got, tc.want)
			}
		})
	}
}

func TestPublicRunStatusReasonBoundsAReasonOfManyNotes(t *testing.T) {
	t.Parallel()
	reason := "agent exited 1" + strings.Repeat("; "+evidenceUnavailableReason, 50_000)
	start := time.Now()
	got := publicRunStatusReason(reason)
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("the public reason took %s, want at most 10s", took)
	}
	if n := utf8.RuneCountInString(got); n > maxPublicRunStatusReason {
		t.Errorf("the public reason has %d letters, want at most %d", n, maxPublicRunStatusReason)
	}
	if !strings.HasPrefix(got, "agent exited 1; ") || !strings.HasSuffix(got, "; "+evidenceUnavailableReason) {
		t.Errorf("the public reason is %q, want its start and its last note kept", got)
	}
}

func TestPublicRunStatusReasonKeepsTheLast149Runes(t *testing.T) {
	t.Parallel()
	tail := strings.Repeat("t", 149)
	if got := publicRunStatusReason(strings.Repeat("h", 400) + tail); !strings.HasSuffix(got, tail) {
		t.Fatalf("reason = %q; want its last %d runes kept whole", got, 149)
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

func TestPublicBootFailureLeadsWithGuestError(t *testing.T) {
	guest := "mount the checkout: " + strings.Repeat("x", 190) + ": permission denied"
	for _, prefix := range []string{"provisioning: start container: " + runtime.ErrStartLater.Error() + ": ", "start container: "} {
		boot := prefix + "vm runtime: VM run-test failed to boot: "
		long := publicRunStatusReason(boot + strings.Repeat("界", 300) + ": permission denied")
		if !strings.Contains(long, " ... ") || utf8.RuneCountInString(long) > maxPublicRunStatusReason || carry.SessionReason(long, "") {
			t.Errorf("elided boot error must remain server text: %q", long)
		}
		want := "provisioning: " + guest
		if got := publicRunStatusReason(boot + guest); got != want {
			t.Errorf("public boot error = %q, want %q", got, want)
		}
		if got := publicRunStatusReason(boot + "setup script exited 17: private"); got != "provisioning: setup script exited 17" {
			t.Errorf("public setup error = %q", got)
		}
	}
}
