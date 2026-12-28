package hosthome

import (
	"fmt"
	"net"

	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
)

func serve(socket string, cfg home.Config, reserve home.Reserve) error {
	l, err := net.Listen("unix", socket)
	if err != nil {
		return fmt.Errorf("vm home: %w", err)
	}
	return fmt.Errorf("vm home: the file service stopped: %w", home.Serve(l, cfg, reserve, ""))
}
