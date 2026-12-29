package hoststage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

type fakeImages struct {
	imported map[string]string
}

func (f *fakeImages) ImportImage(_ context.Context, ref, id string, r io.Reader) (vmimage.Base, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return vmimage.Base{}, err
	}
	if ref == "cloudfield/long:1" {
		return vmimage.Base{}, errors.New(strings.Repeat("\"", 3*maxError))
	}
	if string(data) != "saved "+ref {
		return vmimage.Base{}, errors.New("vmimage: image " + ref + " has config digest sha256:other")
	}
	f.imported[id] = ref
	return vmimage.Base{ID: id}, nil
}

func (f *fakeImages) Images() ([]string, error) {
	var ids []string
	for id := range f.imported {
		ids = append(ids, id)
	}
	return ids, nil
}

func digest(data string) string {
	sum := sha256.Sum256([]byte(data))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// serve runs a Stager behind one end of a pipe and returns the other end
// and Serve's result.
func serve(t *testing.T) (*Stager, net.Conn, <-chan error) {
	t.Helper()
	s := &Stager{Dir: t.TempDir(), Images: &fakeImages{imported: map[string]string{}}, MinFree: 1}
	primary, host := net.Pipe()
	t.Cleanup(func() { _ = primary.Close() })
	served := make(chan error, 1)
	go func() {
		served <- Serve(host, s.Receive(t.Context()))
		_ = host.Close()
	}()
	return s, primary, served
}

const commit = "0123456789abcdef0123456789abcdef01234567"

func TestTransfersAreKeptOnlyWhenTheirDigestMatches(t *testing.T) {
	s, ch, served := serve(t)
	program, pack := "program disk", "pack of the base"
	imageDigest := "sha256:" + strings.Repeat("a", 64)
	if err := Send(ch, Header{Kind: KindProgram, Digest: digest(program), Size: int64(len(program))}, strings.NewReader(program)); err != nil {
		t.Fatal(err)
	}
	err := Send(ch, Header{Kind: KindPack, Digest: digest("another pack"), Size: int64(len(pack)), Commit: commit}, strings.NewReader(pack))
	if want := "hoststage: the host refused pack:" + commit + ": receive pack:" + commit + ": its bytes have digest " + digest(pack); err == nil || err.Error() != want {
		t.Fatalf("a pack with the wrong digest = %v, want %q", err, want)
	}
	if err = Send(ch, Header{Kind: KindPack, Digest: digest(pack), Size: int64(len(pack)), Commit: commit}, strings.NewReader(pack)); err != nil {
		t.Fatalf("a pack after a refused one = %v", err)
	}
	err = Send(ch, Header{Kind: KindImage, Digest: imageDigest, Size: 5, Ref: "cloudfield/env-a:1"}, strings.NewReader("wrong"))
	if err == nil || !strings.Contains(err.Error(), "the host refused image:"+imageDigest+": vmimage: image cloudfield/env-a:1 has config digest") {
		t.Fatalf("an image with another config digest = %v", err)
	}
	saved := "saved cloudfield/env-a:1"
	if err = Send(ch, Header{Kind: KindImage, Digest: imageDigest, Size: int64(len(saved)), Ref: "cloudfield/env-a:1"}, strings.NewReader(saved)); err != nil {
		t.Fatal(err)
	}
	if err = Send(ch, Header{Kind: KindProgram, Digest: digest(program), Size: int64(len(program))}, strings.NewReader(program)); err != nil {
		t.Fatalf("a program the host holds already = %v", err)
	}
	if err = Send(ch, Header{Kind: KindProgram, Digest: digest("new program"), Size: 100}, strings.NewReader("new program")); err == nil || !strings.Contains(err.Error(), "the body ended after 11 of 100 bytes") {
		t.Fatalf("a body shorter than its size = %v", err)
	}

	for path, want := range map[string]string{s.ProgramPath(digest(program)): program, s.PackPath(commit): pack} {
		if got, readErr := os.ReadFile(path); readErr != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", path, got, readErr, want)
		}
	}
	staged, err := s.Staged()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"image:" + imageDigest, "program:" + digest(program), "pack:" + commit}
	if !slices.Equal(staged, want) {
		t.Errorf("Staged() = %q, want %q", staged, want)
	}
	_ = ch.Close()
	if err = <-served; err == nil || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("Serve after a body cut short = %v, want io.ErrUnexpectedEOF", err)
	}
	if entries, _ := os.ReadDir(s.Dir + "/programs"); len(entries) != 1 {
		t.Errorf("programs holds %d files after a cut transfer, want 1", len(entries))
	}
}

// frame writes a header as Send does, without Send's checks.
func frame(t *testing.T, ch io.Writer, head string, body string) {
	t.Helper()
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(len(head)))
	b.WriteString(head + body)
	if _, err := ch.Write(b.Bytes()); err != nil {
		t.Fatal(err)
	}
}

func readAnswer(t *testing.T, ch io.Reader) string {
	t.Helper()
	var line []byte
	b := make([]byte, 1)
	for {
		if _, err := ch.Read(b); err != nil {
			t.Fatalf("read the host's answer: %v", err)
		}
		if b[0] == '\n' {
			return string(line)
		}
		line = append(line, b[0])
	}
}

func TestServeRefusesBadHeaders(t *testing.T) {
	_, ch, served := serve(t)
	frame(t, ch, `{"kind":"disk","digest":"`+digest("abc")+`","size":3}`, "abc")
	if got, want := readAnswer(t, ch), `{"error":"unknown transfer kind \"disk\""}`; got != want {
		t.Fatalf("answer to an unknown kind = %s, want %s", got, want)
	}
	frame(t, ch, `{"kind":"pack","digest":"`+digest("abc")+`","size":3,"commit":"../../etc"}`, "abc")
	if got, want := readAnswer(t, ch), `{"error":"\"../../etc\" is not a commit id"}`; got != want {
		t.Fatalf("answer to a pack named by a path = %s, want %s", got, want)
	}
	if err := Send(ch, Header{Kind: KindProgram, Digest: digest("p"), Size: 1}, strings.NewReader("p")); err != nil {
		t.Fatalf("a transfer after refused headers = %v", err)
	}
	frame(t, ch, `{"kind":"image","digest":"`+digest("abc")+`","size":3,"ref":"ubuntu:24.04"}`, "abc")
	if got, want := readAnswer(t, ch), `{"error":"image \"ubuntu:24.04\" is not one only the primary has; the host pulls it itself"}`; got != want {
		t.Fatalf("answer to a public image = %s, want %s", got, want)
	}
	err := Send(ch, Header{Kind: KindImage, Digest: digest("abc"), Size: 3, Ref: "cloudfield/long:1"}, strings.NewReader("abc"))
	if err == nil || !strings.HasSuffix(err.Error(), strings.Repeat("\"", maxError)+"…") {
		t.Fatalf("a refusal with a long error = %.200v", err)
	}
	frame(t, ch, "not json", "")
	if got := readAnswer(t, ch); !strings.HasPrefix(got, `{"error":"transfer header \"not json\": invalid character`) {
		t.Fatalf("answer to a header that is not JSON = %s", got)
	}
	if err := <-served; err == nil || !strings.Contains(err.Error(), "invalid character") {
		t.Fatalf("Serve after a header that is not JSON = %v, want it ended", err)
	}
}

func TestStagerRefusesWhatItHasNoRoomFor(t *testing.T) {
	s, ch, _ := serve(t)
	s.MinFree = 1 << 62
	err := Send(ch, Header{Kind: KindProgram, Digest: digest("p"), Size: 1}, strings.NewReader("p"))
	if err == nil || !strings.Contains(err.Error(), "receive program:"+digest("p")+": it needs 1 bytes, and "+s.Dir+" has ") {
		t.Fatalf("a transfer with no room = %v", err)
	}
	if _, statErr := os.Stat(s.ProgramPath(digest("p"))); statErr == nil {
		t.Error("a transfer with no room was kept")
	}
	s.MinFree = -1
	if err = Send(ch, Header{Kind: KindProgram, Digest: digest("p"), Size: 1}, strings.NewReader("p")); err != nil {
		t.Fatalf("a transfer with the disk check off = %v", err)
	}
}

func TestRemoveLeftovers(t *testing.T) {
	s := &Stager{Dir: t.TempDir()}
	if err := s.RemoveLeftovers(); err != nil {
		t.Fatalf("RemoveLeftovers with nothing staged = %v", err)
	}
	pack := s.PackPath(commit)
	if err := os.MkdirAll(filepath.Dir(pack), 0o700); err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(filepath.Dir(pack), ".receive-123")
	for _, f := range []string{pack, leftover} {
		if err := os.WriteFile(f, []byte("x"), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RemoveLeftovers(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(leftover); err == nil {
		t.Error("a cut transfer's file is still there")
	}
	if _, err := os.Stat(pack); err != nil {
		t.Errorf("a staged pack went with the leftovers: %v", err)
	}
}
