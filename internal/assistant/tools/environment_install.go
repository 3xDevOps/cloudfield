package tools

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const MethodInstall = coordtransport.MethodEnvironmentInstall

type InstallRequest struct {
	Persistent bool   `json:"persistent"`
	Draft      string `json:"draft"`
	Package    string `json:"package"`
	Version    string `json:"version"`
	Digest     string `json:"digest"`
	Generation int64  `json:"generation"`
}

type InstallProposal struct {
	InstallRequest
	Adapter string `json:"adapter"`
}

type InstallReply struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

// The member decides this proposal separately through Assistant.Confirm.
func (s *Server) install(ctx context.Context, raw json.RawMessage) (json.RawMessage, *protocol.Error) {
	var request InstallProposal
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "invalid environment install request"}
	}
	out, err := s.ProposeInstall(ctx, request)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "environment install unavailable"}
	}
	reply, _ := json.Marshal(out)
	return reply, nil
}
