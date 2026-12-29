package dictation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// maxQueued bounds the clips waiting behind the one transcribing.
const maxQueued = 4

// maxWait keeps queueing plus DictationTimeout within the 4 minutes cloudfield
// gui waits, so a waiter hears it is busy instead of timing out. A variable
// so a test can shorten it.
var maxWait = time.Minute

// local runs dictation on the engine installed in dir. It decodes one piece
// of audio at a time server-wide so dictation never takes more than one
// engine's threads from the agents. Audio lives only in memory: nothing
// here writes, logs or keeps it past its request or live dictation.
type local struct {
	dir    string
	engine Transcriber
	slot   chan struct{}

	mu      sync.Mutex
	queued  int
	members map[domain.MemberID]bool
}

// NewLocal returns the backend that runs the engine installed in dir.
func NewLocal(dir string, engine Transcriber) Backend {
	return &local{dir: dir, engine: engine, slot: make(chan struct{}, 1), members: map[domain.MemberID]bool{}}
}

func (b *local) Available() bool {
	_, err := ReadManifest(b.dir)
	return err == nil
}

func (b *local) Transcribe(ctx context.Context, member domain.MemberID, pcm []byte, hints []string) (string, error) {
	if _, err := ReadManifest(b.dir); err != nil {
		return "", unavailable(err.Error())
	}
	release, err := b.admit(ctx, member)
	if err != nil {
		return "", err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, protocol.DictationTimeout)
	defer cancel()
	return (&live{backend: b, hints: hints, pcm: pcm}).finish(ctx)
}

func (b *local) Open(ctx context.Context, _ domain.MemberID, hints []string) (Live, error) {
	if _, err := ReadManifest(b.dir); err != nil {
		return nil, unavailable(err.Error())
	}
	// Warm replaces an engine it finds dead or reinstalled, so it waits
	// until nothing decodes on the one there is.
	release, err := b.hold(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, protocol.DictationTimeout)
	defer cancel()
	if err := b.engine.Warm(ctx); err != nil {
		return nil, err
	}
	return &live{backend: b, hints: hints}, nil
}

func (b *local) Close() error { return b.engine.Close() }

// admit holds the one transcription slot for member, waiting behind at
// most maxQueued others, and refuses a member who already has a request
// in flight or waiting.
func (b *local) admit(ctx context.Context, member domain.MemberID) (func(), error) {
	b.mu.Lock()
	if b.members[member] {
		b.mu.Unlock()
		return nil, unavailable("dictation is busy: you already have a dictation transcribing or queued; wait for it to finish")
	}
	select {
	case b.slot <- struct{}{}:
	default:
		if b.queued >= maxQueued {
			n := b.queued
			b.mu.Unlock()
			return nil, unavailable(fmt.Sprintf("dictation is busy: %d requests queued; try again", n))
		}
		b.queued++
		b.members[member] = true
		b.mu.Unlock()
		wait := time.NewTimer(maxWait)
		defer wait.Stop()
		select {
		case b.slot <- struct{}{}:
		case <-ctx.Done():
			b.leave(member)
			return nil, unavailable("dictation request ended while queued: " + ctx.Err().Error())
		case <-wait.C:
			n := b.leave(member)
			return nil, unavailable(fmt.Sprintf("dictation is busy: waited %s and %d requests are still queued; try again", maxWait, n))
		}
		b.mu.Lock()
		b.queued--
	}
	b.members[member] = true
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.members, member)
		b.mu.Unlock()
		<-b.slot
	}, nil
}

// leave takes member out of the queue and returns how many still wait.
func (b *local) leave(member domain.MemberID) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.queued--
	delete(b.members, member)
	return b.queued
}

// hold takes the transcription slot for a live dictation's decode, waiting
// as long as ctx allows: a live call is short and its person is speaking.
func (b *local) hold(ctx context.Context) (func(), error) {
	select {
	case b.slot <- struct{}{}:
		return func() { <-b.slot }, nil
	case <-ctx.Done():
		return nil, unavailable("dictation request ended while queued: " + ctx.Err().Error())
	}
}

// live keeps a dictation's open piece, the audio after its last cut. A
// piece is decoded once when a pause closes it; the open piece is decoded
// again on every Text.
type live struct {
	backend *local
	hints   []string
	pcm     []byte
	text    string
}

func (l *live) Add(pcm []byte) { l.pcm = append(l.pcm, pcm...) }

func (l *live) Text(ctx context.Context) (string, string, error) {
	release, err := l.backend.hold(ctx)
	if err != nil {
		return "", "", err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, protocol.DictationTimeout)
	defer cancel()
	for at := cutAt(l.pcm); at > 0; at = cutAt(l.pcm) {
		if err = l.commit(ctx, at); err != nil {
			return "", "", err
		}
	}
	tentative, err := l.decode(ctx, l.pcm)
	if err != nil {
		return "", "", err
	}
	return ApplyHints(l.text, l.hints), ApplyHints(sentenceCase(l.text, tentative), l.hints), nil
}

func (l *live) Finish(ctx context.Context) (string, error) {
	release, err := l.backend.hold(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, protocol.DictationTimeout)
	defer cancel()
	return l.finish(ctx)
}

// finish decodes the audio not yet committed in pieces under 10 s, so the
// engine's memory does not grow with the length of a clip.
func (l *live) finish(ctx context.Context) (string, error) {
	for len(l.pcm) >= maxPiece {
		if err := l.commit(ctx, cutAt(l.pcm)); err != nil {
			return "", err
		}
	}
	if err := l.commit(ctx, len(l.pcm)); err != nil {
		return "", err
	}
	return ApplyHints(l.text, l.hints), nil
}

func (l *live) Drop() { l.pcm, l.text = nil, "" }

func (l *live) commit(ctx context.Context, at int) error {
	text, err := l.decode(ctx, l.pcm[:at])
	if err != nil {
		return err
	}
	l.text += " " + sentenceCase(l.text, text)
	l.pcm = l.pcm[at:]
	return nil
}

// sentenceCase returns piece, the text that follows before, with its first
// letter in upper case when before ends a sentence: the engine ends most
// pieces with a full stop, yet starts a piece it hears as the middle of a
// sentence in lower case.
func sentenceCase(before, piece string) string {
	if before = strings.TrimSpace(before); before == "" || !strings.ContainsAny(before[len(before)-1:], ".?!") {
		return piece
	}
	_, n := utf8.DecodeRuneInString(piece)
	return strings.ToUpper(piece[:n]) + piece[n:]
}

// decode pads a piece under 3 s with silence: alone, a pause that short
// makes the engine write a word nobody said, such as "Okay.".
func (l *live) decode(ctx context.Context, pcm []byte) (string, error) {
	if len(pcm) < minDecode {
		return "", nil
	}
	if len(pcm) < padPiece {
		pcm = slices.Concat(pcm, make([]byte, padPiece-len(pcm)))
	}
	return l.backend.engine.Transcribe(ctx, pcm)
}
