package teamend

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
)

// asks is a controller that sends lines and keeps what it is sent.
type asks struct {
	io.Reader
	sent bytes.Buffer
}

func (a *asks) Write(p []byte) (int, error) { return a.sent.Write(p) }
func (a *asks) Close() error                { return nil }

// Only a machine set to offer blocks names them. Every other export has the
// header and the body it always had, and so has one whose blocks are not
// asked for.
func TestBlocksAreOfferedOnlyWhereSet(t *testing.T) {
	for _, c := range []struct {
		blocks bool
		kind   fleetsession.ExportKind
		want   bool
	}{{false, fleetsession.ExportLive, false}, {false, fleetsession.ExportParked, false}, {true, fleetsession.ExportLive, true}, {true, fleetsession.ExportParked, true}} {
		peer := &asks{Reader: strings.NewReader(`{"body":true}` + "\n" + `{"ok":true}` + "\n")}
		x := &Export{Blocks: c.blocks, Budgets: linkwire.ExportBudgets{Idle: time.Minute, Answer: time.Minute}}
		if err := x.send(linkwire.NewIdle(peer, time.Minute), fleetsession.Export{Kind: c.kind, Size: 4, State: strings.NewReader("disk")}, nil); err != nil {
			t.Fatal(err)
		}
		size := binary.BigEndian.Uint32(peer.sent.Next(4))
		head := peer.sent.Next(int(size))
		var h linkwire.ExportHeader
		if err := json.Unmarshal(head, &h); err != nil {
			t.Fatal(err)
		}
		if offered := h.Blocks == artifact.BlockSize; offered != c.want || !c.want && bytes.Contains(head, []byte("blocks")) {
			t.Errorf("%+v: the header is %s", c, head)
		}
		if got := peer.sent.String(); got != "disk"+string([]byte{linkwire.ExportEnded}) {
			t.Errorf("%+v: the body is %q", c, got)
		}
		if !c.want {
			peer = &asks{Reader: strings.NewReader(`{"blocks":true}` + "\n")}
			if err := x.send(linkwire.NewIdle(peer, time.Minute), fleetsession.Export{Kind: c.kind, Size: 4, State: strings.NewReader("disk")}, nil); err == nil || errors.Is(err, io.EOF) {
				t.Errorf("%+v: blocks nobody offered were asked for: %v", c, err)
			}
		}
	}
}
