package scheduler

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/egress"
)

// The Assistant's tool sockets in its tool-socket directory: the
// conversation's and a one-off's.
const (
	AssistantToolSocket   = "assistant.sock"
	AssistantOneOffSocket = "one-off.sock"
)

// placeAssistantSockets makes every socket an Assistant container reaches
// exist in dir before the container is made: a VM forwards only the
// sockets present then. A listener bound later at one of these paths
// replaces it.
func placeAssistantSockets(dir string) error {
	for _, name := range []string{AssistantToolSocket, AssistantOneOffSocket, egress.AssistantSocket} {
		p := filepath.Join(dir, name)
		info, err := os.Lstat(p)
		switch {
		case err == nil && info.Mode().Type() == fs.ModeSocket:
			continue
		case err == nil:
			return fmt.Errorf("scheduler: %s is not a socket", p)
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("scheduler: check the assistant's socket %s: %w", name, err)
		}
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: p, Net: "unix"})
		if errors.Is(err, syscall.EADDRINUSE) {
			continue
		}
		if err != nil {
			return fmt.Errorf("scheduler: place the assistant's socket %s: %w", name, err)
		}
		ln.SetUnlinkOnClose(false)
		if err = ln.Close(); err != nil {
			return fmt.Errorf("scheduler: place the assistant's socket %s: %w", name, err)
		}
		if err = os.Chmod(p, 0o666); err != nil {
			return fmt.Errorf("scheduler: open the assistant's socket %s to the member: %w", name, err)
		}
	}
	return nil
}
