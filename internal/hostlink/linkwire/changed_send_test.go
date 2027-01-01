package linkwire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

func TestSendChanged(t *testing.T) {
	const full = artifact.BlockSize
	data := make([]byte, full+3)
	data[0] = 1
	copy(data[full:], "old")
	size := int64(len(data))
	dir := t.TempDir()
	c := Copies{Team: "team", Epoch: 3, Config: &CopyConfig{
		Timeout: 10 * time.Second,
		Cache: func(context.Context, string) (string, [32]byte, error) {
			return dir, [32]byte{1}, nil
		},
	}}
	ask := ExportAsk{Export: 1, Run: "run-1", Create: "create-1", Generation: 5, Epoch: 3, Kind: 2}
	h := ExportHeader{Kind: ask.Kind, Instance: "vm-1", Size: size, Copy: true,
		Inventory: workerrelease.Inventory{Worker: "worker", Booted: true, Wake: 4, Disk: sha256.Sum256(data)}}
	ids := []artifact.Digest{sha256.Sum256(data[:full]), sha256.Sum256(data[full:])}
	pin := func(h ExportHeader) CopyPin {
		t.Helper()
		p, err := c.FrozenPin(ask, h, artifact.Digest{1}, artifact.BlocksDigest(size, ids))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	base := BlockBase{Pin: pin(h), Blocks: slices.Clone(ids)}
	copy(data[full:], "new")
	ids[1] = sha256.Sum256(data[full:])
	h.Inventory.Disk = sha256.Sum256(data)
	current := pin(h)
	dirty := []bool{false, true}

	run := func(t *testing.T, header ExportHeader, image []byte, cut, ok bool, reads ...int64) SendCounts {
		t.Helper()
		a, b := net.Pipe()
		defer func() { _ = a.Close(); _ = b.Close() }()
		var wire, writes int64
		sender, receiver := c, c
		sender.Open = func(context.Context) (CopyStream, error) {
			return fixtureStream(copyPipe{a, func(p []byte) []byte {
				if cut && bytes.Equal(p, []byte{blockSent, 'n', 'e', 'w'}) {
					p = p[:2]
				}
				wire += int64(len(p))
				writes++
				return p
			}}, true), nil
		}
		receiver.Open = func(context.Context) (CopyStream, error) { return fixtureStream(b, false), nil }
		src := &changeSource{ReaderAt: bytes.NewReader(image)}
		auth := pin(header)
		var counts SendCounts
		done := make(chan error, 1)
		go func() {
			var err error
			counts, err = sender.SendChanged(t.Context(), ask, header, io.NewSectionReader(src, 0, size), auth, base, dirty)
			done <- err
		}()
		body, err := receiver.Receive(t.Context(), header.ExportImage(ask, false))
		if sent := <-done; (sent == nil) != ok || (err == nil) != ok || (body != nil) != ok {
			t.Fatalf("send %v, receive %v", sent, err)
		}
		if ok {
			got, readErr := io.ReadAll(body)
			if readErr != nil || !bytes.Equal(got, data) {
				t.Fatalf("read back %d bytes: %v", len(got), readErr)
			}
		}
		want := SendCounts{
			ChangeCounts:  ChangeCounts{SourceBytes: src.bytes, ChangedBytes: 3, ReusedBytes: full},
			TransferReads: int64(len(reads) - 1), TransferBytes: src.bytes - 3, WireBytes: wire, WireWrites: writes,
		}
		if counts != want || !slices.Equal(src.reads, reads) || wire == 0 {
			t.Fatalf("counts %+v, reads %v, want %+v, %v", counts, src.reads, want, reads)
		}
		return counts
	}
	t.Run("interrupted copy and warm retries", func(t *testing.T) {
		run(t, h, data, true, false, full, 0, full)
		run(t, h, data, false, true, full, full)
		run(t, h, data, false, true, full)
		wrong := h
		wrong.Inventory.Disk[0]++
		run(t, wrong, data, false, false, full)
	})
	dir = t.TempDir()
	t.Run("stale skipped block", func(t *testing.T) {
		stale := bytes.Clone(data)
		stale[0]++
		if got := run(t, h, stale, false, false, full, 0); got.WireWrites != 2 {
			t.Fatalf("expected only block list and offer, got %+v", got)
		}
	})
	t.Run("cold", func(t *testing.T) { run(t, h, data, false, true, full, 0, full) })

	for _, name := range []string{"team", "worker", "operation", "generation", "create", "epoch", "base", "live", "missing hints", "missed change", "short read"} {
		t.Run(name, func(t *testing.T) {
			sender, request, header, prior, hints := c, ask, h, base, dirty
			image := data
			var want SendCounts
			a, b := net.Pipe()
			defer func() { _ = a.Close() }()
			_ = b.Close()
			s := fixtureStream(a, true)
			sender.Open = func(context.Context) (CopyStream, error) { return s, nil }
			switch name {
			case "team":
				sender.Team += "2"
			case "worker":
				s.Worker[0]++
			case "operation":
				header.Inventory.Wake++
			case "generation":
				request.Generation++
			case "create":
				request.Create += "2"
			case "epoch":
				sender.Epoch++
				request.Epoch++
			case "base":
				prior.Pin.Scope[0]++
			case "live":
				request.Kind, header.Kind = 1, 1
			case "missing hints":
				hints = nil
			case "missed change":
				hints = []bool{false, false}
			case "short read":
				image = data[:full+1]
				want.SourceBytes = 1
			}
			src := &changeSource{ReaderAt: bytes.NewReader(image)}
			got, err := sender.SendChanged(t.Context(), request, header, io.NewSectionReader(src, 0, size), current, prior, hints)
			if err == nil || got != want || src.bytes != want.SourceBytes {
				t.Fatalf("counts %+v, reads %v: %v", got, src.reads, err)
			}
		})
	}
}
