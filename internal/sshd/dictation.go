package sshd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/cloudfield-ai/cloudfield/internal/dictation"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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

func (s *Server) dictationInstalled() bool {
	return s.cfg.Services.Dictation != nil && s.cfg.Services.Dictation.Installed()
}

func (s *Server) dictationTranscribe(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Dictation
	if svc == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "dictation service not configured"}
	}
	p, perr := decodeParams[protocol.DictationTranscribeParams](raw)
	if perr != nil {
		return nil, perr
	}
	if limit := base64.StdEncoding.EncodedLen(dictation.MaxWAVBytes); len(p.AudioBase64) > limit {
		return nil, invalidParams(fmt.Sprintf("audio_base64 is %d bytes; a 120 s 16 kHz mono PCM16 WAV is at most %d in base64", len(p.AudioBase64), limit))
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
	text, err := svc.Transcribe(ctx, member, wav, p.Hints)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.DictationTranscribeResult{Text: text}, nil
}

func (s *Server) dictationStream(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Dictation
	if svc == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "dictation service not configured"}
	}
	p, perr := decodeParams[protocol.DictationStreamParams](raw)
	if perr != nil {
		return nil, perr
	}
	if !dictationSession.MatchString(p.Session) {
		return nil, invalidParams(fmt.Sprintf("session is %d bytes; a dictation session is 8 to 64 characters of A-Z, a-z, 0-9, _ and -", len(p.Session)))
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
	res, err := svc.Stream(ctx, member, p, pcm)
	if err != nil {
		return nil, rpcError(err)
	}
	return res, nil
}
