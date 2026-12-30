package hostvm

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/draftinstall"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func TestWorkerSandboxAdmissionAndMounts(t *testing.T) {
	const terminal = "terminal-0123456789abcdef0123456789abcdef"
	const assistant = "assistant-0123456789abcdef0123456789abcdef"
	f := newDisksFixture(t)
	streams, disks := &fakeStreams{}, &fakeDisks{}
	f.teams.BindDisks(disks)
	f.teams.BindStreams(streams)
	command, err := draftinstall.Command("example", "1", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	job := &hostpb.HostSpec{Image: "standard", User: "1000:1000", WorkingDir: "/draft", StateDisk: true, Command: command}
	agent := &hostpb.HostSpec{Image: job.Image, User: job.User, WorkingDir: "/assistant", Env: []string{"HOME=/home/cloudfield"},
		Command: []string{"/opt/cloudfield/cloudfield-server", "egress-forward", "--listen", "127.0.0.1:3128", "--socket", "/run/cloudfield-assistant/egress.sock"},
		Home:    []*hostpb.HomeShare{{Target: "/home/cloudfield"}, {Target: "/assistant", ReadOnly: true}, {Target: "/opt/cloudfield-assistant", ReadOnly: true}, {Target: "/etc/claude-code", ReadOnly: true}, {Target: "/etc/codex", ReadOnly: true}},
		Sockets: []*hostpb.GuestSocket{{Port: 1025, Path: "/run/cloudfield-assistant/assistant.sock"}, {Port: 1026, Path: "/run/cloudfield-assistant/egress.sock"}, {Port: 1027, Path: "/run/cloudfield-assistant/one-off.sock"}},
	}
	if f.teams.Takes(terminal, 1, job) == nil || f.teams.Takes(assistant, 1, agent) == nil {
		t.Fatal("a disabled worker accepted a sandbox")
	}
	dir := f.own(disksTeam, "disks", "state", terminal, "1")
	var asked []Binding
	if err := f.teams.BindWorkerSandboxes(job.Image, func(_ context.Context, b Binding) (string, error) {
		asked = append(asked, b)
		return dir, nil
	}); err != nil {
		t.Fatal(err)
	}
	if f.teams.Takes(terminal, 2, job) != nil || f.teams.Takes(assistant, 2, agent) == nil || f.teams.Takes(terminal, 1, agent) == nil || f.teams.Takes(assistant, 1, job) == nil {
		t.Fatal("incorrect sandbox kind or generation")
	}
	for _, tc := range []struct {
		name   string
		spec   *hostpb.HostSpec
		mutate func(*hostpb.HostSpec)
	}{
		{terminal, job, func(h *hostpb.HostSpec) { h.StateDisk = false }},
		{terminal, job, func(h *hostpb.HostSpec) { h.Command = []string{"/bin/sh", "-c", "true"} }},
		{terminal, job, func(h *hostpb.HostSpec) { h.Env = []string{"HOME=/draft"} }},
		{terminal, job, func(h *hostpb.HostSpec) { h.Tty = true }},
		{terminal, job, func(h *hostpb.HostSpec) { h.User = "00:1000" }},
		{terminal, job, func(h *hostpb.HostSpec) { h.WorkingDir = "/tmp" }},
		{terminal, job, func(h *hostpb.HostSpec) { h.Home = agent.Home }},
		{terminal, job, func(h *hostpb.HostSpec) { h.Sockets = agent.Sockets }},
		{terminal, job, func(h *hostpb.HostSpec) { h.Checkouts = diskSpec("run-1").Checkouts }},
		{terminal, job, func(h *hostpb.HostSpec) { h.Env = []string{"CLOUDFIELD_RUN_ID=run-1"} }},
		{terminal, job, func(h *hostpb.HostSpec) { h.Image = "other" }},
		{terminal, job, func(h *hostpb.HostSpec) { h.Sudo = true }},
		{assistant, agent, func(h *hostpb.HostSpec) { h.Command = job.Command }},
		{assistant, agent, func(h *hostpb.HostSpec) { h.User = "1001:1001" }},
		{assistant, agent, func(h *hostpb.HostSpec) { h.StateDisk = true }},
		{assistant, agent, func(h *hostpb.HostSpec) { h.Home[1].ReadOnly = false }},
		{assistant, agent, func(h *hostpb.HostSpec) { h.Home[2].Target = "/workspace" }},
		{assistant, agent, func(h *hostpb.HostSpec) { h.Home[0].Overlay = true }},
		{assistant, agent, func(h *hostpb.HostSpec) { h.Sockets[1].Loopback = true }},
		{assistant, agent, func(h *hostpb.HostSpec) { h.Sockets[2].Path = h.Sockets[1].Path }},
		{assistant, agent, func(h *hostpb.HostSpec) { h.Sockets[2].Port = h.Sockets[1].Port }},
		{assistant, agent, func(h *hostpb.HostSpec) { h.Egress = true }},
	} {
		bad := proto.CloneOf(tc.spec)
		tc.mutate(bad)
		if f.teams.Takes(tc.name, 1, bad) == nil {
			t.Errorf("accepted changed %s spec %v", tc.name, bad)
		}
	}
	ctx := Stated(t.Context(), "create-1")
	if reply := f.create(ctx, terminal, job); reply.GetStatus() != hostcall.StatusDone {
		t.Fatal(reply)
	}
	want := []runtime.Mount{{HostPath: dir, ContainerPath: "/draft", Subpath: "0", Kind: runtime.MountState}}
	if len(asked) != 1 || asked[0] != (Binding{Team: disksTeam, Run: terminal, Generation: 1, Create: "create-1"}) || len(disks.asked) != 0 || len(streams.bindings) != 0 {
		t.Fatal("terminal did not resolve exactly its draft")
	}
	if made := f.engine.specs[0]; !made.Offline || made.WorktreeHostPath != "" || !slices.Equal(made.Mounts, want) {
		t.Fatal("terminal escaped its draft")
	}
	if reply := f.create(ctx, assistant, agent); reply.GetStatus() != hostcall.StatusDone {
		t.Fatal(reply)
	}
	if len(asked) != 1 || len(streams.bindings) != 1 || streams.bindings[0].Run != assistant || len(streams.sockets[0]) != 4 {
		t.Fatal("assistant did not receive exactly its streams")
	}
	made := f.engine.specs[1]
	if !made.Offline || len(made.Mounts) != 10 || made.Mounts[3].Kind != runtime.MountRemoteHome || made.Mounts[3].ReadOnly || made.Mounts[8].Kind != runtime.MountServerBinary {
		t.Fatal("invalid assistant mount set")
	}
	if made.Mounts[3].HostPath != filepath.Join(f.dir, "teams", disksTeam.String(), "streams", StreamDir(assistant), "1", "1023", "home.sock") {
		t.Fatal("home socket outside the assistant's private directory")
	}
}
