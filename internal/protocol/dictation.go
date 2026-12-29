package protocol

import "time"

// MethodDictationTranscribe turns one recorded clip into text.
// No connector may call it.
const MethodDictationTranscribe = "dictation.transcribe"

// DictationTimeout bounds one clip once its turn comes: starting the
// engine, which loads the model, and transcribing. Gateways wait for it
// plus their own allowance.
const DictationTimeout = 3 * time.Minute

// FeatureDictation marks a server that offers dictation.
const FeatureDictation = "dictation"

// MethodDictationStream turns speech into text while it is spoken: the
// dashboard sends audio as it records and gets the text so far. No
// connector may call it.
const MethodDictationStream = "dictation.stream"

// FeatureDictationLive marks a server that offers dictation.stream.
const FeatureDictationLive = "dictation.live"

// Before these features, all dictation was local. An omitted provider
// still means local, even on a server offering only Deepgram.
const (
	FeatureDictationLocal    = "dictation.local"
	FeatureDictationDeepgram = "dictation.deepgram.versioned"
	DictationTermsVersion    = 2
	DictationLocal           = "local"
	DictationDeepgram        = "deepgram"
)

// DictationTranscribeParams carries a base64 WAV: RIFF, PCM 16-bit
// little-endian, mono, 16000 Hz, at most 120 s. Deepgram requires a
// Session as for streaming. Only local dictation uses spelling hints.
type DictationTranscribeParams struct {
	ExpectedServerID string   `json:"expected_server_id,omitempty"`
	ExpectedMemberID string   `json:"expected_member_id,omitempty"`
	TermsVersion     int      `json:"terms_version,omitempty"`
	Provider         string   `json:"provider,omitempty"`
	Session          string   `json:"session,omitempty"`
	AudioBase64      string   `json:"audio_base64"`
	Hints            []string `json:"hints,omitempty"`
}

type DictationTranscribeResult struct {
	Text string `json:"text"`
}

// DictationStreamParams is one call of a live dictation. Session names the
// dictation: 8 to 64 characters of A-Z, a-z, 0-9, _ and -. Seq 0 opens it,
// each later call carries the previous seq plus 1, and a repeat of the last
// seq gets the same answer without adding its audio again, until Final or
// Cancel ends the dictation. AudioBase64 is raw PCM, 16-bit little-endian,
// mono, 16000 Hz, with no WAV header: the samples that follow those already
// sent, at most 44000 bytes (1.375 s) decoded, so the request line stays
// under the server's 64 KiB frame. More stores the audio and answers with
// the text the server already had; Final decodes the rest and ends the
// dictation; Cancel ends it with no text. Hints, as in
// DictationTranscribeParams, are read at seq 0 only. A client using
// Deepgram must set Provider on every call, including final and cancel.
type DictationStreamParams struct {
	ExpectedServerID string   `json:"expected_server_id,omitempty"`
	ExpectedMemberID string   `json:"expected_member_id,omitempty"`
	TermsVersion     int      `json:"terms_version,omitempty"`
	Provider         string   `json:"provider,omitempty"`
	Session          string   `json:"session"`
	Seq              int      `json:"seq"`
	AudioBase64      string   `json:"audio_base64,omitempty"`
	More             bool     `json:"more,omitempty"`
	Final            bool     `json:"final,omitempty"`
	Cancel           bool     `json:"cancel,omitempty"`
	Hints            []string `json:"hints,omitempty"`
}

// DictationStreamResult is the text so far, hints applied. Committed will
// not change any more; Tentative, the text after the last cut, may.
type DictationStreamResult struct {
	Committed string `json:"committed"`
	Tentative string `json:"tentative"`
}
