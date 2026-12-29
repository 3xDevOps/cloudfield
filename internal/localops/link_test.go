package localops

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/testhome"
)

// writeTestFile is a tiny os.WriteFile wrapper shared by the git-backed
// tests.
func writeTestFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

// useTempConfigDir keeps cli.Save/cli.Load away from the real user
// config directory: testhome.Isolate sets CLOUDFIELD_CONFIG_DIR, which
// cli.Path reads ahead of every platform lookup, and this proves the
// resolved path landed inside the scratch home.
func useTempConfigDir(t *testing.T) {
	t.Helper()
	dir := testhome.Isolate(t)
	path, err := cli.Path()
	if err != nil {
		t.Fatal(err)
	}
	if rel, err := filepath.Rel(dir, path); err != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("config path %s escaped %s", path, dir)
	}
}

func TestLinkRepoSetsRemoteAndSavesConfig(t *testing.T) {
	requireGit(t)
	useTempConfigDir(t)
	repo := t.TempDir()
	git(t, repo, "init")

	cfg := cli.Config{Addr: "host:2222", User: "alice"}
	updated, remote, _, err := LinkRepo(cfg, repo, "ws_1")
	if err != nil {
		t.Fatalf("LinkRepo: %v", err)
	}
	url := remote.URL
	if want := (Remote{"cloudfield", "ssh://alice@host:2222/ws_1.git"}); remote != want {
		t.Fatalf("remote = %+v, want %+v", remote, want)
	}
	if updated.Repo == "" {
		t.Fatal("updated config has no repo")
	}
	if got := git(t, repo, "remote", "get-url", "cloudfield"); got != url {
		t.Fatalf("remote url = %q, want %q", got, url)
	}

	saved, err := cli.Load()
	if err != nil {
		t.Fatalf("Load after LinkRepo: %v", err)
	}
	if saved.Repo != updated.Repo || saved.Addr != "host:2222" ||
		!slices.Equal(saved.Repos, []cli.LinkedRepo{{WorkspaceID: "ws_1", Path: updated.Repo}}) {
		t.Fatalf("saved config = %+v", saved)
	}

	// Linking again updates the existing remote instead of failing on
	// a duplicate add.
	_, remote2, _, err := LinkRepo(cfg, repo, "ws_2")
	if err != nil {
		t.Fatalf("second LinkRepo: %v", err)
	}
	if got := git(t, repo, "remote", "get-url", "cloudfield"); got != remote2.URL {
		t.Fatalf("remote url after relink = %q, want %q", got, remote2.URL)
	}
}

func TestLinkRepoExplainsConflictingDirectRemote(t *testing.T) {
	requireGit(t)
	useTempConfigDir(t)
	repo := t.TempDir()
	git(t, repo, "init")
	old := "ssh://cloudfield@one.example:2222/ws_1.git"
	git(t, repo, "remote", "add", "cloudfield", old)
	cfg := cli.Config{Addr: "two.example:2222"}
	_, _, _, err := LinkRepo(cfg, repo, "ws_2")
	if err == nil || !strings.Contains(err.Error(), "git remote rename cloudfield cloudfield-previous") {
		t.Fatalf("LinkRepo error = %v, want a command to preserve the existing remote", err)
	}
	git(t, repo, "remote", "rename", "cloudfield", "cloudfield-previous")
	if _, _, _, err := LinkRepo(cfg, repo, "ws_2"); err != nil {
		t.Fatal(err)
	}
	if got := git(t, repo, "remote", "get-url", "cloudfield-previous"); got != old {
		t.Fatalf("previous remote = %q, want %q", got, old)
	}
}

func TestRepoForUsesOnlyRecordedWorkspaceLinks(t *testing.T) {
	cfg := cli.Config{Repo: "/src/other", Repos: []cli.LinkedRepo{{WorkspaceID: "ws_new", Path: "/src/new"}}}
	for workspace, want := range map[string]string{"ws_new": "/src/new", "ws_other": ""} {
		if got := RepoFor(cfg, workspace); got != want {
			t.Errorf("RepoFor(%s) = %q, want %q", workspace, got, want)
		}
	}
}

func TestLinkRepoKeepsOtherLinkedClones(t *testing.T) {
	requireGit(t)
	useTempConfigDir(t)
	old := t.TempDir()
	git(t, old, "init")
	git(t, old, "remote", "add", "cloudfield", "ssh://alice@host:2222/ws_old.git")
	repo := t.TempDir()
	git(t, repo, "init")
	updated, _, _, err := LinkRepo(cli.Config{Addr: "host:2222", User: "alice", Repo: old, Repos: []cli.LinkedRepo{{WorkspaceID: "ws_old", Path: old}}}, repo, "ws_new")
	if err != nil {
		t.Fatal(err)
	}
	for workspace, want := range map[string]string{"ws_old": old, "ws_new": updated.Repo} {
		if got := RepoFor(updated, workspace); got != want {
			t.Errorf("RepoFor(%s) = %q; want %q", workspace, got, want)
		}
	}
}

// A clone another process saved after the caller read its config survives a
// link made through a named profile.
func TestLinkRepoKeepsCloneSavedMeanwhile(t *testing.T) {
	requireGit(t)
	useTempConfigDir(t)
	repo := t.TempDir()
	git(t, repo, "init")
	selected := cli.Config{Addr: "prod:2222", User: "alice", Active: "prod"}
	onDisk := cli.Config{
		Addr:  "default:2222",
		Links: []cli.NamedLink{{Name: "prod", Addr: "prod:2222", User: "alice"}},
		Repos: []cli.LinkedRepo{{WorkspaceID: "ws_other", Path: "/clones/other"}},
	}
	if err := cli.Save(onDisk); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := LinkRepo(selected, repo, "ws_new"); err != nil {
		t.Fatal(err)
	}
	got, err := cli.Load()
	if err != nil {
		t.Fatal(err)
	}
	for workspace, want := range map[string]string{"ws_other": "/clones/other", "ws_new": got.Links[0].Repo} {
		if p := RepoFor(got, workspace); p != want {
			t.Errorf("RepoFor(%s) = %q; want %q", workspace, p, want)
		}
	}
}

func TestLinkRepoRefusesChangedNamedProfileBeforeWritingRemote(t *testing.T) {
	requireGit(t)
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("changed=%v", changed), func(t *testing.T) {
			useTempConfigDir(t)
			repo := t.TempDir()
			git(t, repo, "init")
			git(t, repo, "remote", "add", "cloudfield", "ssh://alice@original:2222/ws_original.git")
			selected := cli.Config{Addr: "prod:2222", User: "alice", Active: "prod"}
			saved := cli.Config{Addr: "default:2222"}
			if changed {
				saved.Links = []cli.NamedLink{{Name: "prod", Addr: "replacement:2222", User: "alice"}}
			}
			if err := cli.Save(saved); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := LinkRepo(selected, repo, "ws_new"); err == nil {
				t.Fatal("link accepted a removed or changed profile")
			}
			if got := git(t, repo, "remote", "get-url", "cloudfield"); got != "ssh://alice@original:2222/ws_original.git" {
				t.Fatalf("remote changed on refusal: %s", got)
			}
		})
	}
}

// TestLinkRepoLeavesRealConfigAlone stands a sentinel config where the
// platform lookup says the user's real one lives (a scratch stand-in,
// never the developer's own), isolates the test, then points HOME,
// XDG_CONFIG_HOME, and AppData back at the sentinel. CLOUDFIELD_CONFIG_DIR
// still names the scratch directory, and LinkRepo must write only there.
// This guards against the macOS overwrite an earlier helper caused by
// setting XDG_CONFIG_HOME and AppData alone.
func TestLinkRepoLeavesRealConfigAlone(t *testing.T) {
	requireGit(t)
	real := t.TempDir()
	t.Setenv("HOME", real)
	t.Setenv("USERPROFILE", real)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(real, ".config"))
	t.Setenv("AppData", filepath.Join(real, "AppData", "Roaming"))
	t.Setenv(testhome.ConfigDirEnv, "")
	realPath, err := cli.Path()
	if err != nil {
		t.Fatal(err)
	}
	if rel, rerr := filepath.Rel(real, realPath); rerr != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("stand-in real config %s is outside %s", realPath, real)
	}
	if err = os.MkdirAll(filepath.Dir(realPath), 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := "{\"addr\":\"sentinel:2222\"}\n"
	if err = os.WriteFile(realPath, []byte(sentinel), 0o600); err != nil {
		t.Fatal(err)
	}

	useTempConfigDir(t)
	pinned, err := cli.Path()
	if err != nil {
		t.Fatal(err)
	}
	if pinned == realPath {
		t.Fatalf("isolation reused the stand-in real path %s", realPath)
	}
	// Every platform lookup names the stand-in again; only the dedicated
	// variable still points at the scratch directory.
	t.Setenv("HOME", real)
	t.Setenv("USERPROFILE", real)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(real, ".config"))
	t.Setenv("AppData", filepath.Join(real, "AppData", "Roaming"))
	if dir, derr := os.UserConfigDir(); derr != nil || !strings.HasPrefix(realPath, dir) {
		t.Fatalf("platform lookup does not point at the stand-in: dir %q err %v", dir, derr)
	}

	repo := t.TempDir()
	git(t, repo, "init")
	if _, _, _, err = LinkRepo(cli.Config{Addr: "host:2222", User: "alice"}, repo, "ws_1"); err != nil {
		t.Fatalf("LinkRepo: %v", err)
	}
	git(t, repo, "remote", "rename", "cloudfield", "first-server")
	if _, _, _, err = LinkRepo(cli.Config{Addr: "other:2222", User: "alice"}, repo, "ws_2"); err != nil {
		t.Fatalf("second LinkRepo: %v", err)
	}

	got, err := os.ReadFile(realPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != sentinel {
		t.Fatalf("LinkRepo rewrote the stand-in real config %s:\n%s", realPath, got)
	}
	saved, err := os.ReadFile(pinned)
	if err != nil {
		t.Fatalf("pinned config %s not written: %v", pinned, err)
	}
	if !strings.Contains(string(saved), "other:2222") {
		t.Fatalf("pinned config = %s", saved)
	}
}

func TestLinkRepoRejectsNonRepo(t *testing.T) {
	requireGit(t)
	useTempConfigDir(t)
	if _, _, _, err := LinkRepo(cli.Config{Addr: "host:2222"}, t.TempDir(), "ws_1"); err == nil {
		t.Fatal("LinkRepo accepted a non-git directory")
	}
	if _, _, _, err := LinkRepo(cli.Config{Addr: "host:2222"}, "", "ws_1"); err == nil {
		t.Fatal("LinkRepo accepted an empty repo path")
	}
}

func TestGitRemoteAddsThenUpdates(t *testing.T) {
	requireGit(t)
	repo := t.TempDir()
	git(t, repo, "init")

	if _, err := GitRemote(cli.Config{}, repo, "ssh://a@h:1/x.git", io.Discard, io.Discard); err != nil {
		t.Fatalf("GitRemote add: %v", err)
	}
	if got := git(t, repo, "remote", "get-url", "cloudfield"); got != "ssh://a@h:1/x.git" {
		t.Fatalf("remote after add = %q", got)
	}
	if _, err := GitRemote(cli.Config{}, repo, "ssh://b@h:2/y.git", io.Discard, io.Discard); err != nil {
		t.Fatalf("GitRemote set-url: %v", err)
	}
	if got := git(t, repo, "remote", "get-url", "cloudfield"); got != "ssh://b@h:2/y.git" {
		t.Fatalf("remote after set-url = %q", got)
	}
}

func TestGitRemoteUpdatesTheRemoteForThisServer(t *testing.T) {
	requireGit(t)
	cfg := cli.Config{Addr: "host:2222", User: "cloudfield"}
	url := cli.GitURL("cloudfield", "host:2222", "ws_2")

	repo := t.TempDir()
	git(t, repo, "init")
	git(t, repo, "remote", "add", "cloudfield", "ssh://cloudfield@host:2222/ws_1.git")
	if name, err := GitRemote(cfg, repo, url, io.Discard, io.Discard); err != nil || name != "cloudfield" {
		t.Fatalf("GitRemote = %q, %v; want cloudfield", name, err)
	}
	if got := git(t, repo, "remote"); got != "cloudfield" {
		t.Fatalf("remotes = %q, want cloudfield alone", got)
	}
	if got := git(t, repo, "remote", "get-url", "cloudfield"); got != url {
		t.Fatalf("cloudfield = %q, want %q", got, url)
	}

	contributor := t.TempDir()
	git(t, contributor, "init")
	git(t, contributor, "remote", "add", "cloudfield", "git@github.com:acme/cloudfield.git")
	if _, err := GitRemote(cfg, contributor, url, io.Discard, io.Discard); err == nil {
		t.Fatal("overwrote an unrelated cloudfield remote")
	}
	if got := git(t, contributor, "remote", "get-url", "cloudfield"); got != "git@github.com:acme/cloudfield.git" {
		t.Fatalf("the contributor's cloudfield remote moved to %q", got)
	}
}

func TestMoveRemoteMovesACloudfieldRemote(t *testing.T) {
	requireGit(t)
	testhome.Isolate(t)

	prev := cli.Config{Addr: "old.example:2222", User: "cloudfield"}
	repo := t.TempDir()
	git(t, repo, "init")
	git(t, repo, "remote", "add", "cloudfield", cli.GitURL("cloudfield", prev.GitHost(), "ws_1"))
	prev.Repos = []cli.LinkedRepo{{WorkspaceID: "ws_1", Path: repo}}
	cfg := prev
	cfg.Addr, cfg.ServerID = "", testServerID

	moved, err := MoveRemote(prev, cfg, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	want := Remote{"cloudfield", cli.GitURL("cloudfield", cfg.GitHost(), "ws_1")}
	if moved != want {
		t.Fatalf("MoveRemote = %+v, want %+v", moved, want)
	}
	if got := git(t, repo, "remote", "get-url", "cloudfield"); got != want.URL {
		t.Fatalf("cloudfield = %q, want %q", got, want.URL)
	}
}

func TestOriginURL(t *testing.T) {
	requireGit(t)
	repo := t.TempDir()
	git(t, repo, "init")

	got, err := OriginURL(repo)
	if err != nil || got != "" {
		t.Fatalf("OriginURL without an origin = (%q, %v), want (\"\", nil)", got, err)
	}

	const upstream = "https://github.com/acme/app.git"
	git(t, repo, "remote", "add", "origin", upstream)
	got, err = OriginURL(repo)
	if err != nil {
		t.Fatalf("OriginURL: %v", err)
	}
	if got != upstream {
		t.Fatalf("OriginURL = %q, want %q", got, upstream)
	}

	if _, err := OriginURL(filepath.Join(repo, "not-a-repo")); err == nil {
		t.Fatal("OriginURL outside a repository should fail")
	}
}

func TestMoveRemoteMovesEveryLinkedClone(t *testing.T) {
	requireGit(t)
	testhome.Isolate(t)
	prev := cli.Config{Addr: "old.example:2222", User: "cloudfield"}
	cfg := cli.Config{User: "cloudfield", ServerID: testServerID}
	clone := func(url string) string {
		repo := t.TempDir()
		git(t, repo, "init")
		if _, err := GitRemote(cli.Config{}, repo, url, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		return repo
	}
	first := clone(cli.GitURL("cloudfield", prev.GitHost(), "ws_1"))
	second := clone(cli.GitURL("cloudfield", prev.GitHost(), "ws_2"))
	other := clone(cli.GitURL("cloudfield", "other.example:2222", "ws_3"))
	prev.Repo = second
	prev.Repos = []cli.LinkedRepo{{WorkspaceID: "ws_1", Path: first}, {WorkspaceID: "ws_2", Path: second}, {WorkspaceID: "ws_3", Path: other}}
	cfg.Repo, cfg.Repos = prev.Repo, prev.Repos

	if _, err := MoveRemote(prev, cfg, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	for repo, ws := range map[string]string{first: "ws_1", second: "ws_2"} {
		if got, want := git(t, repo, "remote", "get-url", "cloudfield"), cli.GitURL("cloudfield", cfg.GitHost(), ws); got != want {
			t.Errorf("%s remote = %q, want %q", ws, got, want)
		}
	}
	if got, want := git(t, other, "remote", "get-url", "cloudfield"), cli.GitURL("cloudfield", "other.example:2222", "ws_3"); got != want {
		t.Errorf("another server's remote = %q, want it untouched (%q)", got, want)
	}
}

func TestLinkRepoReturnsGitsGuidanceOnSuccess(t *testing.T) {
	requireGit(t)
	useTempConfigDir(t)
	repo := t.TempDir()
	git(t, repo, "init")
	git(t, repo, "config", "core.sshCommand", "ssh -i ~/.ssh/work")
	cfg := cli.Config{User: "cloudfield", EdgeURL: "https://edge.example", ServerID: testServerID}
	_, _, out, err := LinkRepo(cfg, repo, "ws_1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "config core.sshCommand") {
		t.Fatalf("output %q lacks the command that repairs core.sshCommand", out)
	}
}

// `cfd link --repo` links the clone after a call to the server.
func TestLinkRepoKeepsAnUpdateSettingChangedMeanwhile(t *testing.T) {
	requireGit(t)
	useTempConfigDir(t)
	repo := t.TempDir()
	git(t, repo, "init")
	read := cli.Config{Addr: "host:2222", User: "alice"}
	changed := read
	changed.AutoUpdate = "off"
	if err := cli.Save(changed); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := LinkRepo(read, repo, "ws_1"); err != nil {
		t.Fatal(err)
	}
	if saved, err := cli.Saved(); err != nil || saved.AutoUpdates() {
		t.Fatalf("saved = %+v, %v, want automatic updates off", saved, err)
	}
}

func TestGitRemoteRelinksOnlyAnEdgeRemote(t *testing.T) {
	requireGit(t)
	useTempConfigDir(t)
	cfg := cli.Config{ServerID: testServerID}
	want := cli.GitURL("", cfg.GitHost(), "ws_2")
	old := cli.GitURL("", cli.EdgeHost(strings.Repeat("b", len(testServerID))), "ws_1")
	for _, tc := range []struct {
		name, fetch, push string
		relink            bool
	}{
		{"other edge", old, "", true},
		{"custom push", old, "git@example.com:mine/repo.git", false},
		{"custom fetch", "git@example.com:mine/repo.git", old, false},
		{"unrelated host", strings.Replace(old, ".invalid", ".invalid.example", 1), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			git(t, repo, "init")
			git(t, repo, "remote", "add", "cloudfield", tc.fetch)
			if tc.push != "" {
				git(t, repo, "remote", "set-url", "--push", "cloudfield", tc.push)
			}
			name, err := GitRemote(cfg, repo, want, io.Discard, io.Discard)
			if tc.relink {
				if err != nil || name != "cloudfield" {
					t.Fatalf("GitRemote = %q, %v", name, err)
				}
				tc.fetch = want
			} else if err == nil {
				t.Fatal("replaced an unrelated remote")
			}
			if got := git(t, repo, "remote", "get-url", "cloudfield"); got != tc.fetch {
				t.Errorf("fetch = %q, want %q", got, tc.fetch)
			}
			if tc.push == "" {
				tc.push = tc.fetch
			}
			if got := git(t, repo, "remote", "get-url", "--push", "cloudfield"); got != tc.push {
				t.Errorf("push = %q, want %q", got, tc.push)
			}
		})
	}
}
