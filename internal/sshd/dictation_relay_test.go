package sshd

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/dictation"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Give the test controller a certificate distinct from the relay's. Both
// peers must authenticate before the handler gets a request.
func relayConfig(t *testing.T, handler http.Handler) dictation.RelayConfig {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	clients := x509.NewCertPool()
	clients.AddCert(leaf)
	s := httptest.NewUnstartedServer(handler)
	s.TLS = &tls.Config{ClientCAs: clients, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13}
	s.StartTLS()
	t.Cleanup(s.Close)
	key, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, kind string, data []byte) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	return dictation.RelayConfig{URL: s.URL, CAFile: write("relay.pem", "CERTIFICATE", s.Certificate().Raw),
		CertFile: write("client.pem", "CERTIFICATE", der), KeyFile: write("client.key", "PRIVATE KEY", key)}
}

func TestDictationRelay(t *testing.T) {
	const subject = "9007199254740993" // not exactly representable as a JS number
	const quota = "Your dictation allowance is used up."
	type request struct {
		path string
		body map[string]any
	}
	calls := make(chan request, 24)
	var revisions sync.Map
	var chunkSeen atomic.Bool
	held, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	const conflict = "Dictation is busy or this recording has ended. Try again in a moment."
	cfg := relayConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data map[string]any
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&data) != nil {
			t.Error("expected a JSON POST")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, name := range []string{"expected_server_id", "expected_member_id"} {
			if _, present := data[name]; present {
				t.Errorf("unexpected relay field %s", name)
			}
		}
		calls <- request{r.RequestURI, data}
		session := data["session"]
		switch session {
		case "live-001", "live-002", "live-003", "live-004":
			// The opening request omits the zero sequence number.
			if data["seq"] == nil {
				if _, loaded := revisions.LoadOrStore(session, data["revision"]); loaded {
					t.Error("duplicate opening")
				}
			} else if initial, ok := revisions.Load(session); !ok || initial != data["revision"] {
				w.WriteHeader(http.StatusConflict)
				return
			}
		}
		if session == "live-004" && data["seq"] == float64(1) {
			if !chunkSeen.CompareAndSwap(false, true) {
				t.Error("duplicate chunk")
				w.WriteHeader(http.StatusConflict)
				return
			}
			close(held)
			select {
			case <-release:
			case <-r.Context().Done():
				t.Error("chunk disconnected")
				return
			case <-time.After(10 * time.Second):
				t.Error("chunk release timed out")
				return
			}
		}
		switch session {
		case "busy-001":
			w.WriteHeader(http.StatusConflict)
		case "quota-01":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":"`+quota+`"}`)
		case "error-01":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"private provider error"}`)
		case "empty-01":
			_, _ = io.WriteString(w, `{"error":"private provider error"}`)
		case "redir-01":
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		default:
			if r.URL.Path == "/v1/dictation/clip" {
				_, _ = io.WriteString(w, `{"text":"heard a clip"}`)
			} else {
				_, _ = io.WriteString(w, `{"committed":"first","tentative":" next"}`)
			}
		}
	}))
	relay, err := dictation.NewRelay(cfg)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	engine := &blockingEngine{started: make(chan struct{}, 2), release: make(chan struct{})}
	close(engine.release)
	e := newTestEnv(t, func(c *Config) {
		c.Services.DictationRelay = relay
		c.Services.Dictation = dictation.New(dictation.NewLocal(dir, engine))
	})
	// The member already has a different GitHub sign-in. Never select it
	// just because it was first, or let a client choose which one to use.
	ctx := t.Context()
	signer := newSigner(t)
	if err = e.db.BindIdentity(ctx, &domain.Identity{Member: e.member.ID, Provider: "github", Subject: subject}); err != nil {
		t.Fatal(err)
	}
	dev := &domain.Device{Member: e.member.ID, Provider: "github", Subject: subject, Credential: edgeproto.DeviceKeyLine(signer.PublicKey()), Status: domain.DeviceRegistered}
	if err = e.db.RegisterDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	transport, err := e.dialWith(signer, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = transport.Close() })
	client := controlClientOn(t, transport)
	selectedServer, selectedMember := e.srv.dictationServerID(), string(e.member.ID)
	if selectedServer == "" || selectedMember == "" {
		t.Fatal("missing destination")
	}
	features := func(client *protocol.Client, local, provider bool) {
		t.Helper()
		var info protocol.ServerInfoResult
		if callErr := client.Call(protocol.MethodServerInfo, nil, &info); callErr != nil {
			t.Fatal(callErr)
		}
		wantServer := ""
		if provider {
			wantServer = selectedServer
		}
		if info.DictationServerID != wantServer {
			t.Fatal("unexpected dictation server")
		}
		wantVersion := 0
		if provider {
			wantVersion = 2
		}
		if info.DictationTermsVersion != wantVersion {
			t.Fatalf("terms version %d, want %d", info.DictationTermsVersion, wantVersion)
		}
		for feature, want := range map[string]bool{
			"dictation":                    local,
			"dictation.live":               local,
			"dictation.local":              local,
			"dictation.deepgram":           false,
			"dictation.deepgram.versioned": provider,
		} {
			if slices.Contains(info.Features, feature) != want {
				t.Fatalf("%s: want %v, got features %v", feature, want, info.Features)
			}
		}
	}
	keyClient := controlAs(t, e, e.signer)
	features(client, false, true)
	features(keyClient, false, false)
	const stream, clip = protocol.MethodDictationStream, protocol.MethodDictationTranscribe
	wav := testWAV(16000, 1, len(audioMarker))
	pcm := base64.StdEncoding.EncodeToString([]byte(audioMarker))
	refused := func(c *protocol.Client, method string, params any, code int) string {
		t.Helper()
		callErr := c.Call(method, params, nil)
		var perr *protocol.Error
		if !errors.As(callErr, &perr) || perr.Code != code {
			t.Fatalf("%s: got %v, want RPC error %d", method, callErr, code)
		}
		return perr.Message
	}
	for _, method := range []string{clip, stream} {
		msg := refused(client, method, map[string]any{"provider": "deepgram", "session": "test-001", "audio_base64": "!", "terms_version": 1}, protocol.CodeInvalidParams)
		if msg != "unsupported terms_version" {
			t.Fatalf("%s: %s", method, msg)
		}
	}
	checkSelection := func(method string, params any) {
		t.Helper()
		if got := refused(client, method, params, protocol.CodeDenied); got != "Check the selected server and account before dictating." {
			t.Fatalf("%s selection refusal: %q", method, got)
		}
		if got := refused(keyClient, method, params, protocol.CodeDenied); got != "Deepgram dictation requires a current GitHub sign-in and approved membership" {
			t.Fatalf("%s sign-in refusal: %q", method, got)
		}
	}
	for _, target := range []struct{ server, member string }{
		{"", ""}, {"", selectedMember}, {selectedServer, ""},
		{"different", selectedMember}, {selectedServer, "different"},
	} {
		checkSelection(clip, protocol.DictationTranscribeParams{
			Provider: "deepgram", TermsVersion: 2, Session: "test-001", AudioBase64: wav,
			ExpectedServerID: target.server, ExpectedMemberID: target.member,
		})
		for _, action := range []protocol.DictationStreamParams{
			{}, {Seq: 1, AudioBase64: pcm}, {Seq: 2, Final: true}, {Seq: 2, Cancel: true},
		} {
			action.Provider, action.TermsVersion, action.Session = "deepgram", 2, "test-001"
			action.ExpectedServerID, action.ExpectedMemberID = target.server, target.member
			checkSelection(stream, action)
		}
	}
	for _, version := range []any{nil, 0, 1, 3, "2", true, 2.5} {
		for _, action := range []string{"clip", "open", "chunk", "final", "cancel"} {
			request := map[string]any{"provider": "deepgram", "session": "test-001"}
			if version != nil {
				request["terms_version"] = version
			}
			method := stream
			switch action {
			case "clip":
				method = clip
				request["audio_base64"] = wav
			case "chunk":
				request["seq"] = 1
				request["audio_base64"] = pcm
			case "final", "cancel":
				request["seq"] = 1
				request[action] = true
			}
			refused(client, method, request, protocol.CodeInvalidParams)
		}
	}
	refused(client, clip, protocol.DictationTranscribeParams{AudioBase64: wav}, protocol.CodeUnavailable)
	refused(client, clip, protocol.DictationTranscribeParams{Provider: "other", AudioBase64: wav}, protocol.CodeInvalidParams)
	refused(client, clip, protocol.DictationTranscribeParams{Provider: "deepgram", TermsVersion: 2, ExpectedServerID: selectedServer, ExpectedMemberID: selectedMember, AudioBase64: wav}, protocol.CodeInvalidParams)
	refused(client, clip, protocol.DictationTranscribeParams{Provider: "deepgram", TermsVersion: 2, ExpectedServerID: selectedServer, ExpectedMemberID: selectedMember, Session: "test-001", AudioBase64: testWAV(48000, 1, 4)}, protocol.CodeInvalidParams)
	refused(client, stream, protocol.DictationStreamParams{Provider: "deepgram", TermsVersion: 2, ExpectedServerID: selectedServer, ExpectedMemberID: selectedMember, Session: "test-001", AudioBase64: "AA=="}, protocol.CodeInvalidParams)
	refused(client, stream, protocol.DictationStreamParams{Provider: "deepgram", TermsVersion: 2, ExpectedServerID: selectedServer, ExpectedMemberID: selectedMember, Session: "test-001", Seq: -1}, protocol.CodeInvalidParams)
	refused(keyClient, stream, protocol.DictationStreamParams{Provider: "deepgram", TermsVersion: 2, ExpectedServerID: selectedServer, ExpectedMemberID: selectedMember, Session: "test-001"}, protocol.CodeDenied)
	if err = os.WriteFile(filepath.Join(dir, "install.json"), []byte(`{"provider":"cpu","precision":"int8"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	features(client, true, true)
	features(keyClient, true, false)
	var result protocol.DictationTranscribeResult
	localClip := testWAV(16000, 1, 96000)
	for _, provider := range []string{"", "local"} {
		if err = client.Call(clip, protocol.DictationTranscribeParams{Provider: provider, AudioBase64: localClip, Hints: []string{"syncd"}}, &result); err != nil || result.Text != "open the syncd log" {
			t.Fatalf("local clip: %q, %v", result.Text, err)
		}
	}
	if len(calls) != 0 {
		t.Fatal("invalid or local request reached the relay")
	}
	check := func(path string, fields map[string]any) {
		t.Helper()
		m, lookupErr := e.db.LookupMembership(ctx, "github", subject)
		if lookupErr != nil || m == nil {
			t.Fatalf("lookup membership: %v", lookupErr)
		}
		fields["terms_version"] = float64(2)
		fields["subject"], fields["revision"] = subject, m.Revision
		select {
		case req := <-calls:
			if req.path != "/v1/dictation/"+path || !reflect.DeepEqual(req.body, fields) {
				t.Fatalf("unexpected relay request: %+v, want %s %+v", req, path, fields)
			}
		default:
			t.Fatalf("no %s request", path)
		}
	}
	params := map[string]any{"provider": "deepgram", "terms_version": 2, "expected_server_id": selectedServer, "expected_member_id": selectedMember, "subject": "999", "revision": "forged", "session": "test-001", "hints": []string{"private repository"}, "audio_base64": wav}
	if err = client.Call(clip, params, &result); err != nil || result.Text != "heard a clip" {
		t.Fatalf("relay clip: %q, %v", result.Text, err)
	}
	check("clip", map[string]any{"session": "test-001", "audio_base64": pcm})
	params["session"], params["audio_base64"], params["more"] = "live-001", pcm, true
	var text protocol.DictationStreamResult
	if err = client.Call(stream, params, &text); err != nil || text.Committed != "first" || text.Tentative != " next" {
		t.Fatalf("relay stream: %+v, %v", text, err)
	}
	check("stream", map[string]any{"session": "live-001", "audio_base64": pcm, "more": true})
	openStream := func(session string) protocol.DictationStreamParams {
		t.Helper()
		open := protocol.DictationStreamParams{Provider: "deepgram", TermsVersion: 2, ExpectedServerID: selectedServer, ExpectedMemberID: selectedMember, Session: session}
		if callErr := client.Call(stream, open, nil); callErr != nil {
			t.Fatal(callErr)
		}
		check("stream", map[string]any{"session": session})
		return open
	}
	audio := openStream("live-002")
	audio.Seq, audio.AudioBase64 = 1, pcm
	if err = client.Call(stream, audio, &text); err != nil {
		t.Fatal(err)
	}
	check("stream", map[string]any{"session": audio.Session, "seq": float64(1), "audio_base64": pcm})
	if err = client.Call(stream, protocol.DictationStreamParams{Provider: "deepgram", TermsVersion: 2, ExpectedServerID: selectedServer, ExpectedMemberID: selectedMember, Session: audio.Session, Seq: 2, Cancel: true}, nil); err != nil {
		t.Fatal(err)
	}
	check("stream", map[string]any{"session": audio.Session, "seq": float64(2), "cancel": true})

	final := openStream("live-003")
	final.Seq, final.Final = 1, true
	var finalText protocol.DictationStreamResult
	if err = client.Call(stream, final, &finalText); err != nil || finalText.Committed != "first" {
		t.Fatal("matching revision final failed")
	}
	check("stream", map[string]any{"session": final.Session, "seq": float64(1), "final": true})

	cancelClient := controlClientOn(t, transport)
	defer unblock()
	open := openStream("live-004")
	chunk, cancel := open, open
	chunk.Seq, chunk.AudioBase64, chunk.More = 1, pcm, true
	cancel.Seq, cancel.Cancel = 2, true
	chunkDone, cancelDone := make(chan error, 1), make(chan error, 1)
	go func() { chunkDone <- client.Call(stream, chunk, nil) }()
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("chunk did not reach relay")
	}
	check("stream", map[string]any{"session": open.Session, "seq": float64(1), "audio_base64": pcm, "more": true})
	go func() { cancelDone <- cancelClient.Call(stream, cancel, nil) }()
	select {
	case callErr := <-cancelDone:
		if callErr != nil {
			t.Fatal(callErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel waited for chunk")
	}
	check("stream", map[string]any{"session": open.Session, "seq": float64(2), "cancel": true})
	select {
	case <-chunkDone:
		t.Fatal("chunk returned before release")
	default:
	}
	unblock()
	select {
	case callErr := <-chunkDone:
		if callErr != nil {
			t.Fatal(callErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("chunk did not finish")
	}
	if len(calls) != 0 {
		t.Fatal("unexpected stream replay")
	}

	refused(client, stream, protocol.DictationStreamParams{Session: "live-001", Seq: 1, Final: true}, protocol.CodeNotFound)
	if _, err = e.db.SetMemberRole(ctx, e.member.ID, domain.RoleSuperAdmin, ""); err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct {
		params protocol.DictationStreamParams
		fields map[string]any
	}{
		{protocol.DictationStreamParams{Seq: 1, AudioBase64: pcm}, map[string]any{"seq": float64(1), "audio_base64": pcm}},
		{protocol.DictationStreamParams{Seq: 1, Final: true}, map[string]any{"seq": float64(1), "final": true}},
		{protocol.DictationStreamParams{Seq: 2, Cancel: true}, map[string]any{"seq": float64(2), "cancel": true}},
	} {
		change.params.ExpectedServerID, change.params.ExpectedMemberID = selectedServer, selectedMember
		change.params.Provider, change.params.TermsVersion, change.params.Session = "deepgram", 2, "live-001"
		if got := refused(client, stream, change.params, protocol.CodeUnavailable); got != conflict {
			t.Errorf("stream conflict: %q", got)
		}
		change.fields["session"] = change.params.Session
		check("stream", change.fields)
	}
	message := refused(client, stream, protocol.DictationStreamParams{Provider: "deepgram", TermsVersion: 2, ExpectedServerID: selectedServer, ExpectedMemberID: selectedMember, Session: "busy-001"}, protocol.CodeUnavailable)
	if message != conflict {
		t.Errorf("stream conflict: %q", message)
	}
	check("stream", map[string]any{"session": "busy-001"})
	for _, session := range []string{"quota-01", "error-01", "empty-01", "redir-01"} {
		code := protocol.CodeUnavailable
		if session == "quota-01" {
			code = protocol.CodeDenied
		}
		message := refused(client, clip, protocol.DictationTranscribeParams{Provider: "deepgram", TermsVersion: 2, ExpectedServerID: selectedServer, ExpectedMemberID: selectedMember, Session: session, AudioBase64: wav}, code)
		if (session == "quota-01" && message != quota) || strings.Contains(message, "private") || strings.Contains(message, cfg.URL) {
			t.Errorf("%s: %v", session, message)
		}
		check("clip", map[string]any{"session": session, "audio_base64": pcm})
	}
	_, other := addMember(t, e, "Bob", domain.RoleViewer, false)
	raw, _ := json.Marshal(params)
	deny := func(member domain.MemberID) {
		t.Helper()
		conn := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: member, device: dev.ID})
		info, err := e.srv.serverInfo(conn, member, nil)
		if err != nil || info.(protocol.ServerInfoResult).DictationTermsVersion != 0 || slices.Contains(info.(protocol.ServerInfoResult).Features, protocol.FeatureDictationDeepgram) {
			t.Fatalf("unexpected provider availability or info error: %v", err)
		}
		if _, perr := e.srv.dispatch(conn, member, stream, raw); perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("mismatched or revoked device: %v", perr)
		}
	}
	deny(other.ID)
	if err = e.db.RevokeDevice(ctx, dev.ID, dev.Status); err != nil {
		t.Fatal(err)
	}
	deny(e.member.ID)
	if len(calls) != 0 {
		t.Fatal("followed a redirect or relayed an unauthorized request")
	}
}

func TestDictationRelayRequiresPrivateMutualTLS(t *testing.T) {
	var requests atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{"committed":"","tentative":""}`)
	})
	cfg := relayConfig(t, handler)
	for _, url := range []string{"", "http://server", "https://user@server", "https://server/foo", "https://server/?q=1", "https://server#fragment"} {
		bad := cfg
		bad.URL = url
		if _, err := dictation.NewRelay(bad); err == nil {
			t.Errorf("accepted relay URL %q", url)
		}
	}
	refuse := func(bad dictation.RelayConfig) {
		t.Helper()
		r, err := dictation.NewRelay(bad)
		if err != nil {
			t.Fatal(err)
		}
		_, err = r.Stream(t.Context(), dictation.RelayAccount{Subject: "42", Revision: "current"}, protocol.DictationStreamParams{Provider: "deepgram", TermsVersion: 2, Session: "live-001"}, []byte{1, 2})
		if err == nil || strings.Contains(err.Error(), bad.URL) || requests.Load() != 0 {
			t.Fatalf("insecure connection: requests=%d, err=%v", requests.Load(), err)
		}
	}
	bad := cfg
	bad.CAFile = cfg.CertFile
	refuse(bad)
	for _, config := range []*tls.Config{{MinVersion: tls.VersionTLS13}, {MaxVersion: tls.VersionTLS12, ClientAuth: tls.RequireAnyClientCert}} {
		s := httptest.NewUnstartedServer(handler)
		s.TLS = config
		s.StartTLS()
		t.Cleanup(s.Close)
		// httptest uses the same localhost certificate on each server.
		bad = cfg
		bad.URL = s.URL
		refuse(bad)
	}
	if err := os.Chmod(cfg.KeyFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := dictation.NewRelay(cfg); err == nil {
		t.Fatal("accepted a world-readable controller key")
	}
}

func TestDictationClipScheduling(t *testing.T) {
	started := make(chan struct{}, 2)
	resume := make(chan struct{})
	relay, err := dictation.NewRelay(relayConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		select {
		case <-resume:
			_, _ = io.WriteString(w, `{"text":"ok"}`)
		case <-r.Context().Done():
		}
	})))
	if err != nil {
		t.Fatal(err)
	}
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	e := newTestEnv(t, func(c *Config) { c.Services.DictationRelay = relay })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	member := e.member.ID
	signer := newSigner(t)
	dev := &domain.Device{Member: member, Provider: "github", Subject: "123456789", Credential: edgeproto.DeviceKeyLine(signer.PublicKey()), Status: domain.DeviceRegistered}
	if err := e.db.BindIdentity(ctx, &domain.Identity{Member: member, Provider: dev.Provider, Subject: dev.Subject}); err != nil {
		t.Fatal(err)
	}
	if err := e.db.RegisterDevice(ctx, dev); err != nil {
		t.Fatal(err)
	}
	id := connIdentity{member: member, device: dev.ID, direct: true}
	var frames atomic.Int32
	ctx = context.WithValue(ctx, frameReleaseKey{}, func(int) {
		frames.Add(1)
		if reserveRelayClip(member) == nil {
			releaseRelayClip(member)
			t.Error("expected an active clip at frame release")
		}
	})
	call := func(c context.Context, identity connIdentity, session string) *protocol.Error {
		raw, _ := json.Marshal(protocol.DictationTranscribeParams{Provider: "deepgram", TermsVersion: 2, ExpectedServerID: e.srv.dictationServerID(), ExpectedMemberID: string(member), Session: session, AudioBase64: testWAV(16000, 1, 4)})
		_, err := e.srv.dictationTranscribe(context.WithValue(c, connIdentityKey{}, identity), member, raw)
		return err
	}
	denied := func(c context.Context, identity connIdentity) {
		t.Helper()
		if err := call(c, identity, "test-001"); err == nil || err.Code != protocol.CodeDenied {
			t.Fatalf("expected denial, got %v", err)
		}
	}
	connector := id
	connector.connector = "connector"
	denied(ctx, connector)
	denied(context.WithValue(ctx, assistantCallKey{}, true), id)
	blocked, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan *protocol.Error, 1)
	go func() { done <- call(blocked, id, "test-002") }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("early return: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	busy := func() {
		t.Helper()
		if err := call(ctx, id, "test-003"); err == nil || err.Code != protocol.CodeUnavailable || frames.Load() != 1 {
			t.Fatalf("expected busy before frame release, got %v, frames %d", err, frames.Load())
		}
	}
	busy()
	for i := 1; i < maxRelayClips; i++ {
		other := domain.MemberID(fmt.Sprintf("other-%d", i))
		if err := reserveRelayClip(other); err != nil {
			t.Fatal(err)
		}
		defer releaseRelayClip(other)
	}
	stop()
	if err := <-done; err == nil {
		t.Fatal("expected cancellation")
	}
	if err := reserveRelayClip("another"); err != nil {
		t.Fatal(err)
	}
	busy()
	releaseRelayClip("another")
	unblock()
	if err := call(ctx, id, "test-004"); err != nil {
		t.Fatal(err)
	}
	expireLease(t, e, signer)
	denied(ctx, id)
}
