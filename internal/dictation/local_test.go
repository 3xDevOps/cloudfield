package dictation

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type heldEngine struct{ release chan struct{} }

func (h heldEngine) Transcribe(ctx context.Context, _ []byte) (string, error) {
	select {
	case <-h.release:
		return "done", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (heldEngine) Warm(context.Context) error { return nil }

func (heldEngine) Close() error { return nil }

func installedDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, manifestName), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// One clip transcribes at a time; four more wait, the next is refused as
// busy, and a waiter whose request ends gives its place up.
func TestQueueAdmitsOneAndQueuesFour(t *testing.T) {
	engine := heldEngine{release: make(chan struct{})}
	b := NewLocal(installedDir(t), engine).(*local)
	svc := New(b)
	wav, err := os.ReadFile("testdata/speech.wav")
	if err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 8)
	send := func(ctx context.Context, m string) {
		go func() {
			_, terr := svc.Transcribe(ctx, domain.MemberID(m), wav, nil)
			errs <- terr
		}()
	}
	send(t.Context(), "m0")
	waitFor(t, func() bool { return len(b.slot) == 1 })
	cancelled, cancel := context.WithCancel(t.Context())
	send(cancelled, "m1")
	for i := 2; i <= 4; i++ {
		send(t.Context(), "m"+strconv.Itoa(i))
	}
	waitFor(t, func() bool { return b.queuedNow() == 4 })
	_, err = svc.Transcribe(t.Context(), "m5", wav, nil)
	if perr, ok := err.(*protocol.Error); !ok || perr.Code != protocol.CodeUnavailable || perr.Message != "dictation is busy: 4 requests queued; try again" {
		t.Fatalf("fifth waiter = %v, want busy", err)
	}
	cancel()
	if err := <-errs; err == nil {
		t.Fatal("the cancelled waiter succeeded")
	}
	waitFor(t, func() bool { return b.queuedNow() == 3 })
	send(t.Context(), "m5")
	waitFor(t, func() bool { return b.queuedNow() == 4 })
	close(engine.release)
	for range 5 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

// A waiter gives up after maxWait with the busy error, before a gateway
// would time out.
func TestQueueWaitIsBounded(t *testing.T) {
	old := maxWait
	maxWait = 50 * time.Millisecond
	defer func() { maxWait = old }()
	engine := heldEngine{release: make(chan struct{})}
	defer close(engine.release)
	b := NewLocal(installedDir(t), engine).(*local)
	svc := New(b)
	wav, err := os.ReadFile("testdata/speech.wav")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = svc.Transcribe(t.Context(), "m0", wav, nil) }()
	waitFor(t, func() bool { return len(b.slot) == 1 })
	_, err = svc.Transcribe(t.Context(), "m1", wav, nil)
	if perr, ok := err.(*protocol.Error); !ok || perr.Code != protocol.CodeUnavailable ||
		perr.Message != "dictation is busy: waited 50ms and 0 requests are still queued; try again" {
		t.Fatalf("waiter = %v, want busy after maxWait", err)
	}
	if b.queuedNow() != 0 {
		t.Fatalf("queued = %d after the waiter left", b.queuedNow())
	}
}

func (b *local) queuedNow() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.queued
}

// recordingEngine names each clip's length in its text and records the
// clips it decodes and how many it decoded at once.
type recordingEngine struct {
	mu           sync.Mutex
	warms        int
	clips        []int
	active, most int
}

func (e *recordingEngine) Transcribe(_ context.Context, pcm []byte) (string, error) {
	e.mu.Lock()
	e.clips = append(e.clips, len(pcm))
	e.active++
	e.most = max(e.most, e.active)
	e.mu.Unlock()
	time.Sleep(time.Millisecond)
	e.mu.Lock()
	e.active--
	e.mu.Unlock()
	return fmt.Sprintf("sync d %dms", len(pcm)/32), nil
}

func (e *recordingEngine) Warm(context.Context) error {
	e.mu.Lock()
	e.warms++
	e.active++
	e.most = max(e.most, e.active)
	e.mu.Unlock()
	time.Sleep(time.Millisecond)
	e.mu.Lock()
	e.active--
	e.mu.Unlock()
	return nil
}

func (e *recordingEngine) Close() error { return nil }

func (e *recordingEngine) decoded() []int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.clips)
}

// Opening warms the engine once. The tentative text is the open piece's;
// a pause moves the piece before it to the committed text, decoded once,
// and Finish decodes what is left and joins every piece, hints applied.
// The engine gets a piece under 3 s padded to 3 s.
func TestLiveCutsAtPauses(t *testing.T) {
	engine := &recordingEngine{}
	b := NewLocal(installedDir(t), engine)
	l, err := b.Open(t.Context(), "m1", []string{"syncd"})
	if err != nil {
		t.Fatal(err)
	}
	if engine.warms != 1 {
		t.Fatalf("Open warmed the engine %d times; want once", engine.warms)
	}
	text := func(wantCommitted, wantTentative string) {
		t.Helper()
		committed, tentative, terr := l.Text(t.Context())
		if terr != nil || committed != wantCommitted || tentative != wantTentative {
			t.Fatalf("Text = %q, %q, %v; want %q, %q", committed, tentative, terr, wantCommitted, wantTentative)
		}
	}
	heard := func(piece int) string { return fmt.Sprintf("syncd %dms", max(piece, padPiece)/32) }
	l.Add(tone(1))
	text("", heard(pcmBytes(1)))
	rest := slices.Concat(tone(2), silence(0.5), tone(1))
	cut := cutAt(slices.Concat(tone(1), rest))
	if cut == 0 {
		t.Fatal("the test audio has no pause")
	}
	l.Add(rest)
	piece := heard(cut)
	text(piece, heard(pcmBytes(4.5)-cut))
	l.Add(tone(1))
	text(piece, heard(pcmBytes(5.5)-cut))
	final, err := l.Finish(t.Context())
	if want := piece + " " + heard(pcmBytes(5.5)-cut); err != nil || final != want {
		t.Fatalf("Finish = %q, %v; want %q", final, err, want)
	}
	decoded := engine.decoded()
	if n := slices.Index(decoded, cut); n < 0 || slices.Contains(decoded[n+1:], cut) {
		t.Fatalf("decoded %v; want the committed piece of %d bytes decoded once", decoded, cut)
	}
	if engine.warms != 1 {
		t.Fatalf("the engine was warmed %d times; want once", engine.warms)
	}
}

// A clip is decoded in pieces under 10 s that add up to it, and their text
// is joined in order with hints applied.
func TestTranscribeDecodesAClipInPieces(t *testing.T) {
	engine := &recordingEngine{}
	clip := slices.Concat(tone(7), silence(0.5), tone(9), silence(0.7), tone(8.3))
	text, err := NewLocal(installedDir(t), engine).Transcribe(t.Context(), "m1", clip, []string{"syncd"})
	if err != nil {
		t.Fatal(err)
	}
	decoded := engine.decoded()
	total, want := 0, make([]string, len(decoded))
	for i, piece := range decoded {
		if piece >= maxPiece {
			t.Errorf("piece %d is %d bytes; want under %d", i, piece, maxPiece)
		}
		total += piece
		want[i] = fmt.Sprintf("syncd %dms", piece/32)
	}
	if len(decoded) != 3 || total != len(clip) {
		t.Fatalf("decoded %v; want 3 pieces that add up to the clip's %d bytes", decoded, len(clip))
	}
	if text != strings.Join(want, " ") {
		t.Fatalf("Transcribe = %q; want %q", text, strings.Join(want, " "))
	}
}

func TestSentenceCase(t *testing.T) {
	for _, c := range []struct{ before, piece, want string }{
		{"", "the start", "the start"},
		{" so has my stick.", "the sentence", "The sentence"},
		{" is it? ", "élan", "Élan"},
		{" rose bushes, however", "and a number", "and a number"},
		{" done!", "", ""},
	} {
		if got := sentenceCase(c.before, c.piece); got != c.want {
			t.Errorf("sentenceCase(%q, %q) = %q; want %q", c.before, c.piece, got, c.want)
		}
	}
}

// Live dictations and clips share the one decoding slot, so the engine
// never decodes two at once, and is never warmed while it decodes.
func TestLiveDecodesOneAtATime(t *testing.T) {
	engine := &recordingEngine{}
	b := NewLocal(installedDir(t), engine)
	var wg sync.WaitGroup
	for _, member := range []domain.MemberID{"m1", "m2"} {
		wg.Go(func() {
			l, err := b.Open(t.Context(), member, nil)
			if err != nil {
				t.Error(err)
				return
			}
			for range 5 {
				l.Add(tone(1))
				if _, _, terr := l.Text(t.Context()); terr != nil {
					t.Error(terr)
				}
			}
		})
	}
	wg.Go(func() {
		if _, terr := b.Transcribe(t.Context(), "m3", tone(1), nil); terr != nil {
			t.Error(terr)
		}
	})
	wg.Wait()
	if engine.most != 1 {
		t.Fatalf("the engine did %d things at once; want 1", engine.most)
	}
}
