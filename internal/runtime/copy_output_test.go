package runtime

import (
	"bufio"
	"io"
	"testing"

	"github.com/moby/moby/client"
)

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { panic("output not handled") }

func TestAnAttachmentWhoseOutputFailsEndsWithTheFailure(t *testing.T) {
	for _, tty := range []bool{true, false} {
		resp := client.HijackedResponse{Reader: bufio.NewReader(failingReader{})}
		att := newDockerAttachment(nil, "container", tty, resp)
		for name, stream := range map[string]io.Reader{"stdout": att.Stdout(), "stderr": att.Stderr()} {
			if _, err := io.ReadAll(stream); err == nil || err.Error() != "output not handled" {
				t.Errorf("tty %t: %s ended with %v, want the failure", tty, name, err)
			}
		}
	}
}
