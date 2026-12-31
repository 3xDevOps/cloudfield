package teamend

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/test/bufconn"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
)

// Each hole costs the controller time to hash but takes just one byte of
// SSH window. The next block packs to more than the entire 2 MiB window.
// Without pacing, its write times out while the controller drains the holes.
func TestSparseCheckoutExport(t *testing.T) {
	const holes = 8192
	const size = int64(holes+1) * artifact.BlockSize
	checkout, err := os.CreateTemp(t.TempDir(), "checkout")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = checkout.Close() }()
	last := make([]byte, artifact.BlockSize)
	if _, err = rand.Read(last[:3<<20]); err != nil {
		t.Fatal(err)
	}
	if _, err = checkout.WriteAt(last, holes*artifact.BlockSize); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		signer, keyErr := ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
		if keyErr != nil {
			t.Fatal(keyErr)
		}
		config := &ssh.ServerConfig{NoClientAuth: true}
		config.AddHostKey(signer)
		listener := bufconn.Listen(64 << 10)
		defer func() { _ = listener.Close() }()
		result := make(chan error, 1)
		go func() {
			c, err := listener.Accept()
			if err != nil {
				result <- err
				return
			}
			conn, chans, reqs, err := ssh.NewClientConn(c, "controller", &ssh.ClientConfig{
				User: linkwire.UserWorker, HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()),
			})
			if err != nil {
				result <- err
				return
			}
			defer func() { _ = conn.Close() }()
			go ssh.DiscardRequests(reqs)
			nc := <-chans
			if nc == nil {
				result <- io.EOF
				return
			}
			ch, requests, err := nc.Accept()
			if err != nil {
				result <- err
				return
			}
			go ssh.DiscardRequests(requests)
			idle := linkwire.NewIdle(ch, time.Minute)
			defer idle.Stop()
			x := Export{Blocks: true, Budgets: linkwire.ExportBudgets{Idle: time.Minute, Answer: 10 * time.Minute}}
			result <- x.send(idle, fleetsession.Export{
				Kind: fleetsession.ExportParked, State: bytes.NewReader([]byte("s")), Size: 1,
				Checkout: io.NewSectionReader(checkout, 0, size), CheckoutSize: size,
			}, nil)
		}()
		c, err := listener.Dial()
		if err != nil {
			t.Fatal(err)
		}
		conn, _, _, err := ssh.NewServerConn(c, config)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		ch, _, err := conn.OpenChannel("guest", nil)
		if err != nil {
			t.Fatal(err)
		}
		var n uint32
		if err = binary.Read(ch, binary.BigEndian, &n); err != nil {
			t.Fatal(err)
		}
		var h struct {
			Size         int64 `json:"size"`
			CheckoutSize int64 `json:"checkout_size"`
			Batches      bool  `json:"batches"`
		}
		if err = json.NewDecoder(io.LimitReader(ch, int64(n))).Decode(&h); err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(ch, `{"blocks":true,"batches":true}`+"\n"); err != nil {
			t.Fatal(err)
		}
		if _, err = io.ReadAll(linkwire.NewBlocks(ch, h.Size, nil, nil)); err != nil {
			t.Fatal(err)
		}

		disk := linkwire.NewBlocks(&slowCheckout{ReadWriter: ch, batches: h.Batches}, h.CheckoutSize, nil, nil)
		f, err := os.CreateTemp(t.TempDir(), "out")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		err = disk.WriteFile(f, func(uint64) error { return nil })

		if err == nil {
			err = linkwire.WriteExportLine(ch, linkwire.ExportLine{OK: true})
		}
		var ended [1]byte
		if err == nil {
			_, err = io.ReadFull(ch, ended[:])
		}
		if e := <-result; e != nil || err != nil {
			t.Fatalf("worker %v, controller %v", e, err)
		}
		got := make([]byte, len(last))
		if _, err = f.ReadAt(got, holes*artifact.BlockSize); err != nil || !bytes.Equal(got, last) || ended[0] != linkwire.ExportEnded {
			t.Fatalf("checkout end %#x, last block equal %t: %v", ended[0], bytes.Equal(got, last), err)
		}
	})
}

// Speak the controller's side of the wire to workers with or without
// batching. A one-byte read starts a block on this disk.
type slowCheckout struct {
	io.ReadWriter
	batches bool
	block   int
}

func (s *slowCheckout) Read(p []byte) (int, error) {
	if len(p) == 1 {
		time.Sleep(10 * time.Millisecond)
		if s.batches && s.block > 0 && s.block%256 == 0 {
			if _, err := s.Write([]byte{0x05}); err != nil {
				return 0, err
			}
		}
		s.block++
	}
	return s.ReadWriter.Read(p)
}
