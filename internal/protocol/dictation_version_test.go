package protocol

import (
	"encoding/json"
	"testing"
)

func TestDictationVersionFields(t *testing.T) {
	for _, tc := range []struct {
		value any
		key   string
		want  string
	}{
		{ServerInfoResult{}, "dictation_terms_version", ""},
		{ServerInfoResult{DictationTermsVersion: DictationTermsVersion}, "dictation_terms_version", "2"},
		{DictationTranscribeParams{}, "terms_version", ""},
		{DictationStreamParams{Provider: DictationLocal}, "terms_version", ""},
		{DictationTranscribeParams{Provider: DictationDeepgram, TermsVersion: 2}, "terms_version", "2"},
		{DictationStreamParams{Provider: DictationDeepgram, TermsVersion: 2, Cancel: true}, "terms_version", "2"},
	} {
		data, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		if got := string(fields[tc.key]); got != tc.want {
			t.Errorf("%T %s = %q, want %q", tc.value, tc.key, got, tc.want)
		}
	}
}
