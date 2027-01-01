package cli

import (
	"context"
	"errors"
	"io"

	"golang.org/x/crypto/ssh"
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
			// SSH rejections carry plain text for older clients. Confirm the
			// version floor over the control channel before offering an update.
			if info, readErr := ServerInfo(context.Background(), c); readErr == nil {
				if refusal := UpgradeRequired(info); refusal != nil {
					refusal.Message = openErr.Message
					return nil, refusal
				}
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
