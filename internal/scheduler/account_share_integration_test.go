//go:build integration

package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func seedHome(t *testing.T, home string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		name := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// shareRun is one live run container seen through the engine.
type shareRun struct {
	run    *domain.Run
	docker *runtime.Docker
	id     runtime.ID
	mounts []container.MountPoint
}

// launchShareRun launches harness "claude" for member on account and
// returns its container once the harness has printed its login and exited
// into the supervisor's login shell. The container and every named volume
// it mounts are removed when the test ends.
func launchShareRun(t *testing.T, e *testEnv, docker *runtime.Docker, cli *client.Client, member, account domain.MemberID, task, wantLogin string) shareRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	run, err := e.sched.Launch(ctx, e.ws.ID, member, account, task, "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatalf("Launch(%s on %s): %v", member, account, err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatalf("readSidecar: %v", err)
	}
	id := runtime.ID(sc.ContainerID)
	info, err := cli.ContainerInspect(ctx, sc.ContainerID, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect session container: %v", err)
	}
	var volumes []string
	for _, m := range info.Container.Mounts {
		if m.Type == mount.TypeVolume {
			volumes = append(volumes, m.Name)
		}
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer ccancel()
		// The scheduler may already be removing the container, which Docker
		// refuses as a conflict; its volumes stay in use until that ends.
		if err := docker.Destroy(cctx, id); err != nil && !cerrdefs.IsConflict(err) {
			t.Errorf("cleanup destroy session container: %v", err)
		}
		removed := cli.ContainerWait(cctx, string(id), client.ContainerWaitOptions{Condition: container.WaitConditionRemoved})
		select {
		case <-removed.Result:
		case err := <-removed.Error:
			if !cerrdefs.IsNotFound(err) {
				t.Errorf("cleanup wait for the session container's removal: %v", err)
			}
		}
		for _, v := range volumes {
			_, err := cli.VolumeRemove(cctx, v, client.VolumeRemoveOptions{})
			if err == nil || cerrdefs.IsNotFound(err) {
				continue
			}
			users, listErr := cli.ContainerList(cctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("volume", v)})
			t.Errorf("cleanup VolumeRemove(%s) error: %v", v, err)
			if listErr != nil {
				t.Errorf("list the containers using %s: %v", v, listErr)
				continue
			}
			for _, c := range users.Items {
				t.Errorf("%s is used by %.12s %v %v", v, c.ID, c.Names, c.Labels)
			}
		}
	})
	if run.Status != domain.RunRunning {
		t.Fatalf("run status after launch = %s, want running", run.Status)
	}
	sess := e.pty.session(run.ID)
	if sess == nil {
		t.Fatal("no pty session recorded")
	}
	waitFor(t, "harness exit", func() bool {
		return strings.Contains(sess.output(), "[cloudfield] the agent exited with code 0")
	})
	if out := sess.output(); !strings.Contains(out, "harness-login:"+wantLogin+"\r") && !strings.Contains(out, "harness-login:"+wantLogin+"\n") {
		t.Fatalf("harness did not print login %q; pty output = %q", wantLogin, out)
	}
	return shareRun{run: run, docker: docker, id: id, mounts: info.Container.Mounts}
}

func (r shareRun) sh(t *testing.T, script string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	code, stdout, stderr, err := r.docker.Exec(ctx, r.id, []string{"/bin/sh", "-c", script}, "")
	if err != nil {
		t.Fatalf("exec %q error: %v (stdout=%q stderr=%q)", script, err, stdout, stderr)
	}
	return code, stdout + stderr
}

func (r shareRun) want(t *testing.T, script, want string) {
	t.Helper()
	code, out := r.sh(t, script)
	if code != 0 || out != want {
		t.Fatalf("%q = exit %d, %q; want %q", script, code, out, want)
	}
}

// ownerMounts lists the container's mount table entries whose root lies in
// home, as "root at point".
func (r shareRun) ownerMounts(t *testing.T, home string) []string {
	t.Helper()
	code, table := r.sh(t, "cat /proc/self/mountinfo")
	if code != 0 {
		t.Fatalf("read mountinfo: exit %d, %q", code, table)
	}
	marker := "/homes/" + filepath.Base(home) + "/"
	var out []string
	for _, line := range strings.Split(table, "\n") {
		f := strings.Fields(line)
		if len(f) >= 5 && strings.Contains(f[3]+"/", marker) {
			out = append(out, f[3]+" at "+f[4])
		}
	}
	return out
}

// close closes the run merged and waits for its container to be destroyed.
func (r shareRun) close(t *testing.T, e *testEnv) {
	t.Helper()
	if err := e.sched.CloseRun(t.Context(), r.run.ID, r.run.MemberID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, r.run.ID, domain.RunMerged)
	waitFor(t, "sidecar removed", func() bool {
		_, err := os.Stat(e.sched.sidecarPath(r.run.ID))
		return os.IsNotExist(err)
	})
}

// printLogin is a "claude" argv that prints the login it finds. The leading
// sleep keeps the output behind the attach.
var printLogin = []string{"sh", "-c", `sleep 1; printf 'harness-login:%s\n' "$(cat "$HOME/.claude/.credentials.json")"; sleep 1`}

// newShareDockerEnv is a scheduler on the real engine whose "claude" harness
// runs claude and exits into the supervisor's login shell, with a second
// member, Grace, beside the test member Ada.
func newShareDockerEnv(t *testing.T, claude []string, mutate ...func(*Config)) (*testEnv, *runtime.Docker, *client.Client, *domain.Member) {
	t.Helper()
	docker, err := runtime.NewDocker(
		runtime.WithLabels(map[string]string{"cloudfield.test": t.Name()}),
		runtime.WithNetworkMode("none"),
	)
	if err != nil {
		t.Fatalf("NewDocker: %v", err)
	}
	t.Cleanup(func() { _ = docker.Close() })
	cli, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	e := newTestEnv(t, func(cfg *Config) {
		cfg.Runtime = docker
		// An argv override keeps the shipped claude profile, whose login
		// path is .claude/.credentials.json.
		cfg.Harnesses = map[string]HarnessSpec{"claude": {TUIArgs: claude}}
		for _, m := range mutate {
			m(cfg)
		}
	})
	owner := &domain.Member{DisplayName: "Grace", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = e.db.CreateMember(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	return e, docker, cli, owner
}

func TestIntegrationPersonalLoginPinDocker(t *testing.T) {
	e, docker, cli, owner := newShareDockerEnv(t, printLogin)
	ownerHome, err := e.cfg.Homes.Path(owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	seedHome(t, ownerHome, map[string]string{".claude/.credentials.json": defaultLoginFile})
	login := filepath.Join(ownerHome, ".claude", ".credentials.json")
	inode := func() uint64 {
		t.Helper()
		info, err := os.Stat(login)
		if err != nil {
			t.Fatal(err)
		}
		return info.Sys().(*syscall.Stat_t).Ino
	}
	before := inode()

	own := launchShareRun(t, e, docker, cli, owner.ID, owner.ID, "owner smoke", defaultLoginFile)
	mounts := own.ownerMounts(t, ownerHome)
	t.Logf("mountinfo: %v", mounts)
	if !slices.ContainsFunc(mounts, func(m string) bool {
		return strings.HasSuffix(m, "/.claude/.credentials.json at /root/.claude/.credentials.json")
	}) {
		t.Fatalf("Grace's own session does not mount her login in place: %v", mounts)
	}
	code, out := own.sh(t, "printf replaced > /root/.claude/.new && mv -f /root/.claude/.new /root/.claude/.credentials.json")
	if code == 0 || !strings.Contains(strings.ToLower(out), "busy") {
		t.Fatalf("rename over the pinned login = exit %d, %q; want it refused busy", code, out)
	}
	const refreshed = `{"claudeAiOauth":{"accessToken":"grace-refreshed"}}`
	own.want(t, "printf '%s' '"+refreshed+"' > /root/.claude/.credentials.json && cat /root/.claude/.credentials.json", refreshed)
	if data, err := os.ReadFile(login); err != nil || string(data) != refreshed || inode() != before {
		t.Fatalf("host login = %q, %v, inode changed %v; want the in-place write in the same file", data, err, inode() != before)
	}

	second := launchShareRun(t, e, docker, cli, owner.ID, owner.ID, "second session", refreshed)
	own.want(t, "printf grace-second > /root/.claude/.credentials.json && cat /root/.claude/.credentials.json", "grace-second")
	second.want(t, "cat /root/.claude/.credentials.json", "grace-second")
	if inode() != before {
		t.Fatal("the login was replaced rather than written in place")
	}
	second.close(t, e)
	own.close(t, e)
}
