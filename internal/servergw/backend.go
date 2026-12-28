package servergw

import (
	"context"
	"encoding/json"
	"io"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/webgate"
)

// backend is one identified member's in-process view of the server.
type backend struct {
	local     *sshd.Local
	dashboard func(context.Context) context.Context
}

func (b backend) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if b.dashboard != nil {
		ctx = b.dashboard(ctx)
	}
	return b.local.Call(ctx, method, params)
}

func (b backend) Events(ctx context.Context, req protocol.SubscribeRequest) (io.ReadCloser, error) {
	return b.local.Events(ctx, req)
}

func (b backend) Attach(ctx context.Context, req protocol.AttachRequest) (webgate.Terminal, protocol.AttachResponse, error) {
	term, ack, err := b.local.Attach(ctx, req)
	if term == nil {
		return nil, ack, err
	}
	return term, ack, err
}

func (b backend) ACP(ctx context.Context, req protocol.ACPStreamRequest) (io.ReadWriteCloser, protocol.ACPStreamResponse, error) {
	return b.local.ACP(ctx, req)
}

func (b backend) Assistant(ctx context.Context, req protocol.AssistantStreamRequest) (io.ReadCloser, protocol.ACPStreamResponse, error) {
	return b.local.Assistant(ctx, req)
}

func (b backend) Terminal(ctx context.Context, req protocol.TerminalRequest) (webgate.Terminal, protocol.TerminalResponse, error) {
	term, ack, err := b.local.Terminal(ctx, req)
	if term == nil {
		return nil, ack, err
	}
	return term, ack, err
}

func (b backend) BrowserFrames(ctx context.Context, req protocol.DevBrowserStreamRequest) (io.ReadCloser, error) {
	return b.local.BrowserFrames(ctx, req)
}

func (b backend) Artifact(ctx context.Context, req protocol.DevArtifactDownloadRequest) (io.ReadCloser, protocol.DevArtifact, error) {
	return b.local.Artifact(ctx, req)
}

func (b backend) ParkExport(ctx context.Context, req protocol.ParkExportRequest) (io.ReadCloser, protocol.ParkExport, error) {
	return b.local.ParkExport(ctx, req)
}

var (
	_ webgate.ParkBackend        = backend{}
	_ webgate.DevelopmentBackend = backend{}
	_ webgate.ACPBackend         = backend{}
	_ webgate.AssistantBackend   = backend{}
)
