package localgw

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type dictationPair struct{ server, member string }

type dictationBinding struct {
	conn *cli.Conn
	pair dictationPair
}

// Read exact wire names. A map alone would discard duplicate fields, and
// struct decoding accepts case aliases (including Unicode folds).
func wireFields(raw json.RawMessage, names ...string) map[string]json.RawMessage {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, _ := d.Token(); tok != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for d.More() {
		tok, err := d.Token()
		name, ok := tok.(string)
		if err != nil || !ok || fields[name] != nil {
			return nil
		}
		for _, canonical := range names {
			if name != canonical && strings.EqualFold(name, canonical) {
				return nil
			}
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return nil
		}
		fields[name] = v
	}
	return fields
}

func selection(server, member, terms json.RawMessage) dictationPair {
	var p dictationPair
	var version int
	if json.Unmarshal(server, &p.server) != nil || json.Unmarshal(member, &p.member) != nil ||
		strings.TrimSpace(p.server) == "" || strings.TrimSpace(p.member) == "" ||
		json.Unmarshal(terms, &version) != nil || version != protocol.DictationTermsVersion {
		return dictationPair{}
	}
	return p
}

func infoSelection(raw json.RawMessage) dictationPair {
	f := wireFields(raw, "dictation_server_id", "dictation_terms_version", "member")
	if f == nil {
		return dictationPair{}
	}
	member := wireFields(f["member"], "id", "role", "pending")
	var role domain.Role
	if json.Unmarshal(member["role"], &role) != nil || !role.Valid() || (member["pending"] != nil && string(member["pending"]) != "false") {
		return dictationPair{}
	}
	return selection(f["dictation_server_id"], member["id"], f["dictation_terms_version"])
}

func dictationUnavailable() *protocol.Error {
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: "Deepgram dictation not configured"}
}

func (b *sshBackend) selectedDictation(method string, raw json.RawMessage) (*dictationRequest, *protocol.Error) {
	f := wireFields(raw, "provider", "terms_version", "expected_server_id", "expected_member_id")
	var provider string
	if f == nil || (f["provider"] != nil && json.Unmarshal(f["provider"], &provider) != nil) {
		return nil, dictationUnavailable()
	}
	if provider == "" || provider == protocol.DictationLocal {
		return nil, nil
	}
	pair := selection(f["expected_server_id"], f["expected_member_id"], f["terms_version"])
	cancel := false
	if method == protocol.MethodDictationStream {
		for name := range f {
			if strings.EqualFold(name, "cancel") {
				if name != "cancel" || json.Unmarshal(f[name], &cancel) != nil {
					return nil, dictationUnavailable()
				}
			}
		}
	}
	if cancel {
		var p protocol.DictationStreamParams
		if len(f) != 7 || f["session"] == nil || f["seq"] == nil || string(f["seq"]) == "null" || json.Unmarshal(raw, &p) != nil || p.Seq < 0 || !sessionName.MatchString(p.Session) {
			return nil, dictationUnavailable()
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if provider != protocol.DictationDeepgram || pair.server == "" || b.binding == nil || b.conn == nil || b.binding.conn != b.conn {
		return nil, dictationUnavailable()
	}
	if b.binding.pair != pair {
		err := dictationUnavailable()
		if b.infoPending == 0 {
			err.Message = "Check the selected server and account before dictating."
		}
		return nil, err
	}
	if !cancel && b.infoPending != 0 {
		return nil, dictationUnavailable()
	}
	return &dictationRequest{b.binding, cancel, b.infoPending != 0}, nil
}

var sessionName = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

type dictationRequest struct {
	binding         *dictationBinding
	cancel, pending bool
}

func (b *sshBackend) currentBinding(conn *cli.Conn, r *dictationRequest, sending bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != conn || b.binding != r.binding || r.binding.conn != conn {
		return false
	}
	if sending && r.cancel {
		r.pending = r.pending || b.infoPending != 0
		return true
	}
	return !r.pending && b.infoPending == 0
}

// Overlapping reads must agree before any new selection becomes current.
func (b *sshBackend) recordInfo(conn *cli.Conn, generation uint64, pair dictationPair) {
	b.mu.Lock()
	defer b.mu.Unlock()
	next := dictationBinding{conn, pair}
	if conn == nil || conn != b.conn || generation != b.infoGeneration || pair.server == "" || (b.infoCandidate != nil && *b.infoCandidate != next) {
		b.infoInvalid = true
		b.binding = nil
		return
	}
	if b.binding != nil && *b.binding != next {
		b.binding = nil
	}
	b.infoCandidate = &next
}

func (b *sshBackend) finishInfo() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.infoPending--
	if b.infoPending == 0 {
		if !b.infoInvalid && b.infoCandidate != nil && b.infoCandidate.conn == b.conn && b.binding == nil {
			b.binding = b.infoCandidate
		}
		b.infoCandidate = nil
	}
}
