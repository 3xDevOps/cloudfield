package edgeproto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

const (
	frameProtocol = 7
	frameSeq      = 3
)

var testFrame = []byte(`{"type":"close_conn","conn_id":"abababababababababababababababab"}`)

func signTestFrame(t *testing.T, frame []byte) []byte {
	t.Helper()
	env, err := SignFrame(edgeKey(1), noticeServer, noticeOrigin, testNonce(2), frameProtocol, frameSeq, frame)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func verifyTestFrame(env []byte) ([]byte, error) {
	return VerifyFrame(pubOf(edgeKey(1)), noticeServer, noticeOrigin, testNonce(2), frameProtocol, frameSeq, env)
}

// envelopeOf writes an envelope by hand, so a test can pair any frame and
// seq with any signature.
func envelopeOf(seq uint64, frame, sig string) []byte {
	return []byte(`{"type":"signed","seq":` + strconv.FormatUint(seq, 10) + `,"frame":"` + frame + `","sig":"` + sig + `"}`)
}

func TestSignFrameRoundTrip(t *testing.T) {
	env := signTestFrame(t, testFrame)
	got, err := verifyTestFrame(env)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, testFrame) {
		t.Fatalf("VerifyFrame = %s, want %s", got, testFrame)
	}
	if _, err := DecodeControl(env); !errors.Is(err, ErrUnknownMessage) {
		t.Fatalf("DecodeControl(envelope) = %v, want %v: a reader that does not verify frames skips it", err, ErrUnknownMessage)
	}
	if m, err := DecodeControl(got); err != nil || m.(CloseConn).ConnID != strings.Repeat("ab", 16) {
		t.Fatalf("DecodeControl(frame) = %v, %v", m, err)
	}
}

// A reader tells an envelope from a plain message, and learns the frame
// an envelope carries before it knows the key to verify it with.
func TestUnverifiedFrame(t *testing.T) {
	env := signTestFrame(t, testFrame)
	if !IsSignedFrame(env) || IsSignedFrame(testFrame) || IsSignedFrame([]byte("{")) {
		t.Fatal("IsSignedFrame does not tell the envelope from the frame")
	}
	if got, err := UnverifiedFrame(env); err != nil || !bytes.Equal(got, testFrame) {
		t.Fatalf("UnverifiedFrame = %s, %v; want %s", got, err, testFrame)
	}
	if _, err := UnverifiedFrame([]byte(`{"frame":5}`)); err == nil {
		t.Fatal("UnverifiedFrame took a frame that is not base64")
	}
}

// A hello asks for signed messages in sign_frames, which an edge that
// does not know the member skips.
func TestHelloSignFrames(t *testing.T) {
	fixture, err := os.ReadFile("testdata/v1/hello.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := DecodeControl(fixture)
	if err != nil {
		t.Fatal(err)
	}
	hello := m.(Hello)
	if hello.SignFrames {
		t.Fatal("a hello without sign_frames asks for signed messages")
	}
	hello.SignFrames = true
	data, err := EncodeControl(hello)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"sign_frames":true`)) {
		t.Fatalf("hello = %s, want sign_frames", data)
	}
	m, err = DecodeControl(data)
	if err != nil || !m.(Hello).SignFrames {
		t.Fatalf("DecodeControl = %+v, %v", m, err)
	}
}

// TestFrameFixture keeps the encoding of a signed frame: an edge and a
// server run different builds, so what a build signs never changes. The
// key comes from a fixed throwaway seed.
func TestFrameFixture(t *testing.T) {
	const fixture = `{"type":"signed","seq":3,"frame":"eyJ0eXBlIjoiY2xvc2VfY29ubiIsImNvbm5faWQiOiJhYmFiYWJhYmFiYWJhYmFiYWJhYmFiYWJhYmFiYWJhYiJ9","sig":"WisE5SSK8deYZJC1KMmY+bCi8Br7MKmXHCUtwRI9xYn2TVTYR+XpNr1ZKiQDgUG2wBPpVI27ofvcckCs1hWnAw=="}`
	if got := signTestFrame(t, testFrame); string(got) != fixture {
		t.Errorf("SignFrame = %s, want the fixture %s", got, fixture)
	}
	if got, err := verifyTestFrame([]byte(fixture)); err != nil || !bytes.Equal(got, testFrame) {
		t.Errorf("VerifyFrame(fixture) = %s, %v", got, err)
	}
	want := frameContext + noticeServer + "\x00" + noticeOrigin + "\x00" + string(testNonce(2)) +
		"\x00\x00\x00\x07" + "\x00\x00\x00\x00\x00\x00\x00\x03" + string(testFrame)
	if got := frameMessage(noticeServer, noticeOrigin, testNonce(2), frameProtocol, frameSeq, testFrame); string(got) != want {
		t.Errorf("frameMessage = %q, want %q", got, want)
	}
}

func TestVerifyFrameRefusals(t *testing.T) {
	env := signTestFrame(t, testFrame)
	key, nonce := pubOf(edgeKey(1)), testNonce(2)
	b64 := base64.StdEncoding.EncodeToString
	sig := b64(ed25519.Sign(edgeKey(1), frameMessage(noticeServer, noticeOrigin, nonce, frameProtocol, frameSeq, testFrame)))
	flipped := bytes.Clone(testFrame)
	flipped[10] ^= 1
	for _, tt := range []struct {
		name           string
		key            ed25519.PublicKey
		server, origin string
		nonce          []byte
		protocol       int
		seq            uint64
		env            []byte
	}{
		{"another key", pubOf(edgeKey(2)), noticeServer, noticeOrigin, nonce, frameProtocol, frameSeq, env},
		{"another server", key, "aaaaaaaaaaaaaaaaaaaaaaaaaa", noticeOrigin, nonce, frameProtocol, frameSeq, env},
		{"another origin", key, noticeServer, "https://edge2.example", nonce, frameProtocol, frameSeq, env},
		{"another nonce", key, noticeServer, noticeOrigin, testNonce(3), frameProtocol, frameSeq, env},
		{"short nonce", key, noticeServer, noticeOrigin, nonce[1:], frameProtocol, frameSeq, env},
		{"another protocol", key, noticeServer, noticeOrigin, nonce, frameProtocol + 1, frameSeq, env},
		{"protocol 0", key, noticeServer, noticeOrigin, nonce, 0, frameSeq, env},
		{"expects another seq", key, noticeServer, noticeOrigin, nonce, frameProtocol, frameSeq + 1, env},
		{"another seq in the envelope", key, noticeServer, noticeOrigin, nonce, frameProtocol, frameSeq, envelopeOf(frameSeq+1, b64(testFrame), sig)},
		{"origin with a NUL byte", key, noticeServer, noticeOrigin + "\x00", nonce, frameProtocol, frameSeq, env},
		{"flipped frame byte", key, noticeServer, noticeOrigin, nonce, frameProtocol, frameSeq, envelopeOf(frameSeq, b64(flipped), sig)},
		{"truncated frame", key, noticeServer, noticeOrigin, nonce, frameProtocol, frameSeq, envelopeOf(frameSeq, b64(testFrame[:len(testFrame)-1]), sig)},
		{"extended frame", key, noticeServer, noticeOrigin, nonce, frameProtocol, frameSeq, envelopeOf(frameSeq, b64(append(bytes.Clone(testFrame), ' ')), sig)},
		{"empty frame", key, noticeServer, noticeOrigin, nonce, frameProtocol, frameSeq, envelopeOf(frameSeq, "", sig)},
		{"no signature", key, noticeServer, noticeOrigin, nonce, frameProtocol, frameSeq, envelopeOf(frameSeq, b64(testFrame), "")},
		{"small-order key", smallOrderKeys["identity"], noticeServer, noticeOrigin, nonce, frameProtocol, frameSeq,
			envelopeOf(frameSeq, b64(testFrame), b64(append(append([]byte{1}, make([]byte, 31)...), make([]byte, 32)...)))},
	} {
		if got, err := VerifyFrame(tt.key, tt.server, tt.origin, tt.nonce, tt.protocol, tt.seq, tt.env); err == nil {
			t.Errorf("%s: VerifyFrame accepts and returns %s", tt.name, got)
		}
	}
	if strconv.IntSize == 64 {
		wraps := uint64(math.MaxUint32)
		wraps += frameProtocol + 1
		if got, err := VerifyFrame(key, noticeServer, noticeOrigin, nonce, int(wraps), frameSeq, env); err == nil {
			t.Errorf("protocol past 32 bits: VerifyFrame accepts and returns %s", got)
		}
	}
	for name, sign := range map[string]func() ([]byte, error){
		"server id with a NUL byte": func() ([]byte, error) {
			return SignFrame(edgeKey(1), noticeServer[:25]+"\x00", noticeOrigin, nonce, frameProtocol, frameSeq, testFrame)
		},
		"origin with a NUL byte": func() ([]byte, error) {
			return SignFrame(edgeKey(1), noticeServer, noticeOrigin+"\x00", nonce, frameProtocol, frameSeq, testFrame)
		},
		"protocol 0": func() ([]byte, error) {
			return SignFrame(edgeKey(1), noticeServer, noticeOrigin, nonce, 0, frameSeq, testFrame)
		},
		"empty frame": func() ([]byte, error) {
			return SignFrame(edgeKey(1), noticeServer, noticeOrigin, nonce, frameProtocol, frameSeq, nil)
		},
	} {
		if env, err := sign(); err == nil {
			t.Errorf("SignFrame with %s signs %s", name, env)
		}
	}
}

// TestSignedFrameOneSpelling refuses every respelling of a correctly
// signed envelope: Go's decoder matches keys without case, keeps the last
// duplicate and skips CR and LF in base64, so another reader of the same
// bytes could see another frame or seq.
func TestSignedFrameOneSpelling(t *testing.T) {
	// This connection ID gives the signature both + and / in base64.
	raw := []byte(`{"type":"close_conn","conn_id":"cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"}`)
	env := string(signTestFrame(t, raw))
	if _, err := verifyTestFrame([]byte(env)); err != nil {
		t.Fatal(err)
	}
	frame := base64.StdEncoding.EncodeToString(raw)
	sigStart := strings.Index(env, `"sig":"`) + len(`"sig":"`)
	sig := env[sigStart : len(env)-2]
	if !strings.HasSuffix(sig, "=") || !strings.Contains(frame+sig, "+") || !strings.Contains(frame+sig, "/") {
		t.Fatalf("the fixture frame %s and signature %s need padding, a + and a / to test respellings", frame, sig)
	}
	urlSig := strings.NewReplacer("+", "-", "/", "_").Replace(sig)
	urlFrame := strings.NewReplacer("+", "-", "/", "_").Replace(frame)
	for name, respelled := range map[string]string{
		"unpadded signature":       strings.Replace(env, sig, strings.TrimRight(sig, "="), 1),
		"URL alphabet":             strings.Replace(strings.Replace(env, sig, urlSig, 1), frame, urlFrame, 1),
		"newline in the frame":     strings.Replace(env, frame, frame[:8]+`\n`+frame[8:], 1),
		"CR LF in the signature":   strings.Replace(env, sig, sig[:8]+`\r\n`+sig[8:], 1),
		"escaped slash":            strings.ReplaceAll(env, "/", `\/`),
		"escaped plus":             strings.ReplaceAll(env, "+", `\u002b`),
		"space after a colon":      strings.Replace(env, `"seq":`, `"seq": `, 1),
		"trailing newline":         env + "\n",
		"unknown field":            strings.Replace(env, `"seq":`, `"extra":1,"seq":`, 1),
		"key member":               strings.Replace(env, `"seq":`, `"key":"host","seq":`, 1),
		"duplicate seq":            strings.Replace(env, `"seq":3,`, `"seq":4,"seq":3,`, 1),
		"duplicate frame":          strings.Replace(env, `"frame":`, `"frame":"e30=","frame":`, 1),
		"duplicate type":           strings.Replace(env, `"type":"signed"`, `"type":"ping","type":"signed"`, 1),
		"key in capitals":          strings.Replace(env, `"seq":`, `"SEQ":`, 1),
		"members reordered":        `{"seq":3,"type":"signed"` + env[strings.Index(env, `,"frame"`):],
		"seq written as a decimal": strings.Replace(env, `"seq":3,`, `"seq":3.0,`, 1),
		"another type":             strings.Replace(env, `"type":"signed"`, `"type":"ping"`, 1),
	} {
		if respelled == env {
			t.Fatalf("%s: the respelling did not change the envelope", name)
		}
		if got, err := verifyTestFrame([]byte(respelled)); err == nil {
			t.Errorf("%s: VerifyFrame accepts %s and returns %s", name, respelled, got)
		}
	}
}

func TestSignedFrameSize(t *testing.T) {
	key, nonce := edgeKey(1), testNonce(2)
	largest := bytes.Repeat([]byte{'a'}, MaxFrameSize)
	env, err := SignFrame(key, noticeServer, noticeOrigin, nonce, frameProtocol, math.MaxUint64, largest)
	if err != nil {
		t.Fatalf("SignFrame refuses a frame of MaxFrameSize: %v", err)
	}
	if len(env) > MaxControlMessageSize || len(env)+4 <= MaxControlMessageSize {
		t.Fatalf("the envelope of a frame of MaxFrameSize at the largest seq is %d bytes, want at most %d and within 4 of it", len(env), MaxControlMessageSize)
	}
	if _, err := VerifyFrame(pubOf(key), noticeServer, noticeOrigin, nonce, frameProtocol, math.MaxUint64, env); err != nil {
		t.Fatalf("VerifyFrame refuses a frame of MaxFrameSize: %v", err)
	}
	over := append(largest, 'a')
	if _, err := SignFrame(key, noticeServer, noticeOrigin, nonce, frameProtocol, 0, over); err == nil {
		t.Error("SignFrame signs a frame past MaxFrameSize")
	}
	// At seq 0 the envelope of a frame one byte past MaxFrameSize still
	// fits MaxControlMessageSize; VerifyFrame refuses it as SignFrame does.
	sig := ed25519.Sign(key, frameMessage(noticeServer, noticeOrigin, nonce, frameProtocol, 0, over))
	overEnv := envelopeOf(0, base64.StdEncoding.EncodeToString(over), base64.StdEncoding.EncodeToString(sig))
	if len(overEnv) > MaxControlMessageSize {
		t.Fatalf("the envelope of a frame one byte past MaxFrameSize at seq 0 is %d bytes, want it to fit %d", len(overEnv), MaxControlMessageSize)
	}
	if _, err := VerifyFrame(pubOf(key), noticeServer, noticeOrigin, nonce, frameProtocol, 0, overEnv); err == nil {
		t.Error("VerifyFrame accepts a frame past MaxFrameSize")
	}
	tooLong := append(bytes.Clone(env), bytes.Repeat([]byte{' '}, MaxControlMessageSize+1-len(env))...)
	if _, err := VerifyFrame(pubOf(key), noticeServer, noticeOrigin, nonce, frameProtocol, math.MaxUint64, tooLong); err == nil ||
		!strings.Contains(err.Error(), "limit "+strconv.Itoa(MaxControlMessageSize)) {
		t.Errorf("VerifyFrame(an envelope past MaxControlMessageSize) = %v, want it refused at the limit", err)
	}
}
