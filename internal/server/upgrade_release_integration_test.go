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

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// upgradeFromEnv names a published cloudfield-server binary older than this
// build.
const upgradeFromEnv = "CLOUDFIELD_UPGRADE_FROM"

// TestIntegrationUpgradeFromReleaseMidTurn updates a published release to
// this build while an Enhanced turn streams. The release creates and
// migrates its own database, and its first SSH key becomes the super admin,
// as on a fresh install. This build signs in no SSH key, so once it runs
// that admin is linked a GitHub account with the key as its device. The
// agent holds the turn partway until this build answers, so the rest of the
// turn streams through it. The update is a SIGTERM of the release and a
// start of this build on the same files; the release's own update path, its
// systemd stop and the staged trial and commit, is not exercised.
func TestIntegrationUpgradeFromReleaseMidTurn(t *testing.T) {
	oldBin := os.Getenv(upgradeFromEnv)
	if oldBin == "" {
		t.Skipf("set %s to the path of an older released cloudfield-server binary", upgradeFromEnv)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	requireBinary(t, "git")
	requireDockerDaemon(t)
	root := shortTempDir(t)
	e := &soakEnv{
		ctx:       ctx,
		dataDir:   filepath.Join(root, "data"),
		addr:      reserveAddr(t),
		installed: filepath.Join(root, "cloudfield-server"),
		binB:      filepath.Join(root, "build"),
	}
	buildSoakBinary(t, "./cmd/cloudfield-server", e.binB, "")
	oldVersion, newVersion := binaryVersion(t, oldBin), binaryVersion(t, e.binB)
	if oldVersion == newVersion {
		t.Fatalf("%s is this build's version, %s", oldBin, newVersion)
	}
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
	if err := e.call(protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{Name: "upgrade"}, &added); err != nil {
		t.Fatalf("workspace.add: %v", err)
	}
	e.ws = &domain.Workspace{ID: domain.WorkspaceID(added.Workspace.ID)}
	e.seedRepo(t)
	e.register(t)

	const ticks, gateAt = 200, 100
	var run protocol.Run
	// Registered before the launch, whose answer can be lost after the
	// container exists.
	t.Cleanup(func() {
		var listed protocol.RunListResult
		_ = e.call(protocol.MethodRunList, protocol.RunListParams{WorkspaceID: string(e.ws.ID)}, &listed)
		for _, r := range append(listed.Runs, run) {
			if r.ID != "" {
				_, _ = dockerOut("rm", "-f", containerName(r.ID))
			}
		}
	})
	run = e.launch(t, fmt.Sprintf("%s/workspace/soakagent -name ticker -ticks %d -gate %d",
		acpmock.PromptRunPrefix, ticks, gateAt))
	status := func() string {
		t.Helper()
		var out protocol.RunResult
		if err := e.call(protocol.MethodRunGet, protocol.RunIDParams{RunID: run.ID}, &out); err != nil {
			t.Fatalf("run.get: %v", err)
		}
		return out.Run.Status + " " + out.Run.Reason
	}
	readLog := func() []acphost.Item {
		t.Helper()
		items, err := e.history(run.ID)
		if err != nil {
			t.Fatalf("read the session's log: %v", err)
		}
		return items
	}
	waitFor(t, 3*time.Minute, "the release to stream the turn to its gate", func() bool {
		items, err := e.history(run.ID)
		lines, _, _, _ := releaseTurn(items)
		return err == nil && len(lines) >= gateAt
	})
	if s := status(); !strings.HasPrefix(s, string(domain.RunRunning)) {
		t.Fatalf("the session on the release is %q, want running", s)
	}
	before := serverInfo()
	if before.ServerVersion != oldVersion {
		t.Fatalf("the turn started on server %q, want the release %q", before.ServerVersion, oldVersion)
	}
	identity := containerIdentity(t, run.ID)
	t.Logf("on %s: session %s, container %.12s started %s", before.ServerVersion, run.ID, identity.id, identity.started)

	e.termCleanly(t)
	releaseSchema, err := store.ReadSchemaVersion(StorePath(e.dataDir))
	if err != nil {
		t.Fatal(err)
	}
	copyExecutable(t, e.binB, e.installed)
	e.start(t)
	db, err := store.Open(StorePath(e.dataDir))
	if err != nil {
		t.Fatal(err)
	}
	err = storetest.GitHubDevice(ctx, db, &domain.Member{ID: domain.MemberID(before.Member.ID), DisplayName: before.Member.DisplayName}, e.signer.PublicKey())
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if after := serverInfo(); after.ServerVersion != newVersion {
		t.Fatalf("the server runs %q after the update, want %q", after.ServerVersion, newVersion)
	}
	if lines, _, ends, _ := releaseTurn(readLog()); len(lines) != gateAt || len(ends) != 0 {
		t.Fatalf("before the agent went on, the turn held %d lines and %d ends, want %d and none", len(lines), len(ends), gateAt)
	}
	if out, dockerOutErr := dockerOut("exec", containerName(run.ID), "touch", "/workspace/soak/gate"); dockerOutErr != nil {
		t.Errorf("let the agent go on: %v (%s)", dockerOutErr, out)
	}

	seen := map[string]bool{}
	waitUntil(3*time.Minute, func() bool {
		s := status()
		seen[s] = true
		_, _, ends, _ := releaseTurn(readLog())
		state, _, _ := strings.Cut(s, " ")
		return len(ends) > 0 || domain.RunStatus(state).Terminal()
	})
	seen[status()] = true
	t.Logf("on %s: session statuses %v", newVersion, seen)
	for s := range seen {
		if strings.HasPrefix(s, string(domain.RunInterrupted)) || strings.HasPrefix(s, string(domain.RunFailed)) {
			t.Errorf("the session was %q after the update", s)
		}
	}
	if now := containerIdentity(t, run.ID); now != identity {
		t.Errorf("the session's container changed across the update: %+v, was %+v", now, identity)
	} else if now.image != soakImage {
		t.Errorf("the session that began on the release runs image %q after the update, want the %q it started from", now.image, soakImage)
	}

	items := readLog()
	for _, it := range items {
		if it.Kind == acphost.KindNotice && it.Notice != nil {
			t.Errorf("the session's log holds a notice: %s: %s", it.Notice.Title, firstLine(it.Notice.Description))
		}
	}
	lines, last, ends, stray := releaseTurn(items)
	for i, n := range lines {
		if n != i+1 {
			t.Errorf("line %d of the turn is tick %d: %v", i+1, n, lines)
			break
		}
	}
	if len(lines) != ticks {
		t.Errorf("the turn holds %d of %d lines", len(lines), ticks)
	}
	if len(stray) > 0 {
		t.Errorf("lines %v are outside the turn that streamed the first", stray)
	}
	if len(ends) != 1 {
		t.Errorf("the turn ended %d times, want once", len(ends))
	} else if ends[0].StopReason != "end_turn" || ends[0].Seq < last {
		t.Errorf("the turn ended with %q at seq %d, want end_turn after its last line at seq %d", ends[0].StopReason, ends[0].Seq, last)
	}
	if wrote := countKind(readEvents(run.ID, "ticker"), "tick"); wrote != ticks {
		t.Errorf("the agent wrote %d of %d ticks", wrote, ticks)
	}

	if callErr := e.call(protocol.MethodRunClose, protocol.RunCloseParams{RunID: run.ID, Outcome: string(domain.RunMerged)}, nil); callErr != nil {
		t.Fatalf("run.close: %v", callErr)
	}
	var pull protocol.RunPullResult
	if callErr := e.call(protocol.MethodRunPull, protocol.RunIDParams{RunID: run.ID}, &pull); callErr != nil {
		t.Fatalf("run.pull: %v", callErr)
	}
	dir := t.TempDir()
	env := e.gitEnv()
	runGit(t, dir, env, "init", "-q", "-b", "scratch")
	runGit(t, dir, env, "fetch", "-q", fmt.Sprintf("ssh://cloudfield@%s/%s.git", e.addr, e.ws.ID), pull.Branch)
	if got := strings.TrimSpace(runGit(t, dir, env, "log", "-1", "--format=%cn <%ce>", "FETCH_HEAD")); got != "Cloudfield <cloudfield@localhost>" {
		t.Errorf("the session started on the release ends with a commit by %q, want Cloudfield <cloudfield@localhost>", got)
	}
	if got := strings.TrimSpace(runGit(t, dir, env, "log", "-1", "--format=%s", "FETCH_HEAD")); !strings.HasPrefix(got, "cloudfield: ") {
		t.Errorf("the session started on the release ends with the commit %q, want a subject that starts with \"cloudfield: \"", got)
	}

	// A downgrade must refuse a database upgraded to a newer schema.
	e.termCleanly(t)
	if got := StorePath(e.dataDir); got != filepath.Join(e.dataDir, "cloudfield.db") {
		t.Errorf("this build serves %s, want the release's cloudfield.db", got)
	}
	if info, statErr := os.Lstat(StorePath(e.dataDir)); statErr != nil || !info.Mode().IsRegular() {
		t.Errorf("cloudfield.db after the update: %v, %v, want a regular file", info, statErr)
	}
	if store.SchemaVersion() <= releaseSchema {
		return
	}
	conf := filepath.Join(root, "server.conf")
	downgrade := exec.CommandContext(ctx, oldBin, "serve", "--config", conf, "--data-dir", e.dataDir, "--addr", e.addr, "--standard-image", soakImage)
	downgrade.Env = append(os.Environ(), selfupdate.OptOutEnv+"=1")
	out, err := downgrade.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "is newer than this binary supports") {
		t.Errorf("the release put back by hand: %v\n%s\nwant its schema refusal", err, out)
	}
}

// releaseTurn finds the turn that streamed the first numbered line and
// returns its numbered lines in log order, the seq of its last one, its
// ends, and the numbered lines in any other turn.
func releaseTurn(items []acphost.Item) (lines []int, last int64, ends []acphost.Item, stray []int) {
	turn := int64(-1)
	for _, it := range items {
		if it.Kind != acphost.KindMessage || it.Message == nil || it.Message.Role != "assistant" {
			continue
		}
		for _, l := range strings.Split(it.Message.Text, "\n") {
			v, ok := strings.CutPrefix(l, "tick ")
			n, err := strconv.Atoi(v)
			if !ok || err != nil {
				continue
			}
			if turn == -1 {
				turn = it.Turn
			}
			if it.Turn != turn {
				stray = append(stray, n)
				continue
			}
			lines, last = append(lines, n), it.Seq
		}
	}
	for _, it := range items {
		if it.Kind == acphost.KindTurnEnd && it.Turn == turn {
			ends = append(ends, it)
		}
	}
	return lines, last, ends, stray
}

// binaryVersion is the version a cloudfield-server binary prints.
func binaryVersion(t *testing.T, bin string) string {
	t.Helper()
	out, err := exec.Command(bin, "version").Output()
	if err != nil {
		t.Fatalf("%s version: %v", bin, err)
	}
	f := strings.Fields(string(out))
	if len(f) < 2 {
		t.Fatalf("%s version printed %q", bin, out)
	}
	return f[1]
}
