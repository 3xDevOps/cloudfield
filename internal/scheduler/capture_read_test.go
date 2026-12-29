package scheduler

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestCaptureReadWakesNoReleasedSandbox: listing a released session's
// captures and opening one, as capture.image does, leave its sandbox
// released and start no container.
func TestCaptureReadWakesNoReleasedSandbox(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.RunReleaseAfter = time.Hour
		cfg.Control = control.New(control.Config{})
	})
	run := e.idleSession(t)
	artifact := captureFixture(t, e.sched, run.ID)
	if err := e.sched.Release(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	e.waitReleased(t, run.ID)
	member := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	allow := func() error { return nil }
	raw, _ := json.Marshal(protocol.DevArtifactListParams{DevRunParams: protocol.DevRunParams{RunID: string(run.ID)}})
	if _, err := e.sched.CallDevelopment(t.Context(), run.ID, member, protocol.MethodDevArtifactList, raw, allow); err != nil {
		t.Fatalf("dev.artifact.list of a released session: %v", err)
	}
	if _, reader, err := e.sched.OpenDevelopmentArtifact(t.Context(), run.ID, member, artifact.ID, allow); err == nil {
		_, _ = io.ReadAll(reader)
		_ = reader.Close()
	}
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || row.SandboxReleasedAt == nil || e.sched.Sandbox(run.ID).State != protocol.SandboxNone || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("row %+v, %v, sandbox %+v; want the sandbox still released", row, err, e.sched.Sandbox(run.ID))
	}
	if row.Status != domain.RunNeedsAttention {
		t.Fatalf("the session is %s after the reads; want it as the release left it", row.Status)
	}
}

// TestCaptureListOfAnEndedSessionIsNotFound: listing the captures of a
// session whose record is gone answers not found, naming no host path.
func TestCaptureListOfAnEndedSessionIsNotFound(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	run := e.idleSession(t)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	e.sched.dropRecord(t.Context(), entry)
	member := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	raw, _ := json.Marshal(protocol.DevArtifactListParams{DevRunParams: protocol.DevRunParams{RunID: string(run.ID)}})
	_, err := e.sched.CallDevelopment(t.Context(), run.ID, member, protocol.MethodDevArtifactList, raw, func() error { return nil })
	if err == nil || strings.Contains(err.Error(), "/") || DevelopmentErrorCode(err) != protocol.CodeNotFound {
		t.Fatalf("dev.artifact.list of an ended session = %v (code %d); want not found without a path", err, DevelopmentErrorCode(err))
	}
}
