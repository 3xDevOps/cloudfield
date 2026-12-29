package sshd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/dictation"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// DictationService is the seam for server-side dictation. Satisfied by
// *dictation.Service.
type DictationService interface {
	Installed() bool
	Transcribe(ctx context.Context, member domain.MemberID, wav []byte, hints []string) (string, error)
	Stream(ctx context.Context, member domain.MemberID, p protocol.DictationStreamParams, pcm []byte) (protocol.DictationStreamResult, error)
}

// dictationEnvelope bounds the rest of a dictation request line: the
// JSON-RPC envelope and 200 hints of 80 bytes, escaped.
const dictationEnvelope = 128 << 10

var dictationSession = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

func init() {
	registerGuarded(protocol.MethodDictationTranscribe, permissions.View, nil, (*Server).dictationTranscribe)
	registerGuarded(protocol.MethodDictationStream, permissions.View, nil, (*Server).dictationStream)
}

func (s *Server) dictationServerID() string {
	if s.hostKey == nil {
		return ""
	}
	return edgeproto.ServerID(s.hostKey.PublicKey())
}

func matchesDictationChoice(server string, member domain.MemberID, expectedServer, expectedMember string) bool {
	return server != "" && member != "" && server == expectedServer && string(member) == expectedMember
}

// dictationAccount returns nil for local transcription. Choose on every
// call, never from a previous request, an installed engine or a fallback.
func (s *Server) dictationAccount(ctx context.Context, member domain.MemberID, provider, session, expectedServer, expectedMember string, termsVersion int, stream bool) (*dictation.RelayAccount, *protocol.Error) {
	if (stream || provider == protocol.DictationDeepgram) && !dictationSession.MatchString(session) {
		return nil, invalidParams(fmt.Sprintf("session is %d bytes; a dictation session is 8 to 64 characters of A-Z, a-z, 0-9, _ and -", len(session)))
	}
	switch provider {
	case "", protocol.DictationLocal:
		if s.cfg.Services.Dictation == nil {
			return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "dictation service not configured"}
		}
		return nil, nil
	case protocol.DictationDeepgram:
		if s.cfg.Services.DictationRelay == nil {
			return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "Deepgram dictation not configured"}
		}
	default:
		return nil, invalidParams("dictation provider must be local or deepgram")
	}

	if termsVersion != protocol.DictationTermsVersion {
		return nil, invalidParams("unsupported terms_version")
	}
	account, perr := s.dictationRelayAccount(ctx, member)
	if perr != nil {
		return nil, perr
	}
	if !matchesDictationChoice(s.dictationServerID(), member, expectedServer, expectedMember) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "Check the selected server and account before dictating."}
	}
	return account, nil
}

func dictationDenied() *protocol.Error {
	return &protocol.Error{Code: protocol.CodeDenied, Message: "Deepgram dictation requires a current GitHub sign-in and approved membership"}
}

func (s *Server) dictationRelayAccount(ctx context.Context, member domain.MemberID) (*dictation.RelayAccount, *protocol.Error) {
	// A member can have several sign-ins. Only the account that authenticated
	// this device can be charged, and only while it still belongs to the
	// caller. Read the owner and revision together, even on final and cancel.
	denied := dictationDenied()
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if id.member != member || id.device == "" || id.connector != "" || fromAssistant(ctx) {
		return nil, denied
	}
	ids, err := s.identityStore()
	members, ok := s.cfg.Store.(store.MembershipStore)
	if err != nil || !ok {
		return nil, denied
	}
	dev, err := ids.GetDevice(ctx, id.device)
	if err != nil || dev == nil || dev.Member != member || deviceRefusal(dev) != nil || (id.direct && leaseRunOut(dev)) ||
		dev.Provider != edgeproto.ProviderGitHub || !operator.ValidGitHubSubject(dev.Subject) {
		return nil, denied
	}
	found, err := members.LookupMembership(ctx, dev.Provider, dev.Subject)
	if err != nil || found == nil || found.Member != member || found.Revision == "" {
		return nil, denied
	}
	return &dictation.RelayAccount{Subject: dev.Subject, Revision: found.Revision}, nil
}

// Relay clips share one process budget across connections and servers.
// Allow the same number of outstanding clips as the local engine and queue.
const maxRelayClips = 5

var relayClips = struct {
	sync.Mutex
	active map[domain.MemberID]bool
}{active: make(map[domain.MemberID]bool)}

func reserveRelayClip(member domain.MemberID) *protocol.Error {
	relayClips.Lock()
	defer relayClips.Unlock()
	if relayClips.active[member] {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "dictation is busy: you already have a dictation transcribing or queued; wait for it to finish"}
	}
	if len(relayClips.active) >= maxRelayClips {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "dictation is busy; try again"}
	}
	relayClips.active[member] = true
	return nil
}

func releaseRelayClip(member domain.MemberID) {
	relayClips.Lock()
	delete(relayClips.active, member)
	relayClips.Unlock()
}

func (s *Server) dictationTranscribe(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.DictationTranscribeParams](raw)
	if perr != nil {
		return nil, perr
	}
	account, perr := s.dictationAccount(ctx, member, p.Provider, p.Session, p.ExpectedServerID, p.ExpectedMemberID, p.TermsVersion, false)
	if perr != nil {
		return nil, perr
	}
	if limit := base64.StdEncoding.EncodedLen(dictation.MaxWAVBytes); len(p.AudioBase64) > limit {
		return nil, invalidParams(fmt.Sprintf("audio_base64 is %d bytes; a 120 s 16 kHz mono PCM16 WAV is at most %d in base64", len(p.AudioBase64), limit))
	}
	if account != nil {
		if err := reserveRelayClip(member); err != nil {
			return nil, err
		}
		defer releaseRelayClip(member)
	}
	wav, err := base64.StdEncoding.DecodeString(p.AudioBase64)
	if err != nil {
		return nil, invalidParams("audio_base64 is not standard base64: " + err.Error())
	}
	// Only a line no larger than a clip's gives its slot up, so a huge id
	// or other padding keeps the usual frame handling.
	if release, ok := ctx.Value(frameReleaseKey{}).(func(int)); ok {
		release(base64.StdEncoding.EncodedLen(dictation.MaxWAVBytes) + dictationEnvelope)
	}
	var text string
	if account != nil {
		text, err = s.cfg.Services.DictationRelay.Transcribe(ctx, *account, p.Session, p.TermsVersion, wav)
	} else {
		text, err = s.cfg.Services.Dictation.Transcribe(ctx, member, wav, p.Hints)
	}
	if err != nil {
		return nil, rpcError(err)
	}
	if perr = s.checkDictationReply(ctx, member, account); perr != nil {
		return nil, perr
	}
	return protocol.DictationTranscribeResult{Text: text}, nil
}

func (s *Server) dictationStream(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.DictationStreamParams](raw)
	if perr != nil {
		return nil, perr
	}
	account, perr := s.dictationAccount(ctx, member, p.Provider, p.Session, p.ExpectedServerID, p.ExpectedMemberID, p.TermsVersion, true)
	if perr != nil {
		return nil, perr
	}
	limit := base64.StdEncoding.EncodedLen(dictation.MaxChunkBytes)
	if len(p.AudioBase64) > limit {
		return nil, invalidParams(fmt.Sprintf("audio_base64 is %d bytes; %d bytes of audio, the most one call carries, is %d in base64", len(p.AudioBase64), dictation.MaxChunkBytes, limit))
	}
	pcm, err := base64.StdEncoding.DecodeString(p.AudioBase64)
	if err != nil {
		return nil, invalidParams("audio_base64 is not standard base64: " + err.Error())
	}
	// A seq 0 with many hints can pass the small frame and then wait for
	// the engine to start.
	if release, ok := ctx.Value(frameReleaseKey{}).(func(int)); ok {
		release(limit + dictationEnvelope)
	}
	var res protocol.DictationStreamResult
	if account != nil {
		p.ExpectedServerID, p.ExpectedMemberID = "", ""
		res, err = s.cfg.Services.DictationRelay.Stream(ctx, *account, p, pcm)
	} else {
		res, err = s.cfg.Services.Dictation.Stream(ctx, member, p, pcm)
	}
	if err != nil {
		return nil, rpcError(err)
	}
	if perr = s.checkDictationReply(ctx, member, account); perr != nil {
		return nil, perr
	}
	return res, nil
}

func (s *Server) checkDictationReply(ctx context.Context, member domain.MemberID, initial *dictation.RelayAccount) *protocol.Error {
	if initial == nil {
		return nil
	}
	current, perr := s.dictationRelayAccount(ctx, member)
	if perr != nil {
		return perr
	}
	if current == nil || *current != *initial {
		return dictationDenied()
	}
	return nil
}
