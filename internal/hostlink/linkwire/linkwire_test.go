package linkwire

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestAHeaderTakesExactlyTheImagesOfItsStep(t *testing.T) {
	t.Parallel()
	image := ImageOf(4, sha256.Sum256([]byte("data")))
	for name, tc := range map[string]struct {
		h  Header
		ok bool
	}{
		"a stage with its state":                    {Header{Op: OpStage, State: image}, true},
		"a stage with a parked checkout":            {Header{Op: OpStage, State: image, Park: image, Pack: image}, true},
		"a stage with no state":                     {Header{Op: OpStage, Park: image, Pack: image}, false},
		"a stage with a park and no pack":           {Header{Op: OpStage, State: image, Park: image}, false},
		"a stage with a pack and no park":           {Header{Op: OpStage, State: image, Pack: image}, false},
		"a fresh checkout with its pack":            {Header{Op: OpFresh, Pack: image}, true},
		"a fresh checkout with no pack":             {Header{Op: OpFresh}, false},
		"a fresh checkout with a state":             {Header{Op: OpFresh, State: image, Pack: image}, false},
		"a discard":                                 {Header{Op: OpDiscard}, true},
		"a discard with an image":                   {Header{Op: OpDiscard, Pack: image}, false},
		"a step this end does not know":             {Header{Op: "guest"}, false},
		"a header that names no step":               {Header{}, false},
		"a stage with every image and its own dirs": {Header{Op: OpStage, Dirs: []string{"var/lib/state"}, State: image, Park: image, Pack: image}, true},
	} {
		if err := tc.h.Check(); (err == nil) != tc.ok {
			t.Errorf("%s: Check = %v", name, err)
		}
	}
}

func TestDraftHeader(t *testing.T) {
	fresh := Header{Op: OpDraft, Run: "terminal-" + strings.Repeat("a", 32), Generation: 1, Create: "editor"}
	restore := fresh
	restore.Generation = 2
	restore.State = ImageOf(64<<30, sha256.Sum256([]byte("draft")))
	for _, h := range []Header{fresh, restore} {
		var buf bytes.Buffer
		if err := WriteHeader(&buf, h); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadHeader(&buf); err != nil {
			t.Fatal(err)
		}
	}
	for _, change := range []func(*Header){
		func(h *Header) { h.Run = "assistant-" + strings.Repeat("a", 32) },
		func(h *Header) { h.Generation = 1 },
		func(h *Header) { h.State = nil },
		func(h *Header) { h.State = ImageOf(1, [32]byte{}) },
		func(h *Header) { h.Pack = h.State },
		func(h *Header) { h.Checkout = []byte{1} },
		func(h *Header) { h.Dirs = []string{"draft"} },
		func(h *Header) { h.Base = h.State },
	} {
		h := restore
		change(&h)
		if h.Check() == nil {
			t.Errorf("accepted %+v", h)
		}
	}
}

func TestEnvironmentHeader(t *testing.T) {
	image := ImageOf(4, sha256.Sum256([]byte("data")))
	h := Header{Op: OpEnvironment, Run: "run-1", Generation: 1, Create: "create-1", Checkout: []byte{1},
		Member: "member-1", Version: 1, Base: image, Program: image}
	if err := h.Check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Header){
		"missing member":   func(h *Header) { h.Member = "" },
		"path":             func(h *Header) { h.Member = "../member" },
		"missing version":  func(h *Header) { h.Version = 0 },
		"missing checkout": func(h *Header) { h.Checkout = nil },
		"missing base":     func(h *Header) { h.Base = nil },
		"missing program":  func(h *Header) { h.Program = nil },
		"extra pack":       func(h *Header) { h.Pack = image },
		"state paths":      func(h *Header) { h.Dirs = []string{"/etc"} },
		"blocks":           func(h *Header) { h.Blocks = 1 },
		"oversize base":    func(h *Header) { h.Base = &Image{Size: EnvironmentMaxImage + 1, Digest: image.Digest} },
		"empty program":    func(h *Header) { h.Program = &Image{Digest: image.Digest} },
		"zero digest":      func(h *Header) { h.Program = ImageOf(4, [32]byte{}) },
		"invalid digest":   func(h *Header) { h.Base = &Image{Size: 4, Digest: "invalid"} },
		"mixed discard":    func(h *Header) { h.Op = OpDiscard },
	} {
		bad := h
		change(&bad)
		if err := bad.Check(); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestAHeaderIsReadAsItWasWrittenAndNothingPastIt(t *testing.T) {
	t.Parallel()
	digest := sha256.Sum256([]byte("state"))
	want := Header{Op: OpStage, Run: "run-1", Generation: 4, Create: "create-9", Checkout: []byte{1, 2}, Dirs: []string{"d"}, State: ImageOf(5, digest)}
	var stream bytes.Buffer
	if err := WriteHeader(&stream, want); err != nil {
		t.Fatal(err)
	}
	stream.WriteString("state" + Commit + "\nrest")
	got, err := ReadHeader(&stream)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := got.State.Sum()
	if err != nil || sum != digest || got.Run != want.Run || got.Generation != 4 || got.Create != want.Create || !bytes.Equal(got.Checkout, want.Checkout) {
		t.Fatalf("read %+v, %v", got, err)
	}
	if body := stream.Next(5); string(body) != "state" {
		t.Fatalf("the header's reader took bytes of the image: %q is next", body)
	}
	if line, lineErr := ReadLine(&stream); lineErr != nil || line != Commit || stream.String() != "rest" {
		t.Fatalf("the line read %q, %v, and left %q", line, lineErr, stream.String())
	}
}

// framed is raw behind its length, as a header travels.
func framed(raw string) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(raw))), raw...)
}

func TestAHeaderOutOfBoundsIsRefused(t *testing.T) {
	t.Parallel()
	if err := WriteHeader(&bytes.Buffer{}, Header{Op: OpDiscard, Run: strings.Repeat("r", HeaderMax)}); err == nil {
		t.Error("a header over the bound was written")
	}
	for name, raw := range map[string][]byte{
		"no bytes":         binary.BigEndian.AppendUint32(nil, 0),
		"over the bound":   binary.BigEndian.AppendUint32(nil, HeaderMax+1),
		"an unknown field": framed(`{"op":"discard","team":"t"}`),
		"cut short":        append(binary.BigEndian.AppendUint32(nil, 40), `{"op":"discard"}`...),
	} {
		if _, err := ReadHeader(bytes.NewReader(raw)); err == nil {
			t.Errorf("%s: the header was read", name)
		}
	}
	if _, err := ReadLine(strings.NewReader(strings.Repeat("x", 65) + "\n")); err == nil {
		t.Error("a line over the bound was read")
	}
	if _, err := (&Image{Size: 0, Digest: strings.Repeat("ab", 32)}).Sum(); err == nil {
		t.Error("an image of no bytes has a digest")
	}
	if _, err := (&Image{Size: 1, Digest: "ab"}).Sum(); err == nil {
		t.Error("a short digest was taken")
	}
}

func TestAFrameIsBoundedBothWays(t *testing.T) {
	t.Parallel()
	var stream bytes.Buffer
	if err := WriteFrame(&stream, Admitted{Certificate: "certificate"}); err != nil {
		t.Fatal(err)
	}
	stream.WriteString("rest")
	var got Admitted
	if err := ReadFrame(&stream, &got); err != nil || got.Certificate != "certificate" || stream.String() != "rest" {
		t.Fatalf("read %+v, %v, left %q", got, err, stream.String())
	}
	if err := WriteFrame(&bytes.Buffer{}, Admitted{Certificate: strings.Repeat("c", ReleaseMax)}); err == nil {
		t.Error("a frame over the bound was written")
	}
	if err := ReadFrame(bytes.NewReader(binary.BigEndian.AppendUint32(nil, ReleaseMax+1)), &got); err == nil {
		t.Error("a frame over the bound was read")
	}
}

func TestAHeldTeamIsToldByItsMarkAndNotItsWords(t *testing.T) {
	t.Parallel()
	held := TeamHeld("any words")
	if !IsTeamHeld(held) || status.Code(held) != codes.FailedPrecondition {
		t.Fatalf("a held answer reads as %v", held)
	}
	// As it arrives over gRPC: rebuilt from the status it was sent as.
	if crossed := status.FromProto(status.Convert(held).Proto()).Err(); !IsTeamHeld(crossed) {
		t.Fatalf("a held answer that crossed a call reads as %v", crossed)
	}
	for name, err := range map[string]error{
		"the same code with no mark": status.Error(codes.FailedPrecondition, "any words"),
		"another code":               status.Error(codes.Unavailable, "any words"),
		"an error that is no status": errors.New("any words"),
		"no error":                   nil,
	} {
		if IsTeamHeld(err) {
			t.Errorf("%s reads as a held team", name)
		}
	}
}
