package sshd

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/dictation"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// blockingEngine answers every clip with text, after release lets it.
type blockingEngine struct {
	started chan struct{}
	release chan struct{}
}

func (f *blockingEngine) Transcribe(ctx context.Context, _ []byte) (string, error) {
	f.started <- struct{}{}
	select {
	case <-f.release:
		return "  open the sync d log  ", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (f *blockingEngine) Warm(ctx context.Context) error {
	f.started <- struct{}{}
	select {
	case <-f.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *blockingEngine) Close() error { return nil }

const audioMarker = "dictated-audio-marker!!!"

func testWAV(rate uint32, channels uint16, dataBytes int) string {
	b := make([]byte, 44+dataBytes)
	copy(b[0:], "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+dataBytes))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], channels)
	binary.LittleEndian.PutUint32(b[24:], rate)
	binary.LittleEndian.PutUint32(b[28:], rate*uint32(channels)*2)
	binary.LittleEndian.PutUint16(b[32:], channels*2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(dataBytes))
	for i := 44; i < len(b); i += len(audioMarker) {
		copy(b[i:], audioMarker)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// Dictation runs through dispatch like any member call: unknown keys,
// pending members and connectors are refused, bad audio names its problem, the feature and
// the not-installed error follow the install manifest, and a member has
// one request at a time. No audio is written anywhere: not to the store,
// its audit entries or any file the server keeps.
func TestDictationTranscribe(t *testing.T) {
	dir := t.TempDir()
	engine := &blockingEngine{started: make(chan struct{}, 8), release: make(chan struct{})}
	svc := dictation.New(dictation.NewLocal(dir, engine))
	e := newTestEnv(t, func(c *Config) { c.Services.Dictation = svc })
	ctx := context.Background()
	call := func(member domain.MemberID, wav string, hints []string) *protocol.Error {
		params, _ := json.Marshal(protocol.DictationTranscribeParams{AudioBase64: wav, Hints: hints})
		_, perr := e.srv.dispatch(ctx, member, protocol.MethodDictationTranscribe, params)
		return perr
	}
	features := func() []string {
		t.Helper()
		var info protocol.ServerInfoResult
		if cerr := controlAs(t, e, e.signer).Call(protocol.MethodServerInfo, nil, &info); cerr != nil {
			t.Fatal(cerr)
		}
		return info.Features
	}
	clip := testWAV(16000, 1, 96000)

	if got := features(); slices.Contains(got, protocol.FeatureDictation) || slices.Contains(got, protocol.FeatureDictationLive) ||
		slices.Contains(got, protocol.FeatureDictationLocal) || slices.Contains(got, protocol.FeatureDictationDeepgram) {
		t.Fatal("server.info lists dictation before it is installed")
	}
	perr := call(e.member.ID, clip, nil)
	if perr == nil || perr.Code != protocol.CodeUnavailable ||
		!strings.Contains(perr.Message, filepath.Join(dir, "install.json")) || !strings.Contains(perr.Message, dictation.InstallCommand()) {
		t.Fatalf("not installed = %v; want unavailable naming the manifest and the install command", perr)
	}
	if err := os.WriteFile(filepath.Join(dir, "install.json"), []byte(`{"provider":"cpu","precision":"int8"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := features(); !slices.Contains(got, protocol.FeatureDictation) || !slices.Contains(got, protocol.FeatureDictationLive) ||
		!slices.Contains(got, protocol.FeatureDictationLocal) || slices.Contains(got, protocol.FeatureDictationDeepgram) {
		t.Fatal("server.info omits dictation or dictation.live once installed")
	}

	if c, derr := e.dialWith(newSigner(t), nil); derr == nil {
		_ = c.Close()
		t.Fatal("a key no member holds connected")
	}
	_, pending := addMember(t, e, "Pat", domain.RoleCollaborator, true)
	if perr := call(pending.ID, clip, nil); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("pending member = %v, want denied", perr)
	}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	params, _ := json.Marshal(protocol.DictationTranscribeParams{AudioBase64: clip})
	if _, perr := connector.Call(ctx, protocol.MethodDictationTranscribe, params); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("connector = %v, want denied", perr)
	}

	for _, tc := range []struct {
		name, wav string
		hints     []string
		want      string
	}{
		{"not base64", "%%%", nil, "audio_base64 is not standard base64"},
		{"not a WAV", base64.StdEncoding.EncodeToString([]byte("OggS0000WAVE")), nil, "not a RIFF WAVE file"},
		{"48 kHz", testWAV(48000, 1, 96000), nil, "audio is 48000 Hz; dictation needs 16000 Hz mono PCM16 WAV"},
		{"stereo", testWAV(16000, 2, 64000), nil, "audio has 2 channels"},
		{"too long", testWAV(16000, 1, dictation.MaxDataBytes+2), nil, "audio is 120.0 s; dictation takes at most 120 s"},
		{"too many hints", clip, make([]string, 201), "hints has 201 entries; at most 200"},
		{"empty hint", clip, []string{""}, "hints[0] is 0 bytes"},
		{"over the base64 cap", strings.Repeat("A", base64.StdEncoding.EncodedLen(dictation.MaxWAVBytes)+4), nil, "a 120 s 16 kHz mono PCM16 WAV is at most"},
	} {
		if perr := call(e.member.ID, tc.wav, tc.hints); perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, tc.want) {
			t.Errorf("%s = %v; want invalid params containing %q", tc.name, perr, tc.want)
		}
	}

	results := make(chan error, 1)
	var text protocol.DictationTranscribeResult
	sshClient := controlAs(t, e, e.signer)
	go func() {
		results <- sshClient.Call(protocol.MethodDictationTranscribe, protocol.DictationTranscribeParams{AudioBase64: clip, Hints: []string{"syncd"}}, &text)
	}()
	<-engine.started
	e.srv.mu.Lock()
	held := len(e.srv.controlFrames)
	e.srv.mu.Unlock()
	if held != 0 {
		t.Fatalf("a transcribing clip holds %d of the large control-frame slots", held)
	}
	if perr := call(e.member.ID, clip, nil); perr == nil || perr.Code != protocol.CodeUnavailable || !strings.Contains(perr.Message, "you already have a dictation") {
		t.Fatalf("second request from one member = %v, want unavailable", perr)
	}
	engine.release <- struct{}{}
	if err := <-results; err != nil || text.Text != "open the syncd log" {
		t.Fatalf("transcript = %q, %v; want the hinted, trimmed text", text.Text, err)
	}

	// A line padded past a clip's size keeps its slot until it is answered.
	padded := map[string]string{"audio_base64": clip, "pad": strings.Repeat("x", base64.StdEncoding.EncodedLen(dictation.MaxWAVBytes)+dictationEnvelope)}
	go func() { results <- sshClient.Call(protocol.MethodDictationTranscribe, padded, &text) }()
	<-engine.started
	e.srv.mu.Lock()
	held = len(e.srv.controlFrames)
	e.srv.mu.Unlock()
	if held != 1 {
		t.Fatalf("a padded request line holds %d large control-frame slots, want 1", held)
	}
	engine.release <- struct{}{}
	if err := <-results; err != nil {
		t.Fatalf("padded request = %v", err)
	}
	root := filepath.Dir(t.TempDir())
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), audioMarker) || strings.Contains(string(b), clip[1000:1100]) {
			t.Errorf("%s holds the dictated audio", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// dictation.stream runs through dispatch like dictation.transcribe: the
// not-installed error, refused connectors and bad params name their
// problem. Over SSH, a seq 0 line too large for the small frame gives its
// slot up while the engine starts, and the text arrives tentative first,
// then committed at final.
func TestDictationStream(t *testing.T) {
	dir := t.TempDir()
	engine := &blockingEngine{started: make(chan struct{}, 8), release: make(chan struct{})}
	e := newTestEnv(t, func(c *Config) { c.Services.Dictation = dictation.New(dictation.NewLocal(dir, engine)) })
	call := func(p any) *protocol.Error {
		params, _ := json.Marshal(p)
		_, perr := e.srv.dispatch(context.Background(), e.member.ID, protocol.MethodDictationStream, params)
		return perr
	}
	chunk := base64.StdEncoding.EncodeToString([]byte(strings.Repeat(audioMarker, dictation.MaxChunkBytes/len(audioMarker))))

	perr := call(protocol.DictationStreamParams{Session: "dict-0001", AudioBase64: chunk})
	if perr == nil || perr.Code != protocol.CodeUnavailable || !strings.Contains(perr.Message, dictation.InstallCommand()) {
		t.Fatalf("not installed = %v; want unavailable naming the install command", perr)
	}
	if err := os.WriteFile(filepath.Join(dir, "install.json"), []byte(`{"provider":"cpu","precision":"int8"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	params, _ := json.Marshal(protocol.DictationStreamParams{Session: "dict-0001"})
	if _, perr = connector.Call(context.Background(), protocol.MethodDictationStream, params); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("connector = %v, want denied", perr)
	}
	for _, tc := range []struct {
		name string
		p    protocol.DictationStreamParams
		want string
	}{
		{"short session", protocol.DictationStreamParams{Session: "dict-01"}, "session is 7 bytes; a dictation session is 8 to 64 characters"},
		{"session with a space", protocol.DictationStreamParams{Session: "dict 0001"}, "session is 9 bytes"},
		{"long session", protocol.DictationStreamParams{Session: strings.Repeat("a", 65)}, "session is 65 bytes"},
		{"not base64", protocol.DictationStreamParams{Session: "dict-0001", AudioBase64: "%%%"}, "audio_base64 is not standard base64"},
		{"over the base64 cap", protocol.DictationStreamParams{Session: "dict-0001", AudioBase64: strings.Repeat("A", base64.StdEncoding.EncodedLen(dictation.MaxChunkBytes)+4)}, "audio_base64 is 58672 bytes; 44000 bytes of audio, the most one call carries, is 58668 in base64"},
		{"odd bytes", protocol.DictationStreamParams{Session: "dict-0001", AudioBase64: base64.StdEncoding.EncodeToString([]byte{1, 2, 3})}, "audio is 3 bytes, not whole 16-bit samples"},
	} {
		if perr := call(tc.p); perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, tc.want) {
			t.Errorf("%s = %v; want invalid params containing %q", tc.name, perr, tc.want)
		}
	}

	hints := []string{"syncd"}
	for range 199 {
		hints = append(hints, strings.Repeat("x", 80))
	}
	var res protocol.DictationStreamResult
	results := make(chan error, 1)
	sshClient := controlAs(t, e, e.signer)
	go func() {
		results <- sshClient.Call(protocol.MethodDictationStream, protocol.DictationStreamParams{Session: "dict-0001", AudioBase64: chunk, Hints: hints}, &res)
	}()
	<-engine.started
	e.srv.mu.Lock()
	held := len(e.srv.controlFrames)
	e.srv.mu.Unlock()
	if held != 0 {
		t.Fatalf("a dictation waiting for the engine holds %d of the large control-frame slots", held)
	}
	engine.release <- struct{}{}
	<-engine.started
	engine.release <- struct{}{}
	if err := <-results; err != nil || res.Committed != "" || res.Tentative != "open the syncd log" {
		t.Fatalf("seq 0 = %+v, %v; want the hinted text tentative", res, err)
	}
	go func() {
		results <- sshClient.Call(protocol.MethodDictationStream, protocol.DictationStreamParams{Session: "dict-0001", Seq: 1, Final: true}, &res)
	}()
	<-engine.started
	engine.release <- struct{}{}
	if err := <-results; err != nil || res.Committed != "open the syncd log" || res.Tentative != "" {
		t.Fatalf("final = %+v, %v; want the hinted text committed", res, err)
	}
	if perr := call(protocol.DictationStreamParams{Session: "dict-0001", Seq: 2}); perr == nil || perr.Code != protocol.CodeNotFound || !strings.Contains(perr.Message, "has ended") {
		t.Fatalf("a call after final = %v; want the session ended", perr)
	}
}
