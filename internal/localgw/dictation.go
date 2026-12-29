package localgw

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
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
	member := wireFields(f["member"], "id")
	return selection(f["dictation_server_id"], member["id"], f["dictation_terms_version"])
}

func dictationUnavailable() *protocol.Error {
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: "Deepgram dictation not configured"}
}

func (b *sshBackend) selectedDictation(raw json.RawMessage) (*dictationBinding, *protocol.Error) {
	f := wireFields(raw, "provider", "terms_version", "expected_server_id", "expected_member_id")
	var provider string
	if f == nil || (f["provider"] != nil && json.Unmarshal(f["provider"], &provider) != nil) {
		return nil, dictationUnavailable()
	}
	if provider == "" || provider == protocol.DictationLocal {
		return nil, nil
	}
	pair := selection(f["expected_server_id"], f["expected_member_id"], f["terms_version"])
	b.mu.Lock()
	defer b.mu.Unlock()
	if pair.server == "" || b.binding == nil || b.binding.pair != pair || b.binding.conn != b.conn {
		return nil, dictationUnavailable()
	}
	return b.binding, nil
}

func (b *sshBackend) currentBinding(conn *cli.Conn, binding *dictationBinding) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conn == conn && b.binding == binding && binding.conn == conn
}
