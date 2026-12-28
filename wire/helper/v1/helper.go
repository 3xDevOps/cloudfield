// Package helperv1 is version 1 of the calls a worker makes to the helper
// in a VM to run a program and read its output. helper.proto holds the
// messages; this file holds the rest of what the two agree on.
// docs/helper-calls.md describes the calls.
package helperv1

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Port is the vsock port on which the helper answers, as gRPC over HTTP/2
// with no further security: only the VM's host reaches the port.
const Port = 1024

// The gRPC methods of version 1, which keep the names they had before
// this module.
const (
	service = "cloudfield.guest.v1.Guest"

	MethodSpawn  = "/" + service + "/Spawn"
	MethodRead   = "/" + service + "/Read"
	MethodWrite  = "/" + service + "/Write"
	MethodSignal = "/" + service + "/Signal"
	MethodStatus = "/" + service + "/Status"
)

// spawnFailureType is the type a SpawnFailure travels under in a status.
const spawnFailureType = "type.googleapis.com/cloudfield.guest.v1.SpawnFailure"

// Client is what a worker calls on a VM's helper.
type Client interface {
	Spawn(ctx context.Context, req *SpawnRequest) (*SpawnReply, error)
	Read(ctx context.Context, req *ReadRequest) (*ReadReply, error)
	Write(ctx context.Context, req *WriteRequest) (*WriteReply, error)
	Signal(ctx context.Context, req *SignalRequest) (*SignalReply, error)
	Status(ctx context.Context, req *StatusRequest) (*StatusReply, error)
}

type client struct{ cc grpc.ClientConnInterface }

// NewClient is a worker's way to call the helper on cc.
func NewClient(cc grpc.ClientConnInterface) Client { return client{cc} }

func invoke[Reply any](ctx context.Context, cc grpc.ClientConnInterface, method string, req any) (*Reply, error) {
	reply := new(Reply)
	if err := cc.Invoke(ctx, method, req, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

func (c client) Spawn(ctx context.Context, req *SpawnRequest) (*SpawnReply, error) {
	return invoke[SpawnReply](ctx, c.cc, MethodSpawn, req)
}

func (c client) Read(ctx context.Context, req *ReadRequest) (*ReadReply, error) {
	return invoke[ReadReply](ctx, c.cc, MethodRead, req)
}

func (c client) Write(ctx context.Context, req *WriteRequest) (*WriteReply, error) {
	return invoke[WriteReply](ctx, c.cc, MethodWrite, req)
}

func (c client) Signal(ctx context.Context, req *SignalRequest) (*SignalReply, error) {
	return invoke[SignalReply](ctx, c.cc, MethodSignal, req)
}

func (c client) Status(ctx context.Context, req *StatusRequest) (*StatusReply, error) {
	return invoke[StatusReply](ctx, c.cc, MethodStatus, req)
}

// StartFailure returns the SpawnFailure in the error of a Spawn whose
// program could not be executed, and false for any other error.
func StartFailure(err error) (*SpawnFailure, bool) {
	st, ok := status.FromError(err)
	if !ok {
		return nil, false
	}
	for _, detail := range st.Proto().GetDetails() {
		if detail.GetTypeUrl() != spawnFailureType {
			continue
		}
		failure := &SpawnFailure{}
		if proto.Unmarshal(detail.GetValue(), failure) == nil {
			return failure, true
		}
	}
	return nil, false
}
