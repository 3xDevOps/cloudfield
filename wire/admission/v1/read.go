package admissionv1

import (
	"errors"
	"fmt"
)

// The paths a controller posts to on the service that reads its snapshot.
// Each request goes on a TLS 1.3 connection of its own, to the key the
// controller pinned, and shows the controller's certificate.
const (
	CurrentPath = "/v2/placement/current"
	WatchPath   = "/v2/placement/watch"
)

// MaxRequest bounds what a controller posts and MaxReply what it reads
// back.
const (
	MaxRequest = 4096
	MaxReply   = 65536
)

// ChannelLabel is the label both ends export ChannelBytes of keying
// material under, with no context, from the connection a request
// travels on. A reply carries it in lowercase hex. A request never does:
// each end takes it from its own connection.
const (
	ChannelLabel = "EXPORTER-Cloudfield-Placement-v2"
	ChannelBytes = 32
)

// The operations of a request.
const (
	OperationCurrent = "current"
	OperationWatch   = "watch"
)

// The statuses of a reply, beside StatusCurrent and StatusSuperseded.
const (
	// StatusChanged answers a read whose expected cursor is no longer the
	// committed one, and a watch once it moved. It carries no fact.
	StatusChanged = "changed"
	// StatusRecoveryUnconfirmed answers either request while the service
	// cannot confirm what is committed. It carries no fact.
	StatusRecoveryUnconfirmed = "recovery-unconfirmed"
	// StatusSample answers a watch with an empty After, and
	// StatusUnchanged one whose wait ended with the cursor where it was.
	StatusSample    = "sample"
	StatusUnchanged = "unchanged"
)

// CurrentRequest asks for the snapshot committed at ExpectedCursor, which
// a watch gave. Nonce is 16 bytes in lowercase hex, new for each request.
type CurrentRequest struct {
	Scope          Scope  `json:"scope"`
	Operation      string `json:"operation"`
	Nonce          string `json:"nonce"`
	ExpectedCursor string `json:"expected_cursor"`
}

// CurrentReply answers a CurrentRequest. With StatusCurrent and
// StatusSuperseded it carries the snapshot and the three documents the
// snapshot names by their digests, each as it was signed. Any other status
// carries none of the four.
type CurrentReply struct {
	// Request is the request as the service read it.
	Request CurrentRequest `json:"request"`
	Channel string         `json:"channel"`
	Status  string         `json:"status"`

	KeyCertificate  string `json:"key_certificate,omitempty"`
	Floor           string `json:"floor,omitempty"`
	TeamCertificate string `json:"team_certificate,omitempty"`
	Snapshot        string `json:"snapshot,omitempty"`
}

// Check refuses a reply that does not answer req on the connection whose
// exported channel is channel, or whose status and documents do not go
// together. It verifies no document.
func (r CurrentReply) Check(req CurrentRequest, channel string) error {
	whole := r.KeyCertificate != "" && r.Floor != "" && r.TeamCertificate != "" && r.Snapshot != ""
	none := r.KeyCertificate == "" && r.Floor == "" && r.TeamCertificate == "" && r.Snapshot == ""
	switch {
	case r.Request != req:
		return errors.New("controller snapshot: the reply answers another request")
	case r.Channel != channel:
		return errors.New("controller snapshot: the reply is of another connection")
	case r.Status == StatusCurrent || r.Status == StatusSuperseded:
		if !whole {
			return fmt.Errorf("controller snapshot: a %s reply carries the snapshot and its three documents", r.Status)
		}
	case r.Status == StatusChanged || r.Status == StatusRecoveryUnconfirmed:
		if !none {
			return fmt.Errorf("controller snapshot: a %s reply carries no document", r.Status)
		}
	default:
		return fmt.Errorf("controller snapshot: a read was answered with status %q", r.Status)
	}
	return nil
}

// WatchRequest asks for the committed cursor when After is empty, and
// otherwise waits, for a bounded time, for the cursor to leave After.
type WatchRequest struct {
	Scope     Scope  `json:"scope"`
	Operation string `json:"operation"`
	Nonce     string `json:"nonce"`
	After     string `json:"after"`
}

// WatchReply answers a WatchRequest. Cursor is the committed cursor, with
// every status but StatusRecoveryUnconfirmed. It is no fact of the team's
// workers: only a snapshot read at it is.
type WatchReply struct {
	Request WatchRequest `json:"request"`
	Channel string       `json:"channel"`
	Status  string       `json:"status"`
	Cursor  string       `json:"cursor,omitempty"`
}

// Check refuses a reply that does not answer req on the connection whose
// exported channel is channel, or whose status and cursor do not go with
// the request.
func (r WatchReply) Check(req WatchRequest, channel string) error {
	switch {
	case r.Request != req:
		return errors.New("controller snapshot: the reply answers another request")
	case r.Channel != channel:
		return errors.New("controller snapshot: the reply is of another connection")
	case r.Status == StatusRecoveryUnconfirmed:
		if r.Cursor != "" {
			return errors.New("controller snapshot: a recovery-unconfirmed reply carries no cursor")
		}
		return nil
	case !digest(r.Cursor):
		return errors.New("controller snapshot: the cursor is 32 bytes in lowercase hex")
	case r.Status == StatusSample && req.After == "":
	case r.Status == StatusUnchanged && req.After != "" && r.Cursor == req.After:
	case r.Status == StatusChanged && req.After != "" && r.Cursor != req.After:
	default:
		return fmt.Errorf("controller snapshot: a watch after %q was answered with status %q and cursor %q", req.After, r.Status, r.Cursor)
	}
	return nil
}
