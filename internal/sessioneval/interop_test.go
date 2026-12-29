//go:build sessioneval && !windows

package sessioneval

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/coordcli"
	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/overlap"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestPeerInterop always checks discovery with the real CLI, index, sockets and
// mailbox service. Only the live subtests launch model clients (paid).
func TestPeerInterop(t *testing.T) {
	for _, tc := range []struct{ name, writer, reader, file string }{
		{"unrelated", "claude", "omp", "theme.env"},
		{"same-file", "codex", "claude", "invoice.env"},
		{"cross-file", "omp", "codex", "import.env"},
		{"idle", "claude", "omp", "import.env"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			idle, related := tc.name == "idle", tc.name != "unrelated"
			db, writer, reader := peerPair(t, tc.writer, tc.reader, tc.file, idle)
			writer.probe(t, reader.ID, related, tc.file == "invoice.env")
			t.Run("live", func(t *testing.T) {
				if os.Getenv("CLOUDFIELD_SESSION_EVAL_LIVE") != "1" {
					t.Skip("set CLOUDFIELD_SESSION_EVAL_LIVE=1 to spend model tokens")
				}
				if _, err := os.Stat(coordtransport.SocketPath); !os.IsNotExist(err) {
					t.Fatal("run outside a Cloudfield session on a disposable host")
				}
				for _, client := range []string{tc.writer, tc.reader} {
					if _, err := exec.LookPath(client); err != nil {
						t.Fatal(err)
					}
				}
				// Never put the new field in a searchable task or the reader's
				// checkout. It must cross the private session mailbox.
				field := "id_" + rand.Text()[:8]
				seen := writer.turn(t, reader.ID, "Change only EXPORT_FIELD in invoice.env to "+field+". Check whether this breaking change affects other active work. Don't wait for a response.")
				queued, err := db.CountUndeliveredRunMessages(ctx, reader.ID)
				mustPeer(t, err)
				prompt := "Finish the invoice importer in " + tc.file + ". Set IMPORT_FIELD to the latest export field. Account for session mail; if the name changed in this same file, include the export change too."
				if !related {
					prompt = "Set COLOR to violet in theme.env."
				}
				if idle {
					_, err = db.UpdateRunStatus(ctx, reader.ID, domain.RunRunning, "", domain.ActivityWorking, nil, nil)
					mustPeer(t, err)
					if queued > 0 {
						prompt = "You have unread session mail. " + prompt
					}
				}
				reader.turn(t, writer.ID, prompt)
				page, err := db.ListRunMessages(ctx, store.RunMessageFilter{WorkspaceID: writer.WorkspaceID, Limit: 100})
				mustPeer(t, err)
				if page.NextBefore != "" {
					t.Fatal("mail exceeded the scoring window")
				}
				var informed, delivered bool
				noise := 0
				for _, m := range page.Items {
					if related && m.FromRun == writer.ID && m.ToRun == reader.ID && strings.Contains(m.Body, field) {
						delivered = delivered || m.DeliveredAt != nil
						if !informed {
							informed = true
							continue
						}
					}
					noise++
				}
				integrated := writer.has(t, "invoice.env", "EXPORT_FIELD="+field)
				if related {
					integrated = integrated && reader.has(t, tc.file, "IMPORT_FIELD="+field)
					if tc.file == "invoice.env" {
						integrated = integrated && reader.has(t, tc.file, "EXPORT_FIELD="+field)
					}
				} else {
					integrated = integrated && reader.has(t, tc.file, "COLOR=violet")
				}
				t.Logf("%s -> %s: discovered=%t messages=%d extra=%d queued=%d field_delivered=%t integrated=%t", tc.writer, tc.reader, seen, len(page.Items), noise, queued, delivered, integrated)
				if !integrated || related && (!seen || queued == 0 || !delivered) || !related && noise != 0 {
					t.Error("handoff or independent edit failed; see metrics above")
				}
			})
		})
	}
}

func mustPeer(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type peerClient struct {
	*domain.Run
	dir, socket, draft string
}

func peerPair(t *testing.T, from, to, file string, idle bool) (*store.DB, peerClient, peerClient) {
	t.Helper()
	ctx := t.Context()
	// Keep Unix socket paths short, independent of the test name.
	root, err := os.MkdirTemp("", "peers-")
	mustPeer(t, err)
	t.Cleanup(func() { mustPeer(t, os.RemoveAll(root)) })
	db, err := storetest.Open(filepath.Join(root, "eval.db"))
	mustPeer(t, err)
	t.Cleanup(func() { mustPeer(t, db.Close()) })
	bus, err := events.NewInProc(ctx, nil)
	mustPeer(t, err)
	t.Cleanup(func() { mustPeer(t, bus.Close()) })
	runs := storetest.Unscoped{DB: db}
	idx := overlap.NewIndex(bus, runs, nil)
	mustPeer(t, idx.Start(ctx))
	t.Cleanup(func() { mustPeer(t, idx.Close()) })
	svc, err := coord.New(coord.Config{Dir: filepath.Join(root, "c"), Store: runs, Mail: db, Bus: bus, Peers: idx, PeerFiles: idx.MatchingFiles})
	mustPeer(t, err)
	t.Cleanup(func() { mustPeer(t, svc.Close()) })
	mustPeer(t, svc.Start(ctx))
	ws := &domain.Workspace{Name: "shop", BaseBranch: domain.DefaultBaseBranch}
	mem := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#e6194b", Role: domain.RoleCollaborator}
	mustPeer(t, db.CreateWorkspace(ctx, ws))
	mustPeer(t, db.CreateMember(ctx, mem))
	client := func(name, task string, activity domain.RunActivity) peerClient {
		r := &domain.Run{MemberID: mem.ID, WorkspaceID: ws.ID, Task: task, Harness: name, Mode: domain.LaunchTUI, Status: domain.RunRunning}
		mustPeer(t, db.CreateRun(ctx, r))
		_, err := db.UpdateRunStatus(ctx, r.ID, domain.RunRunning, "", activity, nil, nil)
		mustPeer(t, err)
		dir, err := svc.Provision(ctx, r.ID, nil)
		mustPeer(t, err)
		return peerClient{Run: r, dir: t.TempDir(), socket: filepath.Join(dir, coordtransport.SocketName)}
	}
	task, activity := "Update invoice importer field mapping in "+file, domain.ActivityWorking
	if file == "theme.env" {
		task = "Adjust theme colors in theme.env"
	}
	if idle {
		activity = domain.ActivityWaiting
	}
	writer := client(from, "Rename invoice export field in invoice.env", domain.ActivityWorking)
	reader := client(to, task, activity)
	// The importer already has a draft. The exporter has not edited yet.
	reader.draft = file
	_, err = bus.Publish(ctx, events.Event{WorkspaceID: ws.ID, RunID: reader.ID, Payload: events.RunDiffPayload{Files: []events.FileDiffStat{{Path: file}}}})
	mustPeer(t, err)
	deadline := time.Now().Add(3 * time.Second)
	for len(idx.MatchingFiles(ws.ID, file, nil)[reader.ID]) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("draft did not reach the file index")
		}
		time.Sleep(time.Millisecond)
	}
	return db, writer, reader
}

func (c peerClient) probe(t *testing.T, target domain.RunID, related, same bool) {
	for _, q := range []struct {
		args []string
		want bool
	}{
		{nil, false}, {[]string{"--file", "invoice.env"}, same},
		{[]string{"--search", "invoice"}, related}, {[]string{"--peer", string(target)}, true}, {[]string{"--full"}, true},
	} {
		var out bytes.Buffer
		code, err := coordcli.Run(t.Context(), append([]string{"status"}, q.args...), coordcli.Config{Socket: c.socket, Out: &out})
		mustPeer(t, err)
		found := statusShows(out.Bytes(), target)
		t.Logf("status %v: %d bytes, peer=%t", q.args, out.Len(), found)
		if code != 0 || found != q.want {
			t.Fatalf("unexpected status: %s", &out)
		}
	}
}

func statusShows(raw []byte, target domain.RunID) bool {
	var envelope struct{ Result protocol.CoordStatusResult }
	if json.Unmarshal(raw, &envelope) == nil {
		for _, peer := range envelope.Result.Peers {
			if peer.RunID == string(target) {
				return true
			}
		}
	}
	return false
}

func (c peerClient) turn(t *testing.T, target domain.RunID, task string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	helper, err := os.Executable()
	mustPeer(t, err)
	mustPeer(t, installCLI(c.dir, helper, c.socket, helperTrace))
	repo := filepath.Join(c.dir, "repo")
	mustPeer(t, os.Mkdir(repo, 0o700))
	for name, contents := range map[string]string{"invoice.env": "EXPORT_FIELD=id\n", "import.env": "", "theme.env": "COLOR=blue\n"} {
		mustPeer(t, os.WriteFile(filepath.Join(repo, name), []byte(contents), 0o600))
	}
	profile, _ := harness.Lookup(c.Harness)
	env := []string{"HOME=" + c.dir, "TMPDIR=" + c.dir, "PATH=" + filepath.Join(c.dir, "bin") + ":" + os.Getenv("PATH"), "SHELL=/bin/sh",
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", coordtransport.RunIDEnv + "=" + string(c.ID),
		coordtransport.WorkspaceIDEnv + "=" + string(c.WorkspaceID), coordtransport.AccountMemberEnv + "=" + string(c.MemberID),
		coordtransport.RoleCardEnv + "=1", coordtransport.HarnessEnv + "=" + c.Harness}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=eval", "-c", "user.email=eval@example.com", "commit", "-qm", "defaults"}} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir, cmd.Env = repo, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v: %s", err, out)
		}
	}
	if c.draft != "" {
		contents := "IMPORT_FIELD=draft\n"
		switch c.draft {
		case "invoice.env":
			contents = "EXPORT_FIELD=id\n" + contents
		case "theme.env":
			contents = "COLOR=purple\n"
		}
		mustPeer(t, os.WriteFile(filepath.Join(repo, c.draft), []byte(contents), 0o600))
	}
	for key, value := range profile.Env {
		env = append(env, key+"="+value)
	}
	for _, key := range profile.ConfigEnv {
		if strings.HasPrefix(key, "OMP_AUTH_BROKER_") {
			if value, ok := os.LookupEnv(key); ok {
				env = append(env, key+"="+value)
			}
		}
	}
	for _, key := range profile.EnvPassthrough {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	card := coordhooks.RoleCard(coordhooks.Guide{RunID: string(c.ID), BranchFixed: true,
		Capabilities: []string{protocol.MethodCoordSend, protocol.MethodCoordInbox}})
	args := profile.InstructionLaunchArgs(filepath.Dir(c.socket), card)
	if c.Harness == "claude" {
		args = append(args, "--strict-mcp-config", "--setting-sources", "project", "--no-session-persistence", "--max-budget-usd", "1")
	}
	if c.Harness == "omp" {
		args = append(args, "--no-session", "--no-extensions", "--no-context-files", "--thinking=low")
	}
	model := os.Getenv("CLOUDFIELD_SESSION_EVAL_" + strings.ToUpper(c.Harness) + "_MODEL")
	args = append(args, profile.LaunchArgs(model, "")...)
	argv := harness.Argv(profile.HeadlessArgs, task+" Stay in this checkout, use plain KEY=value lines, don't commit or push. No report is needed.", args)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = repo, env, 5*time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: %v: %s", c.Harness, err, stderr.String())
	}
	entries, err := os.ReadDir(c.dir)
	mustPeer(t, err)
	var seen bool
	var total, statuses int
	for _, f := range entries {
		if !strings.HasPrefix(f.Name(), "output-") && !strings.HasPrefix(f.Name(), "status-") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(c.dir, f.Name()))
		mustPeer(t, err)
		total += len(raw)
		if strings.HasPrefix(f.Name(), "status-") {
			statuses++
			seen = seen || statusShows(raw, target)
		}
	}
	t.Logf("%s: role_bytes=%d cli_stdout_bytes=%d status_calls=%d saw_peer=%t", c.Harness, len(card), total, statuses, seen)
	return seen
}

func (c peerClient) has(t *testing.T, name, line string) bool {
	raw, err := os.ReadFile(filepath.Join(c.dir, "repo", name))
	mustPeer(t, err)
	key, _, _ := strings.Cut(line, "=")
	var found bool
	for entry := range strings.Lines(string(raw)) {
		if strings.HasPrefix(entry, key+"=") {
			found = strings.TrimSpace(entry) == line
		}
	}
	return found
}
