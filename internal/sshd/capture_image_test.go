package sshd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// testPNG is a w by h PNG of noise, which compresses to about 4wh bytes.
func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = byte(r.Uint32())
	}
	img.Set(0, 0, color.NRGBA{A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// paddedPNG is data, a PNG, made exactly size bytes by a private chunk
// before its IEND chunk.
func paddedPNG(t *testing.T, data []byte, size int) []byte {
	t.Helper()
	const iend = 12
	n := size - len(data) - 12
	if n < 0 {
		t.Fatalf("a %d-byte PNG is over %d bytes", len(data), size)
	}
	chunk := binary.BigEndian.AppendUint32(nil, uint32(n))
	chunk = append(chunk, "prVt"...)
	chunk = append(chunk, make([]byte, n)...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
	out := append(append(bytes.Clone(data[:len(data)-iend]), chunk...), data[len(data)-iend:]...)
	if len(out) != size {
		t.Fatalf("padded to %d bytes, want %d", len(out), size)
	}
	return out
}

// digestOf is data's SHA-256 in hex, in groups of eight digits.
func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	h := hex.EncodeToString(sum[:])
	var groups []string
	for i := 0; i < len(h); i += 8 {
		groups = append(groups, h[i:i+8])
	}
	return strings.Join(groups, " ")
}

// hookReader runs after once its reader has returned more than at bytes.
type hookReader struct {
	r     io.Reader
	at    int
	read  int
	after func()
}

func (h *hookReader) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	h.read += n
	if h.after != nil && h.read > h.at {
		h.after()
		h.after = nil
	}
	return n, err
}

// captureTestService serves one live capture, artifact, whose image is
// data, read through a hookReader with after.
type captureTestService struct {
	*developmentTestService
	artifact protocol.DevArtifact
	data     []byte
	after    func()
	reads    int
	missing  error
	// hookAt is the byte count after which after runs, 32 KiB when zero.
	hookAt int
	// atEnd, if set, answers a read past the image's end.
	atEnd func() error
}

// endReader returns r, then atEnd's error on a read past r's end.
type endReader struct {
	r     io.Reader
	atEnd func() error
}

func (e *endReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if n == 0 && errors.Is(err, io.EOF) {
		return 0, e.atEnd()
	}
	return n, err
}

func (d *captureTestService) OpenArtifact(ctx context.Context, run domain.Run, principal control.Principal, id string, authorize func(context.Context) error) (protocol.DevArtifact, io.ReadCloser, error) {
	if err := authorize(ctx); err != nil {
		return protocol.DevArtifact{}, nil, err
	}
	if d.missing != nil {
		return protocol.DevArtifact{}, nil, d.missing
	}
	d.reads++
	at := 32 << 10
	if d.hookAt != 0 {
		at = d.hookAt
	}
	var r io.Reader = &hookReader{r: bytes.NewReader(d.data), at: at, after: d.after}
	if d.atEnd != nil {
		r = &endReader{r: r, atEnd: d.atEnd}
	}
	return d.artifact, io.NopCloser(r), nil
}

func installCapture(t *testing.T, e *testEnv, data []byte, w, h int) *captureTestService {
	t.Helper()
	installDevelopmentTestService(e)
	svc := &captureTestService{developmentTestService: e.srv.cfg.Services.Development.(*developmentTestService),
		artifact: protocol.DevArtifact{ID: strings.Repeat("a", 32), RunID: string(e.run.ID), Source: "browser", ContentType: "image/png",
			Bytes: int64(len(data)), Width: w, Height: h, URL: "https://app.example/settings"},
		data: data}
	e.srv.cfg.Services.Development = svc
	return svc
}

func captureImage(t *testing.T, e *testEnv, member domain.MemberID, params protocol.CaptureImageParams) (protocol.CaptureImageResult, *protocol.Error) {
	t.Helper()
	raw, _ := json.Marshal(params)
	var out protocol.CaptureImageResult
	reply, err := e.srv.Local(member).Call(t.Context(), protocol.MethodCaptureImage, raw)
	if err != nil {
		return out, err
	}
	if jerr := json.Unmarshal(reply, &out); jerr != nil {
		t.Fatal(jerr)
	}
	return out, nil
}

// TestCaptureImageMatchesItsMetadataOrIsRefused: capture.image returns a
// capture's PNG and its sha256 only when the image has the byte count and
// the dimensions its metadata records.
func TestCaptureImageMatchesItsMetadataOrIsRefused(t *testing.T) {
	data := testPNG(t, 40, 30)
	e := newTestEnv(t, nil)
	svc := installCapture(t, e, data, 40, 30)
	params := protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: svc.artifact.ID}
	got, err := captureImage(t, e, e.member.ID, params)
	if err != nil || !bytes.Equal(got.Data, data) || got.SHA256 != digestOf(data) || got.Artifact.ID != svc.artifact.ID {
		t.Fatalf("capture.image = %d bytes, sha %q, %v; want the PNG and its sha256", len(got.Data), got.SHA256, err)
	}
	for name, change := range map[string]func(){
		"shorter than its metadata": func() { svc.artifact.Bytes = int64(len(data)) + 1 },
		"longer than its metadata":  func() { svc.artifact.Bytes = int64(len(data)) - 1 },
		"another width":             func() { svc.artifact.Width = 41 },
		"another height":            func() { svc.artifact.Height = 29 },
		"not a PNG":                 func() { svc.data = bytes.Repeat([]byte("x"), len(data)) },
		"another capture":           func() { svc.artifact.ID = strings.Repeat("b", 32) },
	} {
		t.Run(name, func(t *testing.T) {
			saved, savedData := svc.artifact, svc.data
			t.Cleanup(func() { svc.artifact, svc.data = saved, savedData })
			change()
			got, err := captureImage(t, e, e.member.ID, params)
			if err == nil || len(got.Data) != 0 {
				t.Fatalf("capture.image = %d bytes, %v; want it refused", len(got.Data), err)
			}
		})
	}
}

// TestCaptureImageStopsWhenSteerIsRevokedMidRead: a read whose authority
// ends between two chunks returns no picture: Steer on a live capture,
// View on a retained one.
func TestCaptureImageStopsWhenSteerIsRevokedMidRead(t *testing.T) {
	data := testPNG(t, 120, 120)
	if len(data) <= 32<<10 {
		t.Fatalf("a %d-byte PNG reads in one chunk", len(data))
	}
	t.Run("steer on a live capture", func(t *testing.T) {
		e := newTestEnv(t, nil)
		svc := installCapture(t, e, data, 120, 120)
		_, other := addMember(t, e, "steerer", domain.RoleCollaborator, false)
		if _, err := e.store.ShareAccount(t.Context(), e.member.ID, other.ID); err != nil {
			t.Fatal(err)
		}
		svc.after = func() {
			if _, err := e.store.RevokeAccountShare(context.Background(), e.member.ID, other.ID); err != nil {
				t.Error(err)
			}
		}
		got, err := captureImage(t, e, other.ID, protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: svc.artifact.ID})
		if err == nil || err.Code != protocol.CodeDenied || len(got.Data) != 0 || svc.reads != 1 {
			t.Fatalf("capture.image after the share ended = %d bytes, %v; want it denied", len(got.Data), err)
		}
	})
	t.Run("view on a retained capture", func(t *testing.T) {
		e := newScopedTestEnv(t, nil)
		_, viewer := addMember(t, e, "viewer", domain.RoleViewer, false)
		if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, viewer.ID, ""); err != nil {
			t.Fatal(err)
		}
		packet, svc := retainedCapture(t, e, data, 120, 120)
		svc.source = io.NopCloser(&hookReader{r: bytes.NewReader(data), at: 32 << 10, after: func() {
			if err := e.db.RevokeWorkspaceGrant(context.Background(), e.ws.ID, viewer.ID, ""); err != nil {
				t.Error(err)
			}
		}})
		got, err := captureImage(t, e, viewer.ID, protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: svc.artifact.ID, EvidencePacketID: packet})
		if err == nil || len(got.Data) != 0 {
			t.Fatalf("capture.image after the grant ended = %d bytes, %v; want it refused", len(got.Data), err)
		}
	})
}

// TestCaptureImageNeedsAuthorityAtItsEnd: a read whose authority ends
// after its last chunk, so the read past the image's end is refused,
// returns no picture.
func TestCaptureImageNeedsAuthorityAtItsEnd(t *testing.T) {
	data := testPNG(t, 8, 8)
	e := newTestEnv(t, nil)
	svc := installCapture(t, e, data, 8, 8)
	_, other := addMember(t, e, "steerer", domain.RoleCollaborator, false)
	if _, err := e.store.ShareAccount(t.Context(), e.member.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	svc.atEnd = func() error {
		if _, err := e.store.RevokeAccountShare(context.Background(), e.member.ID, other.ID); err != nil {
			t.Error(err)
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: "permission denied"}
	}
	got, err := captureImage(t, e, other.ID, protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: svc.artifact.ID})
	if err == nil || err.Code != protocol.CodeDenied || len(got.Data) != 0 {
		t.Fatalf("capture.image refused at its end = %d bytes, %v; want it denied", len(got.Data), err)
	}
}

// retainedCapture retains a capture of data in an evidence packet of e's
// run and returns the packet's id and the service that opens it.
func retainedCapture(t *testing.T, e *testEnv, data []byte, w, h int) (string, *retainedArtifactTestService) {
	t.Helper()
	packet := handlerPacket("retained-picture", e.ws.ID, e.run.ID, e.member.ID)
	packet.Captures = []protocol.DevArtifact{{ID: strings.Repeat("c", 32), RunID: string(e.run.ID), Source: "browser", ContentType: "image/png",
		Bytes: int64(len(data)), Width: w, Height: h}}
	if err := e.store.CreateEvidencePacket(t.Context(), packet); err != nil {
		t.Fatal(err)
	}
	svc := &retainedArtifactTestService{artifact: packet.Captures[0], source: io.NopCloser(bytes.NewReader(data))}
	e.srv.cfg.Services.Evidence = svc
	return packet.ID, svc
}

// TestCaptureImageReplyFitsTheBridge: a capture at the bound reaches the
// bridge's client whole through the assistant's tool socket.
func TestCaptureImageReplyFitsTheBridge(t *testing.T) {
	data := paddedPNG(t, testPNG(t, 64, 64), protocol.MaxCaptureImageBytes)
	e := newTestEnv(t, nil)
	svc := installCapture(t, e, data, 64, 64)
	var got protocol.CaptureImageResult
	err := coordtransport.Call(t.Context(), assistantSocket(t, e, e.member.ID), protocol.MethodCaptureImage,
		protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: svc.artifact.ID}, &got)
	if want := digestOf(data); err != nil || !bytes.Equal(got.Data, data) || got.SHA256 != want {
		t.Fatalf("capture.image through the bridge = %d bytes, sha256 %q, %v; want the %d-byte PNG and %q", len(got.Data), got.SHA256, err, len(data), want)
	}
}

// TestCaptureOverTheBoundIsRefusedWithItsMetadata: a capture over the
// byte or edge bound returns its metadata and a refusal, and is not read.
func TestCaptureOverTheBoundIsRefusedWithItsMetadata(t *testing.T) {
	e := newTestEnv(t, nil)
	svc := installCapture(t, e, testPNG(t, 4, 4), 4, 4)
	svc.hookAt = -1
	for name, change := range map[string]func(){
		"bytes": func() { svc.artifact.Bytes = protocol.MaxCaptureImageBytes + 1 },
		"edge":  func() { svc.artifact.Width = protocol.MaxCaptureImageEdge + 1 },
	} {
		t.Run(name, func(t *testing.T) {
			saved := svc.artifact
			t.Cleanup(func() { svc.artifact = saved })
			change()
			read := false
			svc.after = func() { read = true }
			got, err := captureImage(t, e, e.member.ID, protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: svc.artifact.ID})
			if err != nil || got.Refusal == "" || len(got.Data) != 0 || got.SHA256 != "" || got.Artifact != svc.artifact || read {
				t.Fatalf("capture.image over the bound = %+v, read %v, %v; want its metadata and a refusal", got, read, err)
			}
		})
	}
}

// TestRetainedCaptureNeedsViewLiveCaptureNeedsSteer: a viewer reads a
// retained capture and no live one; a room image is never opened.
func TestRetainedCaptureNeedsViewLiveCaptureNeedsSteer(t *testing.T) {
	data := testPNG(t, 8, 8)
	e := newTestEnv(t, nil)
	svc := installCapture(t, e, data, 8, 8)
	_, viewer := addMember(t, e, "viewer", domain.RoleViewer, false)
	if got, err := captureImage(t, e, viewer.ID, protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: svc.artifact.ID}); err == nil || err.Code != protocol.CodeDenied || len(got.Data) != 0 {
		t.Fatalf("a viewer's live capture = %d bytes, %v; want it denied", len(got.Data), err)
	}
	if svc.reads != 0 {
		t.Fatal("a denied live capture was opened")
	}
	packet, retained := retainedCapture(t, e, data, 8, 8)
	if got, err := captureImage(t, e, viewer.ID, protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: retained.artifact.ID, EvidencePacketID: packet}); err != nil || !bytes.Equal(got.Data, data) {
		t.Fatalf("a viewer's retained capture = %d bytes, %v; want the PNG", len(got.Data), err)
	}
	for _, id := range []string{"room:message-1:0", "tmp:L3RtcC9hLnBuZw", "reply:" + strings.Repeat("a", 64)} {
		chat := protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: id}
		if _, err := captureImage(t, e, e.member.ID, chat); err == nil || err.Code != protocol.CodeInvalidParams {
			t.Fatalf("chat image %s = %v; want it refused", id, err)
		}
	}
}

// TestAMissingLiveCaptureIsNotFound: a live capture whose files are gone,
// as after a release, answers not found and names no host path.
func TestAMissingLiveCaptureIsNotFound(t *testing.T) {
	e := newTestEnv(t, nil)
	svc := installCapture(t, e, testPNG(t, 4, 4), 4, 4)
	svc.missing = &fs.PathError{Op: "open", Path: "/srv/cloudfield/coord/run-1/captures/" + svc.artifact.ID + ".json", Err: fs.ErrNotExist}
	_, err := captureImage(t, e, e.member.ID, protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: svc.artifact.ID})
	if err == nil || err.Code != protocol.CodeNotFound || strings.Contains(err.Message, "/srv") {
		t.Fatalf("capture.image of a missing capture = %v; want not found with no path", err)
	}
}
