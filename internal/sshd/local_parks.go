package sshd

import (
	"context"
	"encoding/json"
	"io"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// ParkExport opens the park export stream as the member, in process.
func (l *Local) ParkExport(ctx context.Context, req protocol.ParkExportRequest) (io.ReadCloser, protocol.ParkExport, error) {
	var ack protocol.DevStreamResponse
	var meta protocol.ParkExport
	if l.s.parkControls() == nil {
		return nil, meta, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "this server does not park checkouts"}
	}
	stream, err := l.open(ctx, req, &ack, func(ctx context.Context, ch subsystemConn) { l.s.serveParkExport(ctx, l.member, ch) })
	if err != nil {
		return nil, meta, err
	}
	if !ack.OK {
		_ = stream.Close()
		return nil, meta, &protocol.Error{Code: ack.Code, Message: ack.Error}
	}
	if err = json.Unmarshal(ack.Data, &meta); err != nil {
		_ = stream.Close()
		return nil, meta, &protocol.Error{Code: protocol.CodeInternal, Message: "park export response lacks its size"}
	}
	return stream, meta, nil
}
