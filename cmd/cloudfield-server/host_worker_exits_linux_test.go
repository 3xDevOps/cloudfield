package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// agentGuest is the helper of a VM whose agent runs until exit is given its
// exit code.
type agentGuest struct {
	guestpb.UnimplementedGuestServer
	waited chan struct{}
	exit   chan int32
}

func (g *agentGuest) Status(ctx context.Context, req *guestpb.StatusRequest) (*guestpb.StatusReply, error) {
	if req.GetId() != guest.MainID || !req.GetWait() {
		return nil, status.Error(codes.InvalidArgument, "only a wait for the agent is expected")
	}
	select {
	case g.waited <- struct{}{}:
	default:
	}
	select {
	case code := <-g.exit:
		return &guestpb.StatusReply{Exited: true, ExitCode: code}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// vsockListener answers the CONNECT line that opens each connection to a
// VM's vsock socket. The client sends nothing more before the answer, and
// the server must write nothing before it.
type vsockListener struct{ net.Listener }

func (l vsockListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if _, err = bufio.NewReader(conn).ReadString('\n'); err == nil {
			_, err = conn.Write([]byte("OK 1\n"))
		}
		if err == nil {
			return conn, nil
		}
		_ = conn.Close()
	}
}

// bootedTeamVM puts a booted session VM of team under dir, as the engine
// keeps one, with its checkout on a disk of its own.
func bootedTeamVM(t *testing.T, dir string, team teamkey.Key) *agentGuest {
	t.Helper()
	const run = "run-1"
	root := filepath.Join(dir, "teams", team.String(), "vm")
	for _, made := range []string{filepath.Join(root, run), filepath.Join(root, ".records")} {
		if err := os.MkdirAll(made, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	record, err := json.Marshal(map[string]any{
		"key": team.String() + "-" + run, "kind": vmkind.Session, "booted": true, "boots": 1, "wake_count": 1,
		"checkout_disks": []map[string]any{{"target": "/workspace"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, ".records", run+".json"), record, 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(root, run, "vsock.sock"))
	if err != nil {
		t.Fatal(err)
	}
	g := &agentGuest{waited: make(chan struct{}, 1), exit: make(chan int32, 1)}
	s := grpc.NewServer()
	guestpb.RegisterGuestServer(s, g)
	go func() { _ = s.Serve(vsockListener{l}) }()
	t.Cleanup(s.Stop)
	return g
}

// A machine that serves many teams lists that an agent finished by itself,
// with its exit code, for that team's session alone, and records nothing
// once its jobs were stopped.
func TestAMachineOfManyTeamsRecordsAnAgentThatFinished(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\necho ActiveState=active\necho MainPID=1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	// A Unix socket's path is at most 107 bytes, which t.TempDir may pass.
	dir, err := os.MkdirTemp("", "worker")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	const teamA, teamB = teamkey.Key("taaaaaaaaaaaa"), teamkey.Key("tbbbbbbbbbbbb")
	finishes, runs := bootedTeamVM(t, dir, teamA), bootedTeamVM(t, dir, teamB)
	images := &vmimage.Store{}
	engine, err := vm.NewHost(vm.Config{
		DataDir: dir, Images: images, Monitor: []string{"monitor"}, Helper: "helper", HostCheck: func() error { return nil },
		Teams: &vm.TeamLayout{
			Root:           filepath.Join(dir, "teams"),
			Slice:          func(team teamkey.Key) string { return team.String() },
			Cgroup:         func(cgroupRoot string, team teamkey.Key) string { return filepath.Join(cgroupRoot, team.String()) },
			SameFilesystem: disk.SameFilesystem,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	state := func(team teamkey.Key) vm.VM {
		t.Helper()
		v, stateErr := engine.State(t.Context(), team.String()+"-run-1")
		if stateErr != nil {
			t.Fatal(stateErr)
		}
		return v
	}

	parts := syntheticParts()
	if parts.Own {
		t.Fatal("the machine belongs to one team")
	}
	until := func(ctx context.Context) { <-ctx.Done() }
	stop := parts.startJobs(t.Context(), engine, func(context.Context) {
		t.Error("unexpected environment copy on a shared worker")
	}, until)
	stopped := make(chan struct{})
	end := func() {
		go func() {
			stop()
			close(stopped)
		}()
		select {
		case <-stopped:
		case <-time.After(20 * time.Second):
			t.Fatal("the machine's jobs did not end")
		}
	}
	for name, g := range map[string]*agentGuest{"the agent that finishes": finishes, "the agent that runs on": runs} {
		select {
		case <-g.waited:
		case <-time.After(20 * time.Second):
			end()
			t.Fatalf("nothing on the machine waits for %s", name)
		}
	}
	finishes.exit <- 7
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		v := state(teamA)
		if v.Exited && v.ExitCode == 7 {
			break
		}
		if time.Now().After(deadline) {
			end()
			t.Fatalf("the machine lists %+v, want an exit with 7", v)
		}
	}
	if v := state(teamB); v.Exited {
		t.Errorf("another team's session was recorded as ended: %+v", v)
	}

	end()
	runs.exit <- 9
	if v := state(teamB); v.Exited {
		t.Errorf("an exit was recorded after the machine's jobs ended: %+v", v)
	}
}
