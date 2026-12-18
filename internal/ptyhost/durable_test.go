package ptyhost

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestDurableOutputPrecedesLiveCursor(t *testing.T) {
	h, _ := newTestHost(t, func(c *Config) { c.DurableHistory = true })
	key := RunSession("durable")
	if err := h.StartSession(t.Context(), key, newFakeAtt()); err != nil {
		t.Fatal(err)
	}
	s := h.lookup(key)
	var want []byte
	for _, p := range [][]byte{[]byte("split-\xe7"), []byte("\x95\x8c\xff\r\n")} {
		if !s.deliver(p) {
			t.Fatal("output rejected")
		}
		want = append(want, p...)
		// Read the file independently. Host.Replay flushes the live writer.
		r, _, err := openFullCastReplay(s.tr.path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("on disk %q, want %q, err = %v", got, want, err)
		}
	}
	before := s.ring.position()
	if err := s.tr.f.Close(); err != nil {
		t.Fatal(err)
	}
	s.onTitle = func(string) { t.Error("failed write published a title") }
	if s.deliver([]byte("\x1b]0;unwritten\a")) || s.ring.position() != before {
		t.Fatal("failed write advanced live terminal")
	}
	if err := s.annotateDelivered(t.Context(), s.tr, "actor", "", "sent"); err != nil {
		t.Fatalf("already delivered input reported as failed: %v", err)
	}
}

func TestDurableRepaintFitsHistoryReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repaint.cast")
	w, err := newCastWriter(path, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.close() }()
	w.durable = true
	want := bytes.Repeat([]byte("\x1b[0m"), maxHistoryEventBytes/4)
	if err := w.commit(want, ""); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got []byte
	for line := range bytes.Lines(raw) {
		if event, ok := parseHistoryEvent(line, 0, 0, 0); ok {
			got = append(got, event.data...)
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("history read %d of %d bytes", len(got), len(want))
	}
	if err := w.lateMarker("delivered"); err != nil {
		t.Fatal(err)
	}
	_, events := parseCast(t, path)
	if last := events[len(events)-1]; last.code != "m" || last.data != "delivered" {
		t.Fatal("missing attribution before close")
	}
}
