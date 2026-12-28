package hostbare_test

import (
	"bytes"
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/cloudfield-ai/cloudfield/internal/hostbare"
	helperv1 "github.com/cloudfield-ai/cloudfield/wire/helper/v1"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// A write of which the helper took a part answers with how much it took,
// and does not close the input before the rest.
func TestAWriteThatTookAPartSaysHowMuch(t *testing.T) {
	var closes atomic.Int32
	name := strings.Split(helperv1.MethodWrite, "/")
	g := grpc.NewServer()
	g.RegisterService(&grpc.ServiceDesc{ServiceName: name[1], HandlerType: (*any)(nil), Methods: []grpc.MethodDesc{{
		MethodName: name[2],
		Handler: func(_ any, _ context.Context, decode func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
			req := &helperv1.WriteRequest{}
			if err := decode(req); err != nil {
				return nil, err
			}
			if req.GetClose() {
				closes.Add(1)
			}
			return &helperv1.WriteReply{Written: uint32(min(len(req.GetData()), 4096))}, nil
		},
	}}}, struct{}{})
	l := bufconn.Listen(1 << 20)
	go func() { _ = g.Serve(l) }()
	t.Cleanup(g.Stop)

	w := newWorker(t)
	w.stop()
	w.dial = func(string) (hostbare.Guest, error) {
		conn, err := grpc.NewClient("passthrough:///helper", grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return l.DialContext(ctx) }))
		if err != nil {
			return nil, err
		}
		return hostbare.NewHelper(conn), nil
	}
	w.start()
	if _, err := w.vms().Create(t.Context(), w.request(1)); err != nil {
		t.Fatal(err)
	}
	write := func(size int) uint32 {
		t.Helper()
		reply, err := workerv1.NewProcessesClient(w.conn()).Write(t.Context(), &workerv1.WriteRequest{
			VmId: "vm1", Generation: 1, ProcessId: "p1", Data: bytes.Repeat([]byte{'x'}, size), Close: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return reply.GetWritten()
	}
	if got := write(65536); got != 4096 || closes.Load() != 0 {
		t.Errorf("a write of 65536 bytes of which 4096 were taken: written = %d and the input was closed %d times, want 4096 and 0", got, closes.Load())
	}
	if got := write(1000); got != 1000 || closes.Load() != 1 {
		t.Errorf("a write of 1000 bytes that were all taken: written = %d and the input was closed %d times, want 1000 and 1", got, closes.Load())
	}
}
