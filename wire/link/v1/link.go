// Package linkv1 is version 1 of the link a worker keeps to its
// controller. link.proto holds the messages; this file holds the rest of
// what the two agree on. docs/worker-link.md describes the link.
package linkv1

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
)

// Version is the link version this module speaks and MinVersion the oldest
// it accepts from the other side.
const (
	Version    = 1
	MinVersion = 1
)

// Compatible reports whether a peer that speaks version can be spoken to:
// one not older than MinVersion. A newer peer speaks the version it is
// answered with.
func Compatible(version int32) bool { return version >= MinVersion }

// A worker sends a heartbeat every HeartbeatInterval and a report every
// ReportInterval. The link is up while an answer arrived within Grace.
const (
	HeartbeatInterval = 2 * time.Second
	ReportInterval    = 5 * time.Second
	Grace             = 30 * time.Second
)

// User is the SSH user name of a joined worker's connections.
const User = "host"

// The SSH channel types of the link. The worker opens ChannelControl, on
// which the controller answers the Controller calls, and then ChannelDown
// on the same connection, on which the worker answers the controller's
// calls. Each carries gRPC over HTTP/2 with no further security: the SSH
// connection is the security.
const (
	ChannelControl = "cloudfield-host-up@1"
	ChannelDown    = "cloudfield-host-down@1"
)

// The modes a controller keeps a worker in. It calls a worker, and a
// worker opens ChannelDown, in no mode before ModeNamed.
const (
	ModeJoined = "joined"
	ModeNamed  = "named"
	ModeOn     = "on"
	ModeOff    = "off"
)

// GroupRequest.action.
const (
	GroupFreeze = "freeze"
	GroupThaw   = "thaw"
	GroupState  = "state"
)

// The gRPC services and methods of version 1, which keep the names they
// had before this module.
const (
	controllerService = "cloudfield.host.v1.Primary"
	workerService     = "cloudfield.host.v1.Host"

	MethodHello     = "/" + controllerService + "/Hello"
	MethodHeartbeat = "/" + controllerService + "/Heartbeat"
	MethodReport    = "/" + controllerService + "/Report"
	MethodGroup     = "/" + workerService + "/Group"
)

// Controller is what a controller answers on ChannelControl.
type Controller interface {
	// Hello is the first call on every control connection. A controller
	// that cannot speak to the worker's version answers
	// FAILED_PRECONDITION.
	Hello(context.Context, *HelloRequest) (*HelloReply, error)
	Heartbeat(context.Context, *HeartbeatRequest) (*HeartbeatReply, error)
	Report(context.Context, *MachineReport) (*ReportReply, error)
}

// Worker is the part of what a worker answers on ChannelDown that this
// module describes.
type Worker interface {
	// Group freezes, thaws or reads the group of every VM on the worker. A
	// worker starts with the group frozen and boots no VM until its
	// controller thaws it.
	Group(context.Context, *GroupRequest) (*GroupReply, error)
}

func method[S, Req, Reply any](service, name string, call func(S, context.Context, *Req) (*Reply, error)) grpc.MethodDesc {
	return grpc.MethodDesc{
		MethodName: name,
		Handler: func(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
			req := new(Req)
			if err := dec(req); err != nil {
				return nil, err
			}
			if interceptor == nil {
				return call(srv.(S), ctx, req)
			}
			info := &grpc.UnaryServerInfo{Server: srv, FullMethod: fmt.Sprintf("/%s/%s", service, name)}
			return interceptor(ctx, req, info, func(ctx context.Context, req any) (any, error) {
				return call(srv.(S), ctx, req.(*Req))
			})
		},
	}
}

var controllerDesc = grpc.ServiceDesc{
	ServiceName: controllerService,
	HandlerType: (*Controller)(nil),
	Methods: []grpc.MethodDesc{
		method(controllerService, "Hello", Controller.Hello),
		method(controllerService, "Heartbeat", Controller.Heartbeat),
		method(controllerService, "Report", Controller.Report),
	},
	Metadata: "link/v1/link.proto",
}

var workerDesc = grpc.ServiceDesc{
	ServiceName: workerService,
	HandlerType: (*Worker)(nil),
	Methods:     []grpc.MethodDesc{method(workerService, "Group", Worker.Group)},
	Metadata:    "link/v1/link.proto",
}

// RegisterController serves c's answers on s.
func RegisterController(s grpc.ServiceRegistrar, c Controller) { s.RegisterService(&controllerDesc, c) }

// RegisterWorker serves w's answers on s.
func RegisterWorker(s grpc.ServiceRegistrar, w Worker) { s.RegisterService(&workerDesc, w) }

func invoke[Req, Reply any](ctx context.Context, cc grpc.ClientConnInterface, method string, req *Req, opts []grpc.CallOption) (*Reply, error) {
	reply := new(Reply)
	if err := cc.Invoke(ctx, method, req, reply, opts...); err != nil {
		return nil, err
	}
	return reply, nil
}

type controllerClient struct{ cc grpc.ClientConnInterface }

// NewControllerClient is a worker's way to call its controller on cc.
func NewControllerClient(cc grpc.ClientConnInterface) Controller { return controllerClient{cc} }

func (c controllerClient) Hello(ctx context.Context, req *HelloRequest) (*HelloReply, error) {
	return invoke[HelloRequest, HelloReply](ctx, c.cc, MethodHello, req, nil)
}

func (c controllerClient) Heartbeat(ctx context.Context, req *HeartbeatRequest) (*HeartbeatReply, error) {
	return invoke[HeartbeatRequest, HeartbeatReply](ctx, c.cc, MethodHeartbeat, req, nil)
}

func (c controllerClient) Report(ctx context.Context, req *MachineReport) (*ReportReply, error) {
	return invoke[MachineReport, ReportReply](ctx, c.cc, MethodReport, req, nil)
}

type workerClient struct{ cc grpc.ClientConnInterface }

// NewWorkerClient is a controller's way to call a worker on cc.
func NewWorkerClient(cc grpc.ClientConnInterface) Worker { return workerClient{cc} }

func (c workerClient) Group(ctx context.Context, req *GroupRequest) (*GroupReply, error) {
	return invoke[GroupRequest, GroupReply](ctx, c.cc, MethodGroup, req, nil)
}
