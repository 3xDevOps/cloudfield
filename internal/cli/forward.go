package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const TerminalForwardTarget = "terminal"

func RunForwardTarget(runID string) string {
	return "run:" + runID
}

// Forward opens a direct-tcpip channel to a forwarding target.
func (c *Conn) Forward(target string, port uint32) (io.ReadWriteCloser, error) {
	payload := struct {
		DestHost string
		DestPort uint32
		OrigHost string
		OrigPort uint32
	}{
		DestHost: target,
		DestPort: port,
		OrigHost: "127.0.0.1",
	}
	ch, reqs, err := c.openChannel(context.Background(), "direct-tcpip", ssh.Marshal(payload))
	if err != nil {
		var openErr *ssh.OpenChannelError
		if errors.As(err, &openErr) && openErr.Reason == ssh.Prohibited {
			var refusal protocol.Error
			if json.Unmarshal([]byte(openErr.Message), &refusal) == nil && refusal.Code == protocol.CodeUpgradeRequired {
				return nil, &refusal
			}
		}
		if errors.As(err, &openErr) && openErr.Reason == ssh.UnknownChannelType {
			return nil, errors.New("the server does not support port forwarding; " + ServerUpdateHint)
		}
		return nil, err
	}
	go ssh.DiscardRequests(reqs)
	return ch, nil
}
