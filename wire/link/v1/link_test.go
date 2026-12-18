package linkv1

import (
	"context"
	"encoding/hex"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

// The bytes of each message, as a version 1 peer written before this
// module sends and reads them.
func TestVectors(t *testing.T) {
	for _, v := range []struct {
		message proto.Message
		hex     string
	}{
		{&HelloRequest{Protocol: 1, MinProtocol: 1, Release: "1.2.3", Hostname: "w1", BootId: "b"}, "080110011a05312e322e33220277312a0162"},
		{&HelloReply{HostId: "host1", ServerId: "srv1", Protocol: 1, MinProtocol: 1, Release: "1.2.3", Mode: ModeOn, GraceSeconds: 30}, "0a05686f737431120473727631180120012a05312e322e3332026f6e381e"},
		{&HeartbeatRequest{Seq: 7, LastRttMicros: 1500}, "080710dc0b"},
		{&HeartbeatReply{Seq: 7, Mode: ModeOff}, "080712036f6666"},
		{&MachineReport{MemTotalBytes: 1 << 30, CpuCount: 4, VmsAwake: 2, Kvm: true, Staged: []string{"image:a"}, FenceUnconfirmed: "x"}, "0880808080044804580278018a0107696d6167653a6192010178"},
		{&ReportReply{}, ""},
		{&GroupRequest{Action: GroupThaw, Reason: "linked"}, "0a047468617712066c696e6b6564"},
		{&GroupReply{Frozen: true, Fenced: true, Error: "e"}, "080110011a0165"},
	} {
		name := v.message.ProtoReflect().Descriptor().Name()
		got, err := proto.MarshalOptions{Deterministic: true}.Marshal(v.message)
		if err != nil {
			t.Fatal(err)
		}
		want, err := hex.DecodeString(v.hex)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(got) != string(want) {
			t.Errorf("%s encodes to\n%x\nand the vector says\n%x", name, got, want)
			continue
		}
		back := v.message.ProtoReflect().New().Interface()
		if err = proto.Unmarshal(want, back); err != nil || !proto.Equal(back, v.message) {
			t.Errorf("%s: its bytes read back as %v, %v", name, back, err)
		}
	}
}

type peer struct{}

func (peer) Hello(_ context.Context, r *HelloRequest) (*HelloReply, error) {
	if !Compatible(r.GetProtocol()) {
		return nil, status.Error(codes.FailedPrecondition, "too old")
	}
	return &HelloReply{HostId: "host1", Protocol: Version, MinProtocol: MinVersion, Mode: ModeOn}, nil
}

func (peer) Heartbeat(_ context.Context, r *HeartbeatRequest) (*HeartbeatReply, error) {
	return &HeartbeatReply{Seq: r.GetSeq(), Mode: ModeOn}, nil
}

func (peer) Report(context.Context, *MachineReport) (*ReportReply, error) { return &ReportReply{}, nil }

func (peer) Group(_ context.Context, r *GroupRequest) (*GroupReply, error) {
	return &GroupReply{Frozen: r.GetAction() == GroupFreeze}, nil
}

// Both ends of the link, made from this module alone, reach each other
// under the method names of version 1.
func TestCallsUseTheMethodNamesOfVersion1(t *testing.T) {
	var called []string
	s := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		called = append(called, info.FullMethod)
		return handler(ctx, req)
	}))
	RegisterController(s, peer{})
	RegisterWorker(s, peer{})
	l := bufconn.Listen(1 << 16)
	go func() { _ = s.Serve(l) }()
	t.Cleanup(s.Stop)
	cc, err := grpc.NewClient("passthrough:///link", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return l.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	ctx := t.Context()
	controller, worker := NewControllerClient(cc), NewWorkerClient(cc)
	if reply, err := controller.Hello(ctx, &HelloRequest{Protocol: Version, MinProtocol: MinVersion}); err != nil || reply.GetHostId() != "host1" {
		t.Fatalf("Hello = %v, %v", reply, err)
	}
	if _, err = controller.Hello(ctx, &HelloRequest{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("Hello from version 0 = %v", err)
	}
	if reply, err := controller.Heartbeat(ctx, &HeartbeatRequest{Seq: 3}); err != nil || reply.GetSeq() != 3 {
		t.Fatalf("Heartbeat = %v, %v", reply, err)
	}
	if _, err = controller.Report(ctx, &MachineReport{CpuCount: 2}); err != nil {
		t.Fatal(err)
	}
	if reply, err := worker.Group(ctx, &GroupRequest{Action: GroupFreeze}); err != nil || !reply.GetFrozen() {
		t.Fatalf("Group = %v, %v", reply, err)
	}
	want := []string{
		"/cloudfield.host.v1.Primary/Hello", "/cloudfield.host.v1.Primary/Hello", "/cloudfield.host.v1.Primary/Heartbeat",
		"/cloudfield.host.v1.Primary/Report", "/cloudfield.host.v1.Host/Group",
	}
	if len(called) != len(want) {
		t.Fatalf("the calls were %q", called)
	}
	for i := range want {
		if called[i] != want[i] {
			t.Errorf("call %d was %s, want %s", i, called[i], want[i])
		}
	}
}
