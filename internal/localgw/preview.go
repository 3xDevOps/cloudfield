package localgw

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type previewBackend interface {
	// Canceling ctx closes the stream, including a blocked read.
	Preview(context.Context, protocol.DevRunParams) (io.ReadWriteCloser, protocol.DevStreamResponse, error)
}

func (g *Gateway) handlePreview(backend previewBackend) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, ok := g.core.Accept(w, r)
		if !ok {
			return
		}
		defer s.Close()
		refuse := func(perr *protocol.Error) {
			_ = s.WriteJSON(protocol.DevStreamResponse{Code: perr.Code, Error: perr.Message, Data: perr.Data})
			_ = s.Conn.Close(websocket.StatusPolicyViolation, "preview refused")
		}
		headerCtx, done := context.WithTimeout(s.Ctx, 10*time.Second)
		typ, header, err := s.Conn.Read(headerCtx)
		done()
		if err != nil {
			return
		}
		var req protocol.DevRunParams
		if typ != websocket.MessageText || json.Unmarshal(header, &req) != nil || req.RunID == "" {
			refuse(&protocol.Error{Code: protocol.CodeInvalidParams, Message: "preview requires a session ID"})
			return
		}
		// Read even during the dial: a closed tab must cancel the pending
		// SSH handshake, and an idle tab must still answer keepalive pings.
		ctx, cancel := context.WithCancel(s.Ctx)
		defer cancel()
		s.Conn.SetReadLimit(protocol.MaxDevPreviewBytes)
		ready := make(chan io.Writer, 1)
		go func() {
			defer cancel()
			previewReplies(ctx, s.Conn, ready)
		}()
		stream, ack, err := backend.Preview(ctx, req)
		if err != nil {
			var perr *protocol.Error
			if !errors.As(err, &perr) {
				perr = &protocol.Error{Code: protocol.CodeUnavailable, Message: err.Error()}
			}
			refuse(perr)
			return
		}
		defer func() { _ = stream.Close() }()
		if err := s.WriteJSON(ack); err != nil {
			return
		}
		ready <- stream
		commands := bufio.NewScanner(stream)
		commands.Buffer(nil, protocol.MaxDevPreviewBytes+1)
		for commands.Scan() {
			writeCtx, done := context.WithTimeout(ctx, 10*time.Second)
			err := s.Conn.Write(writeCtx, websocket.MessageText, commands.Bytes())
			done()
			if err != nil {
				return
			}
		}
	}
}

func previewReplies(ctx context.Context, conn *websocket.Conn, ready <-chan io.Writer) {
	var dst io.Writer
	for {
		typ, msg, err := conn.Read(ctx)
		if err != nil || typ != websocket.MessageText {
			return
		}
		// Each reply is exactly one SSH record. A second line must not be
		// interpreted as a response to another command.
		msg = bytes.TrimSpace(msg)
		if bytes.IndexByte(msg, '\n') >= 0 || !json.Valid(msg) {
			return
		}
		if dst == nil {
			select {
			case <-ctx.Done():
				return
			case dst = <-ready:
			}
		}
		if _, err := dst.Write(append(msg, '\n')); err != nil {
			return
		}
	}
}
