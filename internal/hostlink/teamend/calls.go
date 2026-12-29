//go:build linux

// Package teamend is a fleet worker's end of the link one team's
// controller reaches it on: it hands each call and each stream of one
// connection to the session path, under the link the worker's checks
// opened for that connection and under no other.
package teamend

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// calls is the Host service of one connection. The link is the
// connection's, whatever a call carries.
type calls struct {
	hostpb.UnimplementedHostServer
	residents *fleetsession.Residents
	link      *workercheck.Link
}

// Calls is the Host service for the one connection that link was opened
// on: hostlink.ServeOptions.Calls of that connection alone. A call with a
// create statement is a create under the team's serve order, one marked
// as a first boot is that, and any other is a call on a VM the
// controller has here.
func Calls(residents *fleetsession.Residents, link *workercheck.Link) hostpb.HostServer {
	return &calls{residents: residents, link: link}
}

func (c *calls) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	ctx = fleetsession.WithLink(ctx, c.link)
	md, _ := metadata.FromIncomingContext(ctx)
	statement, first := md.Get(linkwire.StatementKey), md.Get(linkwire.FirstBootKey)
	switch {
	case len(statement) == 0 && len(first) == 0:
		return c.residents.Call(ctx, req)
	case len(statement) == 1 && len(first) == 0:
		return c.residents.Create(ctx, statement[0], req)
	case len(statement) == 0 && len(first) == 1 && first[0] == "1":
		return c.residents.FirstBoot(ctx, req)
	}
	return nil, status.Error(codes.InvalidArgument, "a call is a create with one statement, a first boot, or neither")
}

func (c *calls) Egress(ctx context.Context, req *hostpb.EgressRequest) (*hostpb.EgressReply, error) {
	return c.residents.Egress(fleetsession.WithLink(ctx, c.link), req)
}

func (c *calls) List(ctx context.Context, req *hostpb.ListRequest) (*hostpb.ListReply, error) {
	return c.residents.List(fleetsession.WithLink(ctx, c.link), req)
}

func (c *calls) Group(ctx context.Context, req *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	return c.residents.Group(fleetsession.WithLink(ctx, c.link), req)
}
