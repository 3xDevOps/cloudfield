package sshd

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestDailyWriteFailuresReachCardAndAudit: a daily write whose reply says
// it failed, as an install that exits non-zero, is audited as an error,
// with its reply kept; one that did what it was asked is audited ok.
func TestDailyWriteFailuresReachCardAndAudit(t *testing.T) {
	t.Parallel()
	e, runs, _ := newEnvironmentEnv(t)
	install := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentAgentInstall, Agent: "codex"})
	for _, code := range []int{0, 1} {
		runs.mu.Lock()
		runs.installCode = code
		runs.mu.Unlock()
		out, perr := runEnvCard(t, e, e.member.ID, install)
		if perr != nil || out.Installed == nil || (code != 0) != (out.Error != "") {
			t.Fatalf("install exiting %d = %+v, %v; want the reply kept with its error", code, out, perr)
		}
		entries, err := e.db.ListAudit(t.Context(), store.AuditQuery{Method: protocol.MethodDailyEnvironment, Limit: 1})
		if err != nil || len(entries) != 1 {
			t.Fatalf("audit = %+v, %v", entries, err)
		}
		if got := entries[0]; (got.Code != 0) != (code != 0) || got.CardID == "" {
			t.Errorf("audit of an install exiting %d = code %d card %q, want an error only for a failed install, with its card", code, got.Code, got.CardID)
		}
	}
}
