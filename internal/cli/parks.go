package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// ParkExport opens the stream of one parked checkout's raw image. The
// stream holds exactly the size the answer names; a read error before that
// means the server stopped, and what was read is not the image.
func (c *Conn) ParkExport(ctx context.Context, req protocol.ParkExportRequest) (io.ReadCloser, protocol.ParkExport, error) {
	var meta protocol.ParkExport
	stream, ack, err := c.openDevelopment(ctx, protocol.SubsystemParkExport, req)
	if errors.Is(err, errSubsystemRefused) {
		return nil, meta, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "this server does not park checkouts"}
	}
	if err != nil {
		return nil, meta, err
	}
	if err = json.Unmarshal(ack.Data, &meta); err != nil {
		_ = stream.Close()
		return nil, meta, &protocol.Error{Code: protocol.CodeInternal, Message: "park export response lacks its size"}
	}
	return stream, meta, nil
}
