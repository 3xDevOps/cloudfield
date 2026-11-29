//go:build integration

package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
)

// upgradeFromEnv names a published aether-server binary older than this
// build.
const upgradeFromEnv = "AETHER_UPGRADE_FROM"

// TestIntegrationUpgradeFromReleaseMidTurn updates a published release to
// this build while an Enhanced turn streams. The release creates and
// migrates its own database, and its first SSH key becomes the super admin,
// as on a fresh install.
func TestIntegrationUpgradeFromReleaseMidTurn(t *testing.T) {
	oldBin := os.Getenv(upgradeFromEnv)
	if oldBin == "" {
		t.Skipf("set %s to the path of an older released aether-server binary", upgradeFromEnv)
	}
	// Without it a release installs its channel's newest build by itself at
	// an idle moment, which can come before the turn starts.
	t.Setenv(selfupdate.OptOutEnv, "1")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	requireBinary(t, "git")
	requireDockerDaemon(t)
	oldVersion, err := exec.Command(oldBin, "version").Output()
	if err != nil {
		t.Fatalf("%s version: %v", oldBin, err)
	}
	root := shortTempDir(t)
	e := &soakEnv{
		ctx:       ctx,
		dataDir:   filepath.Join(root, "data"),
		addr:      reserveAddr(t),
		installed: filepath.Join(root, "aether-server"),
		binB:      filepath.Join(root, "build"),
	}
	buildSoakBinary(t, "./cmd/aether-server", e.binB, "")
	copyExecutable(t, oldBin, e.installed)
	e.keyPath, e.signer = writeClientKey(t)
	t.Cleanup(e.kill)
	e.start(t)

	serverInfo := func() protocol.ServerInfoResult {
		t.Helper()
		var info protocol.ServerInfoResult
		if err := e.call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
			t.Fatalf("server.info: %v", err)
		}
		return info
	}
	if info := serverInfo(); info.Member.Role != string(domain.RoleSuperAdmin) {
		t.Fatalf("the first key on the release is %+v, want its super admin", info.Member)
	}
	var added protocol.WorkspaceAddResult
	if err = e.call(protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{Name: "upgrade"}, &added); err != nil {
		t.Fatalf("workspace.add: %v", err)
	}
	e.ws = &domain.Workspace{ID: domain.WorkspaceID(added.Workspace.ID)}
	e.seedRepo(t)
	e.register(t)

	const ticks = 400
	run := e.launch(t, fmt.Sprintf("%s/workspace/soakagent -name ticker -ticks %d", acpmock.PromptRunPrefix, ticks))
	t.Cleanup(func() { _, _ = dockerOut("rm", "-f", containerName(run.ID)) })
	status := func() string {
		var out protocol.RunResult
		if err := e.call(protocol.MethodRunGet, protocol.RunIDParams{RunID: run.ID}, &out); err != nil {
			return "error: " + err.Error()
		}
		return out.Run.Status + " " + out.Run.Reason
	}
	waitFor(t, 3*time.Minute, "the turn streaming on the release", func() bool {
		return len(readEvents(run.ID, "ticker")) > 20 && !soakTurnEnded(e, run.ID)
	})
	before := serverInfo()
	if !strings.Contains(string(oldVersion), before.ServerVersion) {
		t.Fatalf("the turn started on server %q, want the release %q", before.ServerVersion, strings.TrimSpace(string(oldVersion)))
	}
	identity := containerIdentity(t, run.ID)
	t.Logf("on %s: session %s is %q, container %.12s started %s", before.ServerVersion, run.ID, status(), identity.id, identity.started)

	e.term(t)
	copyExecutable(t, e.binB, e.installed)
	e.start(t)
	after := serverInfo()
	if after.ServerVersion == before.ServerVersion {
		t.Fatalf("the server still runs %s after the update", after.ServerVersion)
	}

	seen := map[string]bool{}
	ended := false
	waitUntil(3*time.Minute, func() bool {
		s := status()
		seen[s] = true
		ended = soakTurnEnded(e, run.ID)
		state, _, _ := strings.Cut(s, " ")
		return ended || domain.RunStatus(state).Terminal()
	})
	final := status()
	seen[final] = true
	t.Logf("on %s: session statuses %v", after.ServerVersion, seen)
	for s := range seen {
		if strings.HasPrefix(s, string(domain.RunInterrupted)) || strings.HasPrefix(s, string(domain.RunFailed)) {
			t.Errorf("the session was %q after the update", s)
		}
	}
	if !ended {
		t.Fatalf("the turn never ended after the update; the session is %q", final)
	}
	if now := containerIdentity(t, run.ID); now != identity {
		t.Errorf("the session's container changed across the update: %+v, was %+v", now, identity)
	}

	items, err := e.history(run.ID)
	if err != nil {
		t.Fatalf("read the session's log: %v", err)
	}
	var text strings.Builder
	for _, it := range items {
		switch {
		case it.Kind == acphost.KindNotice && it.Notice != nil:
			t.Errorf("the session's log holds a notice: %s: %s", it.Notice.Title, firstLine(it.Notice.Description))
		case it.Kind == acphost.KindTurnEnd && it.StopReason != "end_turn":
			t.Errorf("the turn ended with %q, want end_turn", it.StopReason)
		case it.Kind == acphost.KindMessage && it.Message != nil && it.Message.Role == "assistant":
			text.WriteString(it.Message.Text)
		}
	}
	count := map[int]int{}
	for _, line := range strings.Split(text.String(), "\n") {
		if v, ok := strings.CutPrefix(line, "tick "); ok {
			if n, convErr := strconv.Atoi(v); convErr == nil {
				count[n]++
			}
		}
	}
	for n := 1; n <= ticks; n++ {
		if count[n] != 1 {
			t.Errorf("the turn's output holds tick %d %d times, want once", n, count[n])
		}
	}
	if wrote := countKind(readEvents(run.ID, "ticker"), "tick"); wrote != ticks {
		t.Errorf("the agent wrote %d of %d ticks", wrote, ticks)
	}
}
