package edgeproto

import (
	"bytes"
	"crypto/dsa" //nolint:staticcheck // a DSA host key still loads, and must sign no server frame
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func testTranscript() []byte {
	return ServerFrameTranscript([]byte(`{"type":"challenge"}`), []byte(`{"type":"hello"}`), []byte(`{"type":"ready"}`))
}

func signTestServerFrame(t *testing.T, host ssh.Signer, frame []byte) []byte {
	t.Helper()
	env, err := SignServerFrame(host, noticeOrigin, testNonce(2), testTranscript(), frameProtocol, frameSeq, frame)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func verifyTestServerFrame(host ssh.PublicKey, env []byte) ([]byte, error) {
	return VerifyServerFrame(host, noticeOrigin, testNonce(2), testTranscript(), frameProtocol, frameSeq, env)
}

func serverEnvelopeOf(seq uint64, frame, sig string) []byte {
	return []byte(`{"type":"signed","key":"host","seq":` + strconv.FormatUint(seq, 10) + `,"frame":"` + frame + `","sig":"` + sig + `"}`)
}

func newSigner(t *testing.T, key any) ssh.Signer {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// A server signs with its host key, of whichever type it holds.
func TestServerFrameHostKeyTypes(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signers := map[string]ssh.Signer{"ed25519": seedSigner(t, 1), "rsa": newSigner(t, rsaKey)}
	for _, curve := range []elliptic.Curve{elliptic.P256(), elliptic.P384(), elliptic.P521()} {
		key, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signers[curve.Params().Name] = newSigner(t, key)
	}
	for name, host := range signers {
		env := signTestServerFrame(t, host, testFrame)
		if got, err := verifyTestServerFrame(host.PublicKey(), env); err != nil || !bytes.Equal(got, testFrame) {
			t.Errorf("%s: VerifyServerFrame = %s, %v; want %s", name, got, err, testFrame)
		}
		if _, err := DecodeControl(env); !errors.Is(err, ErrUnknownMessage) {
			t.Errorf("%s: DecodeControl(envelope) = %v, want %v: a reader that does not verify frames skips it", name, err, ErrUnknownMessage)
		}
		if !IsSignedFrame(env) {
			t.Errorf("%s: IsSignedFrame does not take the envelope", name)
		}
		if name == "rsa" {
			f, err := decodeSignedFrame(env)
			if err != nil {
				t.Fatal(err)
			}
			if sig, err := parseHostKeySignature("frame", f.Sig); err != nil || sig.Format != ssh.KeyAlgoRSASHA256 {
				t.Errorf("RSA frame signature = %+v, %v; want %s", sig, err, ssh.KeyAlgoRSASHA256)
			}
		}
	}
}

// TestServerFrameFixture keeps the encoding of a server frame: an edge and
// a server run different builds, so what a build signs never changes. The
// Ed25519 key comes from a fixed throwaway seed and is checked both ways;
// the RSA and ECDSA vectors, from throwaway keys whose private halves were
// discarded, are checked as a verifier.
func TestServerFrameFixture(t *testing.T) {
	const transcript = "f9f6711466b7a7e852ef6d56b40f95090cc1446091ea02361f82bb9a0045c0c2"
	if got := hex.EncodeToString(testTranscript()); got != transcript {
		t.Errorf("ServerFrameTranscript = %s, want %s", got, transcript)
	}
	const fixture = `{"type":"signed","key":"host","seq":3,"frame":"eyJ0eXBlIjoiY2xvc2VfY29ubiIsImNvbm5faWQiOiJhYmFiYWJhYmFiYWJhYmFiYWJhYmFiYWJhYmFiYWJhYiJ9","sig":"AAAAC3NzaC1lZDI1NTE5AAAAQOf30Xrtclyq58yC88MP7NUekj7UddDg5DgFoFRuQ/C4N3yiXpxnBfu+++b3ZEW2p33zOmUt5iLqyEzvQ2d9AAc="}`
	host := seedSigner(t, 1)
	if got := signTestServerFrame(t, host, testFrame); string(got) != fixture {
		t.Errorf("SignServerFrame = %s, want the fixture %s", got, fixture)
	}
	if got, err := verifyTestServerFrame(host.PublicKey(), []byte(fixture)); err != nil || !bytes.Equal(got, testFrame) {
		t.Errorf("VerifyServerFrame(fixture) = %s, %v", got, err)
	}
	server := ServerID(host.PublicKey())
	want := serverFrameContext + "host\x00" + server + "\x00" + noticeOrigin + "\x00" + string(testNonce(2)) + string(testTranscript()) +
		"\x00\x00\x00\x07" + "\x00\x00\x00\x00\x00\x00\x00\x03" + string(testFrame)
	if got := serverFrameMessage(hostKeyKind, server, noticeOrigin, testNonce(2), testTranscript(), frameProtocol, frameSeq, testFrame); string(got) != want {
		t.Errorf("serverFrameMessage = %q, want %q", got, want)
	}

	for _, name := range []string{"rsa", "ecdsa"} {
		data, err := os.ReadFile("testdata/v1/serverframe/" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) != 2 {
			t.Fatalf("%s: want a public key and an envelope, got %d lines", name, len(lines))
		}
		pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(lines[0]))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := verifyTestServerFrame(pub, []byte(lines[1])); err != nil || !bytes.Equal(got, testFrame) {
			t.Errorf("%s: VerifyServerFrame(fixture) = %s, %v", name, got, err)
		}
	}
}

func TestVerifyServerFrameRefusals(t *testing.T) {
	host := seedSigner(t, 1)
	env := signTestServerFrame(t, host, testFrame)
	key, nonce, transcript := host.PublicKey(), testNonce(2), testTranscript()
	b64 := base64.StdEncoding.EncodeToString
	sigOver := func(msg []byte) string {
		sig, err := signWithHostKey(host, "frame", msg)
		if err != nil {
			t.Fatal(err)
		}
		return b64(sig)
	}
	server := ServerID(key)
	sig := sigOver(serverFrameMessage(hostKeyKind, server, noticeOrigin, nonce, transcript, frameProtocol, frameSeq, testFrame))
	flipped := bytes.Clone(testFrame)
	flipped[10] ^= 1
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaHost := newSigner(t, rsaKey)
	sha1Sig, err := rsaHost.(ssh.AlgorithmSigner).SignWithAlgorithm(rand.Reader,
		serverFrameMessage(hostKeyKind, ServerID(rsaHost.PublicKey()), noticeOrigin, nonce, transcript, frameProtocol, frameSeq, testFrame), ssh.KeyAlgoRSA)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name              string
		key               ssh.PublicKey
		origin            string
		nonce, transcript []byte
		protocol          int
		seq               uint64
		env               []byte
	}{
		{"another host key", seedSigner(t, 2).PublicKey(), noticeOrigin, nonce, transcript, frameProtocol, frameSeq, env},
		{"another origin", key, "https://edge2.example", nonce, transcript, frameProtocol, frameSeq, env},
		{"another nonce", key, noticeOrigin, testNonce(3), transcript, frameProtocol, frameSeq, env},
		{"short nonce", key, noticeOrigin, nonce[1:], transcript, frameProtocol, frameSeq, env},
		{"another transcript", key, noticeOrigin, nonce, ServerFrameTranscript(nil, nil, nil), frameProtocol, frameSeq, env},
		{"short transcript", key, noticeOrigin, nonce, transcript[1:], frameProtocol, frameSeq, env},
		{"another protocol", key, noticeOrigin, nonce, transcript, frameProtocol + 1, frameSeq, env},
		{"protocol 0", key, noticeOrigin, nonce, transcript, 0, frameSeq, env},
		{"expects another seq", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq + 1, env},
		{"another seq in the envelope", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq, serverEnvelopeOf(frameSeq+1, b64(testFrame), sig)},
		{"signed for another seq", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq + 1, serverEnvelopeOf(frameSeq+1, b64(testFrame), sig)},
		{"signature with bytes after it", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq,
			serverEnvelopeOf(frameSeq, b64(testFrame), b64(append(mustB64(t, sig), 0)))},
		{"origin with a NUL byte", key, noticeOrigin + "\x00", nonce, transcript, frameProtocol, frameSeq, env},
		{"flipped frame byte", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq, serverEnvelopeOf(frameSeq, b64(flipped), sig)},
		{"truncated frame", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq, serverEnvelopeOf(frameSeq, b64(testFrame[:len(testFrame)-1]), sig)},
		{"extended frame", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq, serverEnvelopeOf(frameSeq, b64(append(bytes.Clone(testFrame), ' ')), sig)},
		{"empty frame", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq, serverEnvelopeOf(frameSeq, "", sig)},
		{"no signature", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq, serverEnvelopeOf(frameSeq, b64(testFrame), "")},
		{"signature that is not an SSH signature", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq, serverEnvelopeOf(frameSeq, b64(testFrame), b64([]byte("sig")))},
		{"ssh-rsa (SHA-1) signature", rsaHost.PublicKey(), noticeOrigin, nonce, transcript, frameProtocol, frameSeq, serverEnvelopeOf(frameSeq, b64(testFrame), b64(ssh.Marshal(sha1Sig)))},
		{"edge frame context", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq,
			serverEnvelopeOf(frameSeq, b64(testFrame), sigOver(frameMessage(server, noticeOrigin, nonce, frameProtocol, frameSeq, testFrame)))},
		{"duplicate seq", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq, []byte(strings.Replace(string(env), `"seq":3,`, `"seq":4,"seq":3,`, 1))},
		{"key in capitals", key, noticeOrigin, nonce, transcript, frameProtocol, frameSeq, []byte(strings.Replace(string(env), `"seq":`, `"SEQ":`, 1))},
	} {
		if got, err := VerifyServerFrame(tt.key, tt.origin, tt.nonce, tt.transcript, tt.protocol, tt.seq, tt.env); err == nil {
			t.Errorf("%s: VerifyServerFrame accepts and returns %s", tt.name, got)
		}
	}
	if strconv.IntSize == 64 {
		wraps := uint64(math.MaxUint32)
		wraps += frameProtocol + 1
		if got, err := VerifyServerFrame(key, noticeOrigin, nonce, transcript, int(wraps), frameSeq, env); err == nil {
			t.Errorf("protocol past 32 bits: VerifyServerFrame accepts and returns %s", got)
		}
	}
	for name, sign := range map[string]func() ([]byte, error){
		"origin with a NUL byte": func() ([]byte, error) {
			return SignServerFrame(host, noticeOrigin+"\x00", nonce, transcript, frameProtocol, frameSeq, testFrame)
		},
		"short nonce": func() ([]byte, error) {
			return SignServerFrame(host, noticeOrigin, nonce[1:], transcript, frameProtocol, frameSeq, testFrame)
		},
		"short transcript": func() ([]byte, error) {
			return SignServerFrame(host, noticeOrigin, nonce, transcript[1:], frameProtocol, frameSeq, testFrame)
		},
		"protocol 0": func() ([]byte, error) {
			return SignServerFrame(host, noticeOrigin, nonce, transcript, 0, frameSeq, testFrame)
		},
		"empty frame": func() ([]byte, error) {
			return SignServerFrame(host, noticeOrigin, nonce, transcript, frameProtocol, frameSeq, nil)
		},
	} {
		if env, err := sign(); err == nil {
			t.Errorf("SignServerFrame with %s signs %s", name, env)
		}
	}
}

// The "key" member names how a server frame is signed. This build signs
// and verifies only "host"; a missing or other value is refused, and the
// signature covers the value.
func TestServerFrameKeyKind(t *testing.T) {
	host := seedSigner(t, 1)
	env := string(signTestServerFrame(t, host, testFrame))
	if !strings.Contains(env, `{"type":"signed","key":"host","seq":`) {
		t.Fatalf("SignServerFrame = %s, want a \"key\":\"host\" member", env)
	}
	sig, err := signWithHostKey(host, "frame", serverFrameMessage("conn", ServerID(host.PublicKey()), noticeOrigin, testNonce(2), testTranscript(), frameProtocol, frameSeq, testFrame))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ name, env, err string }{
		{"no key member", strings.Replace(env, `"key":"host",`, "", 1), `names no signing key, want "host"`},
		{"empty key", strings.Replace(env, `"key":"host",`, `"key":"",`, 1), "not in its signer's encoding"},
		{"another key kind", strings.Replace(env, `"key":"host"`, `"key":"conn"`, 1), `signed with key "conn"; this build verifies only "host"`},
		{"key in capitals", strings.Replace(env, `"key":`, `"KEY":`, 1), "not in its signer's encoding"},
		{"signed for another key kind", string(serverEnvelopeOf(frameSeq, base64.StdEncoding.EncodeToString(testFrame), base64.StdEncoding.EncodeToString(sig))), "not signed by the host key"},
	} {
		if tt.env == env {
			t.Fatalf("%s: the envelope did not change", tt.name)
		}
		if got, err := verifyTestServerFrame(host.PublicKey(), []byte(tt.env)); err == nil || !strings.Contains(err.Error(), tt.err) {
			t.Errorf("%s: VerifyServerFrame = %s, %v; want an error with %q", tt.name, got, err, tt.err)
		}
	}
}

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestServerFrameSize(t *testing.T) {
	host, nonce, transcript := seedSigner(t, 1), testNonce(2), testTranscript()
	largest := bytes.Repeat([]byte{'a'}, MaxServerFrameSize)
	env, err := SignServerFrame(host, noticeOrigin, nonce, transcript, frameProtocol, math.MaxUint64, largest)
	if err != nil {
		t.Fatalf("SignServerFrame refuses a frame of MaxServerFrameSize: %v", err)
	}
	if _, err = VerifyServerFrame(host.PublicKey(), noticeOrigin, nonce, transcript, frameProtocol, math.MaxUint64, env); err != nil {
		t.Fatalf("VerifyServerFrame refuses a frame of MaxServerFrameSize: %v", err)
	}
	b64 := base64.StdEncoding.EncodeToString
	widest := serverEnvelopeOf(math.MaxUint64, b64(largest), b64(make([]byte, maxHostKeySize)))
	if len(widest) > MaxControlMessageSize || len(widest)+4 <= MaxControlMessageSize {
		t.Fatalf("the envelope of a frame of MaxServerFrameSize at the largest seq with the largest signature is %d bytes, want at most %d and within 4 of it",
			len(widest), MaxControlMessageSize)
	}
	over := append(largest, 'a')
	if _, err = SignServerFrame(host, noticeOrigin, nonce, transcript, frameProtocol, 0, over); err == nil {
		t.Error("SignServerFrame signs a frame past MaxServerFrameSize")
	}
	sig, err := signWithHostKey(host, "frame", serverFrameMessage(hostKeyKind, ServerID(host.PublicKey()), noticeOrigin, nonce, transcript, frameProtocol, 0, over))
	if err != nil {
		t.Fatal(err)
	}
	overEnv := serverEnvelopeOf(0, b64(over), b64(sig))
	if len(overEnv) > MaxControlMessageSize {
		t.Fatalf("the envelope of a frame one byte past MaxServerFrameSize is %d bytes, want it to fit %d", len(overEnv), MaxControlMessageSize)
	}
	if _, err := VerifyServerFrame(host.PublicKey(), noticeOrigin, nonce, transcript, frameProtocol, 0, overEnv); err == nil {
		t.Error("VerifyServerFrame accepts a frame past MaxServerFrameSize")
	}
}

// DSA signs with SHA-1: a DSA host key still enrolls, but signs and
// verifies no server frame.
func TestServerFrameDSARefused(t *testing.T) {
	var key dsa.PrivateKey
	if err := dsa.GenerateParameters(&key.Parameters, rand.Reader, dsa.L1024N160); err != nil {
		t.Fatal(err)
	}
	if err := dsa.GenerateKey(&key, rand.Reader); err != nil {
		t.Fatal(err)
	}
	host := newSigner(t, &key)
	hello, err := SignEnrollment(host, noticeOrigin, testNonce(2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = VerifyEnrollment(host.PublicKey(), noticeOrigin, testNonce(2), hello); err != nil {
		t.Fatalf("VerifyEnrollment refuses a DSA host key: %v", err)
	}
	env, err := SignServerFrame(host, noticeOrigin, testNonce(2), testTranscript(), frameProtocol, frameSeq, testFrame)
	if !errors.Is(err, errDSAServerFrame) {
		t.Errorf("SignServerFrame with a DSA host key = %s, %v; want %v", env, err, errDSAServerFrame)
	}
	sig, err := signWithHostKey(host, "frame", serverFrameMessage(hostKeyKind, ServerID(host.PublicKey()), noticeOrigin, testNonce(2), testTranscript(), frameProtocol, frameSeq, testFrame))
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString
	if got, err := verifyTestServerFrame(host.PublicKey(), serverEnvelopeOf(frameSeq, b64(testFrame), b64(sig))); !errors.Is(err, errDSAServerFrame) {
		t.Errorf("VerifyServerFrame of an ssh-dss signature = %s, %v; want %v", got, err, errDSAServerFrame)
	}
}

// An Ed25519 host key of small order verifies a signature its holder never
// made; no server frame verifies under one.
func TestServerFrameSmallOrderHostKeyRefused(t *testing.T) {
	identity := make([]byte, ed25519.PublicKeySize)
	identity[0] = 1
	host, err := ssh.NewPublicKey(ed25519.PublicKey(identity))
	if err != nil {
		t.Fatal(err)
	}
	sig := &ssh.Signature{Format: ssh.KeyAlgoED25519, Blob: append(bytes.Clone(identity), make([]byte, 32)...)}
	msg := serverFrameMessage(hostKeyKind, ServerID(host), noticeOrigin, testNonce(2), testTranscript(), frameProtocol, frameSeq, testFrame)
	if err := host.Verify(msg, sig); err != nil {
		t.Fatalf("the identity key does not verify the zero signature, so this test shows nothing: %v", err)
	}
	b64 := base64.StdEncoding.EncodeToString
	if got, err := verifyTestServerFrame(host, serverEnvelopeOf(frameSeq, b64(testFrame), b64(ssh.Marshal(sig)))); err == nil {
		t.Errorf("VerifyServerFrame with a small-order host key accepts and returns %s", got)
	}
}
