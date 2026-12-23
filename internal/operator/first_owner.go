package operator

import (
	"encoding/json"
	"errors"
	"regexp"
	"unicode/utf8"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
)

type FirstOwnerRequest struct {
	MembershipRequest
	ServerID           string `json:"server_id"`
	StatementID        string `json:"statement_id"`
	ProvisioningSHA256 string `json:"provisioning_sha256"`
	Nonce              string `json:"nonce"`
}

var hex32Bytes = regexp.MustCompile(`^[0-9a-f]{64}$`)

func ParseFirstOwnerRequest(data []byte) (FirstOwnerRequest, error) {
	var v FirstOwnerRequest
	fields := object{
		"team": &v.Team, "provider": &v.Provider, "subject": &v.Subject,
		"server_id": &v.ServerID, "statement_id": &v.StatementID,
		"provisioning_sha256": &v.ProvisioningSHA256, "nonce": &v.Nonce,
	}
	if !utf8.Valid(data) || json.Unmarshal(data, &fields) != nil || len(fields) != 0 ||
		!edgeproto.ValidServerID(v.ServerID) || !edgeproto.ValidServerID(v.StatementID) ||
		!hex32Bytes.MatchString(v.ProvisioningSHA256) || !hex32Bytes.MatchString(v.Nonce) {
		return FirstOwnerRequest{}, errors.New("invalid first owner request")
	}
	return v, v.MembershipRequest.validate()
}
