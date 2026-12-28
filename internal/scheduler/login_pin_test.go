package scheduler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const (
	claudeLogin  = ".claude/.credentials.json"
	geminiLogin  = ".gemini/oauth_creds.json"
	claudeConfig = ".claude/.claude.json"
)

func newPinEnv(t *testing.T, mutate ...func(*Config)) *accountEnv {
	t.Helper()
	e := newAccountEnv(t, func(cfg *Config) {
		cfg.Harnesses["codex"] = HarnessSpec{TUIArgs: []string{"fake-codex", "{task}"}}
		for _, m := range mutate {
			m(cfg)
		}
	})
	return e
}

func (e *accountEnv) ownRun(t *testing.T) runtime.Spec {
	t.Helper()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "own", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatalf("own Launch: %v", err)
	}
	return e.rt.byName(string(run.ID)).spec
}

func (e *accountEnv) terminal(t *testing.T) runtime.Spec {
	t.Helper()
	if _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatalf("EnsureTerminal: %v", err)
	}
	return e.rt.byName(terminalContainerName(e.member.ID)).spec
}

func (e *accountEnv) pin(login string) runtime.Mount {
	return runtime.Mount{HostPath: e.adaHome, Subpath: login, ContainerPath: "/root/" + login}
}

// pins are the sharer's own logins that their CLIs replace by rename, and
// the path a shared session's account config copy is mounted at.
func (e *accountEnv) pins() []runtime.Mount {
	return []runtime.Mount{e.pin(claudeLogin), e.pin(claudeConfig), e.pin(geminiLogin)}
}

func subpathMounts(spec runtime.Spec) []runtime.Mount {
	var out []runtime.Mount
	for _, m := range spec.Mounts {
		if m.Subpath != "" {
			out = append(out, m)
		}
	}
	return out
}

// Login protection is independent of reconstructible cache mounts: HOME and
// cache storage belong to the launcher, while only explicit login subpaths
// may expose another account's home.
func (e *accountEnv) assertLoginMounts(t *testing.T, spec runtime.Spec, pool string, pins ...runtime.Mount) {
	t.Helper()
	home := runtime.Mount{HostPath: e.adaHome, ContainerPath: "/root"}
	if got, ok := mountFor(spec, "/root"); !ok || got != home || spec.Env["HOME"] != "/root" {
		t.Fatalf("launcher HOME = %+v, %q; want %+v", got, spec.Env["HOME"], home)
	}
	if got := subpathMounts(spec); !slices.Equal(got, pins) {
		t.Fatalf("protected login mounts = %+v, want %+v", got, pins)
	}
	cache := runtime.Mount{
		HostPath:      filepath.Join(e.cfg.Homes.CacheRoot(), string(e.member.ID), pool, "data"),
		ContainerPath: "/cloudfield-cache",
	}
	if pool == "runs" {
		cache.Kind = runtime.MountCache
	}
	if got, ok := mountFor(spec, cache.ContainerPath); !ok || got != cache {
		t.Fatalf("launcher cache = %+v, want %+v", got, cache)
	}
	for _, mount := range spec.Mounts {
		reach := filepath.Join(mount.HostPath, mount.Subpath)
		if (within(reach, e.ownerHome) || within(e.ownerHome, reach)) && !slices.Contains(pins, mount) {
			t.Fatalf("unexpected account-owner exposure: %+v", mount)
		}
		if (mount.ContainerPath == "/root" || strings.HasPrefix(mount.ContainerPath, "/root/")) &&
			mount != home && !slices.Contains(pins, mount) {
			t.Fatalf("unexpected mount over protected HOME: %+v", mount)
		}
		if within(mount.HostPath, e.cfg.Homes.CacheRoot()) && mount != cache {
			t.Fatalf("unexpected cache exposure: %+v", mount)
		}
	}
}

// Pin login files in both sessions and terminals, creating empty files when missing.
func TestMemberContainersPinTheirOwnLogin(t *testing.T) {
	t.Parallel()
	e := newPinEnv(t)
	spec := e.ownRun(t)
	e.assertLoginMounts(t, spec, "runs", e.pins()...)
	for _, login := range []string{claudeLogin, geminiLogin} {
		info, err := os.Lstat(filepath.Join(e.adaHome, login))
		if err != nil || !info.Mode().IsRegular() || info.Size() != 0 || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s stub = %v, %v; want an empty 0600 file", login, info, err)
		}
	}

	terminal := e.terminal(t)
	e.assertLoginMounts(t, terminal, "terminal", e.pins()...)
}

// An existing login is pinned as it is: content and mode unchanged.
func TestMemberPinLeavesExistingLoginUnchanged(t *testing.T) {
	t.Parallel()
	e := newPinEnv(t)
	name := filepath.Join(e.adaHome, claudeLogin)
	writeHomeFiles(t, e.adaHome, claudeLogin)
	if err := os.Chmod(name, 0o640); err != nil {
		t.Fatal(err)
	}
	spec := e.ownRun(t)
	if got := subpathMounts(spec); !slices.Equal(got, e.pins()) {
		t.Fatalf("subpath mounts = %+v, want %+v", got, e.pins())
	}
	data, err := os.ReadFile(name)
	if err != nil || string(data) != defaultLoginFile {
		t.Fatalf("login content = %q, %v; want it unchanged", data, err)
	}
	if info, err := os.Lstat(name); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("login mode = %v, %v; want 0640", info, err)
	}
}

// preSubpathEngine is an engine older than Docker 26.0, which cannot mount
// a path beneath a member home.
type preSubpathEngine struct{ *fakeRuntime }

func (preSubpathEngine) CheckSubpathAPI(context.Context) error {
	return fmt.Errorf("runtime: docker engine API %q %w", "1.44", runtime.ErrSubpathAPI)
}

// On an engine that cannot mount a subpath, which cannot mount a shared
// login either, nothing is pinned and the member's own run still starts.
func TestOlderEngineLaunchesWithoutPins(t *testing.T) {
	t.Parallel()
	e := newPinEnv(t, func(cfg *Config) { cfg.Runtime = preSubpathEngine{cfg.Runtime.(*fakeRuntime)} })
	e.assertLoginMounts(t, e.ownRun(t), "runs")
}

func TestMemberUnshareableLoginIsNotPinned(t *testing.T) {
	t.Parallel()
	for name, plant := range map[string]func(t *testing.T, home string){
		"symlinked file": func(t *testing.T, home string) {
			writeHomeFiles(t, home, ".elsewhere")
			if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
				t.Fatal(err)
			}
			replaceWithLink(t, filepath.Join(home, claudeLogin), filepath.Join(home, ".elsewhere"))
		},
		"symlinked directory": func(t *testing.T, home string) {
			writeHomeFiles(t, home, ".elsewhere/.credentials.json")
			replaceWithLink(t, filepath.Join(home, ".claude"), ".elsewhere")
		},
		"directory": func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, claudeLogin), 0o700); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newPinEnv(t)
			plant(t, e.adaHome)
			// The account config path shares ~/.claude with the login.
			want := []runtime.Mount{e.pin(claudeConfig), e.pin(geminiLogin)}
			if name == "symlinked directory" {
				want = want[1:]
			}
			if got := subpathMounts(e.ownRun(t)); !slices.Equal(got, want) {
				t.Fatalf("run subpath mounts = %+v, want only %+v", got, want)
			}
			if got := subpathMounts(e.terminal(t)); !slices.Equal(got, want) {
				t.Fatalf("terminal subpath mounts = %+v, want only %+v", got, want)
			}
		})
	}
}
func TestMemberPlaceholderIsNotALogin(t *testing.T) {
	t.Parallel()
	e := newPinEnv(t)
	if got := subpathMounts(e.ownRun(t)); !slices.Equal(got, e.pins()) {
		t.Fatalf("sharer run subpath mounts = %+v, want the pins", got)
	}
	if got := subpathMounts(e.terminal(t)); !slices.Equal(got, e.pins()) {
		t.Fatalf("sharer terminal subpath mounts = %+v, want the pins", got)
	}
}

// A login file with another hard link in the sharer's home is neither shared
// nor pinned: handing it over would hand over the other name too.
func TestMemberHardLinkedLoginIsRefused(t *testing.T) {
	t.Parallel()
	e := newPinEnv(t)
	writeHomeFiles(t, e.adaHome, ".ssh/id_ed25519")
	if err := os.MkdirAll(filepath.Join(e.adaHome, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(e.adaHome, ".ssh/id_ed25519"), filepath.Join(e.adaHome, claudeLogin)); err != nil {
		t.Fatal(err)
	}
	if got, want := subpathMounts(e.ownRun(t)), []runtime.Mount{e.pin(claudeConfig), e.pin(geminiLogin)}; !slices.Equal(got, want) {
		t.Fatalf("sharer run subpath mounts = %+v, want only %+v", got, want)
	}
}
