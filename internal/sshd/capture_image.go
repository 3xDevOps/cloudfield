package sshd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerMethod(protocol.MethodCaptureImage, (*Server).captureImage)
}

// captureImage reads a capture's picture with the authority the artifact
// stream checks, before and after every chunk: Steer on a live capture,
// View on a retained one.
func (s *Server) captureImage(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	var params protocol.CaptureImageParams
	if err := decodeDevelopment(raw, &params); err != nil {
		return nil, err
	}
	if strings.Contains(params.ArtifactID, ":") {
		return nil, invalidParams("capture.image does not open chat images")
	}
	req := protocol.DevArtifactDownloadRequest{
		DevArtifactGetParams: protocol.DevArtifactGetParams{DevRunParams: protocol.DevRunParams{RunID: params.RunID}, ArtifactID: params.ArtifactID},
		EvidencePacketID:     params.EvidencePacketID,
	}
	artifact, source, authorize, err := s.openDevelopmentArtifact(ctx, member, req)
	var pathErr *fs.PathError
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "capture not found: " + params.ArtifactID}
	case errors.As(err, &pathErr):
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "capture could not be opened: " + pathErr.Err.Error()}
	case err != nil:
		return nil, rpcError(err)
	}
	defer func() { _ = source.Close() }()
	if err = admitDevelopmentArtifact(ctx, req, artifact, authorize); err != nil {
		return nil, rpcError(err)
	}
	if artifact.ContentType != "image/png" {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: "capture is not a PNG: " + artifact.ContentType}
	}
	if artifact.Bytes > protocol.MaxCaptureImageBytes || max(artifact.Width, artifact.Height) > protocol.MaxCaptureImageEdge {
		return protocol.CaptureImageResult{Artifact: artifact, Refusal: fmt.Sprintf("the picture is over %d bytes or %d pixels on a side",
			protocol.MaxCaptureImageBytes, protocol.MaxCaptureImageEdge)}, nil
	}
	data := make([]byte, 0, artifact.Bytes)
	if err = readDevelopmentArtifact(ctx, artifact.Bytes, source, authorize, func(b []byte) error {
		data = append(data, b...)
		return nil
	}); err != nil {
		if errors.Is(err, errArtifactShort) {
			return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: errArtifactShort.Error()}
		}
		return nil, rpcError(err)
	}
	n, err := source.Read(make([]byte, 1))
	switch {
	case n > 0:
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: "capture image is longer than its metadata"}
	case err == nil:
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "capture image did not end at its metadata's size"}
	case !errors.Is(err, io.EOF):
		return nil, rpcError(err)
	}
	if err = authorize(ctx); err != nil {
		return nil, rpcError(err)
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != artifact.Width || config.Height != artifact.Height {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: "capture image does not match its metadata"}
	}
	return protocol.CaptureImageResult{Artifact: artifact, SHA256: captureDigest(data), Data: data}, nil
}

// captureDigest is data's SHA-256 in hex, in groups of eight digits: the
// screen's text rule blanks a run of 48 hex digits or more.
func captureDigest(data []byte) string {
	sum := sha256.Sum256(data)
	h := hex.EncodeToString(sum[:])
	groups := make([]string, 0, len(h)/8)
	for i := 0; i < len(h); i += 8 {
		groups = append(groups, h[i:i+8])
	}
	return strings.Join(groups, " ")
}
