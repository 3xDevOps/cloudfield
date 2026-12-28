package vm

import (
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func listen(t *testing.T, path string) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
}

func TestPlanMountsRoutesEachMountAndForwardsSockets(t *testing.T) {
	dir, err := os.MkdirTemp("", "vmp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	checkout, memberHome, coord, signing := filepath.Join(dir, "checkout"), filepath.Join(dir, "home"), filepath.Join(dir, "coord"), filepath.Join(dir, "sign")
	for _, d := range []string{checkout, memberHome, coord, signing} {
		if err = os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "cloudfield-server")
	if err = os.WriteFile(bin, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(coord, "next-command"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	listen(t, filepath.Join(coord, "coord3.sock"))
	listen(t, filepath.Join(signing, "agent.sock"))

	checkouts := []runtime.Mount{{HostPath: checkout, ContainerPath: "/workspace"}}
	mounts := []runtime.Mount{
		{HostPath: memberHome, ContainerPath: "/root", Overlay: filepath.Join(dir, "overlay")},
		{HostPath: memberHome, Subpath: ".claude/.credentials.json", ContainerPath: "/root/.claude/.credentials.json", Kind: runtime.MountPinned, NoSymlinks: true},
		{HostPath: bin, ContainerPath: "/opt/cloudfield/cloudfield-server", ReadOnly: true, Kind: runtime.MountServerBinary},
		{HostPath: coord, ContainerPath: "/run/cloudfield", ReadOnly: true},
		{HostPath: signing, ContainerPath: "/run/cloudfield-signing", ReadOnly: true},
		{HostPath: filepath.Join(dir, "cache"), ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache},
		{HostPath: filepath.Join(dir, "tmp"), ContainerPath: "/tmp", Kind: runtime.MountScratch},
	}
	trusted := func(d string) bool { return d == coord || d == signing }
	p, err := planMounts(checkouts, mounts, true, dir, trusted)
	if err != nil {
		t.Fatal(err)
	}
	if want := []share{{Source: checkout}}; !slices.Equal(p.shares, want) {
		t.Errorf("virtio-fs shares = %+v", p.shares)
	}
	wantHome := []home.Share{
		{Source: memberHome, ReadOnly: true}, {Source: memberHome, Subpath: ".claude/.credentials.json", NoSymlinks: true}, {Source: coord, ReadOnly: true},
	}
	if !slices.Equal(p.home, wantHome) {
		t.Errorf("file service shares = %+v", p.home)
	}
	wantMounts := []guest.Mount{
		{Volume: guest.VolumeShare, Source: "0", Target: "/workspace"},
		{Volume: guest.VolumeHome, Source: "0", Target: "/root", Overlay: true},
		{Volume: guest.VolumeHome, Source: "1", Target: "/root/.claude/.credentials.json", Pinned: true},
		{Volume: guest.VolumeHelper, Source: ".", Target: "/opt/cloudfield/cloudfield-server", ReadOnly: true},
		{Volume: guest.VolumeHome, Source: "2", Target: "/run/cloudfield", ReadOnly: true},
		{Volume: guest.VolumeCache, Source: ".", Target: "/cloudfield-cache"},
		{Volume: guest.VolumeData, Source: "tmp", Target: "/tmp"},
		{Volume: guest.VolumeData, Source: "docker", Target: "/var/lib/docker"},
	}
	if !reflect.DeepEqual(p.mounts, wantMounts) {
		t.Errorf("mounts = %+v", p.mounts)
	}
	wantSockets := []guest.Socket{{Port: 1025, Path: "/run/cloudfield/coord3.sock"}, {Port: 1026, Path: "/run/cloudfield-signing/agent.sock"}}
	if !slices.Equal(p.sockets, wantSockets) {
		t.Errorf("sockets = %+v", p.sockets)
	}
	if cfg := p.homeConfig("1000:1001"); cfg == nil || cfg.UID != 1000 || cfg.GID != 1001 || len(cfg.Shares) != 3 {
		t.Errorf("file service config = %+v", cfg)
	}
	if err = linkSockets(dir, p.links); err != nil {
		t.Fatal(err)
	}
	vsock := filepath.Join(dir, vsockSocket)
	for port, want := range map[string]string{"1026": filepath.Join(signing, "agent.sock"), "1023": filepath.Join(dir, homeSocket)} {
		if target, linkErr := os.Readlink(vsock + "_" + port); linkErr != nil || target != want {
			t.Errorf("link for port %s = %q, %v", port, target, linkErr)
		}
	}
	if err = linkSockets(dir, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(vsock + "_1026"); !os.IsNotExist(err) {
		t.Errorf("stale link kept: %v", err)
	}
	listen(t, filepath.Join(memberHome, "agent.sock"))
	untrusted, err := planMounts(nil, mounts[:1], false, dir, trusted)
	if err != nil || len(untrusted.sockets) != 0 || len(untrusted.home) != 1 {
		t.Errorf("a socket in a directory a guest can write was forwarded: %+v, %v", untrusted, err)
	}
	if _, err := planMounts(nil, []runtime.Mount{{HostPath: filepath.Join(dir, "gone"), ContainerPath: "/x"}}, false, dir, trusted); err == nil {
		t.Error("a missing mount source was planned")
	}
}

func TestPlanMountsGivesASocketALoopbackPortAndSeedsStateMounts(t *testing.T) {
	dir, err := os.MkdirTemp("", "vmp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	broker := filepath.Join(dir, "broker")
	if err = os.Mkdir(broker, 0o755); err != nil {
		t.Fatal(err)
	}
	listen(t, filepath.Join(broker, "broker.sock"))
	mounts := []runtime.Mount{
		{HostPath: broker, ContainerPath: "/run/cloudfield-omp", ReadOnly: true, Port: 47630},
		{HostPath: filepath.Join(dir, "state"), Subpath: "0", ContainerPath: "/root/.copilot", Kind: runtime.MountState},
		{ContainerPath: "/root/.copilot/config.json", Kind: runtime.MountSeed},
	}
	p, err := planMounts(nil, mounts, false, dir, func(d string) bool { return d == broker })
	if err != nil {
		t.Fatal(err)
	}
	if want := []guest.Loopback{{Port: 47630, Path: "/run/cloudfield-omp/broker.sock"}}; !slices.Equal(p.loopbacks, want) {
		t.Errorf("loopbacks = %+v", p.loopbacks)
	}
	want := []guest.Mount{{Volume: guest.VolumeState, Source: "0", Target: "/root/.copilot", Seed: []string{"config.json"}}}
	if !reflect.DeepEqual(p.mounts, want) {
		t.Errorf("mounts = %+v", p.mounts)
	}
	if _, err = planMounts(nil, []runtime.Mount{{ContainerPath: "/root/.x/login", Kind: runtime.MountSeed}}, false, dir, nil); err == nil {
		t.Error("a seed no state mount covers was planned")
	}
}

func TestPlanMountsHandsHiddenPathsToTheFileService(t *testing.T) {
	dir := t.TempDir()
	p, err := planMounts(nil, []runtime.Mount{{HostPath: dir, ContainerPath: "/root", Hidden: ".ssh\n.config/gh/hosts.yml"}}, false, dir, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if len(p.home) != 1 || p.home[0].Hidden != ".ssh\n.config/gh/hosts.yml" || p.home[0].ReadOnly {
		t.Errorf("the file service's shares = %+v, want the home, writable, with its two hidden paths", p.home)
	}
}

func TestPlanMountsBindsAHomeAnotherMachineServesToItsSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "vmp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	streams, open := filepath.Join(dir, "1023"), filepath.Join(dir, "open")
	for _, d := range []string{streams, open} {
		if err = os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		listen(t, filepath.Join(d, "home.sock"))
	}
	socket := filepath.Join(streams, "home.sock")
	trusted := func(d string) bool { return d == streams }
	mounts := []runtime.Mount{
		{HostPath: socket, ContainerPath: "/home/agent", Kind: runtime.MountRemoteHome},
		{HostPath: socket, ContainerPath: "/home/agent/.gitconfig", ReadOnly: true, Kind: runtime.MountRemoteHome},
	}
	p, err := planMounts(nil, mounts, false, dir, trusted)
	if err != nil {
		t.Fatal(err)
	}
	want := []guest.Mount{
		{Volume: guest.VolumeHome, Source: "0", Target: "/home/agent"},
		{Volume: guest.VolumeHome, Source: "1", Target: "/home/agent/.gitconfig", ReadOnly: true},
	}
	if !reflect.DeepEqual(p.mounts, want) {
		t.Errorf("mounts = %+v, want %+v", p.mounts, want)
	}
	if link := p.links[filepath.Join(dir, vsockSocket)+"_1023"]; link != socket || len(p.links) != 1 {
		t.Errorf("links = %v; want the file service's port at %s only", p.links, socket)
	}
	if p.homeConfig("1000:1000") != nil {
		t.Error("a file service of this machine was planned for a home another machine serves")
	}
	for name, bad := range map[string][]runtime.Mount{
		"a socket anyone may replace": {{HostPath: filepath.Join(open, "home.sock"), ContainerPath: "/home/agent", Kind: runtime.MountRemoteHome}},
		"a path that is no socket":    {{HostPath: streams, ContainerPath: "/home/agent", Kind: runtime.MountRemoteHome}},
		"a socket that is gone":       {{HostPath: filepath.Join(streams, "gone.sock"), ContainerPath: "/home/agent", Kind: runtime.MountRemoteHome}},
		"a home of this machine too":  {mounts[0], {HostPath: open, ContainerPath: "/home/agent/notes"}},
	} {
		if _, err = planMounts(nil, bad, false, dir, trusted); err == nil {
			t.Errorf("%s: planned", name)
		}
	}
	second := filepath.Join(streams, "second.sock")
	listen(t, second)
	if _, err = planMounts(nil, append(mounts[:1:1], runtime.Mount{HostPath: second, ContainerPath: "/home/agent/x", Kind: runtime.MountRemoteHome}), false, dir, trusted); err == nil {
		t.Error("a home served by two file services was planned")
	}
}
