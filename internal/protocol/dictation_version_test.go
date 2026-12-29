package protocol

import (
	"encoding/json"
	"os"
	"slices"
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

func TestDictationVersionFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/dictation-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Gateway GatewayCapabilities `json:"gateway_capabilities"`
		Info    ServerInfoResult    `json:"server_info"`
		Clip    DictationTranscribeParams
		Stream  []DictationStreamParams
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fixture.Info.Features, FeatureDictationDeepgram) || fixture.Info.DictationTermsVersion != DictationTermsVersion {
		t.Fatal("unexpected dictation capability")
	}
	if fixture.Gateway.Gateway != "local" || !fixture.Gateway.DictationBinding ||
		!slices.Contains(fixture.Gateway.Methods, MethodDictationStream) ||
		!slices.Contains(fixture.Gateway.Methods, MethodDictationTranscribe) {
		t.Fatal("unexpected gateway capabilities")
	}
	checkDestination := func(server, member string) {
		t.Helper()
		if server == "" || member == "" || server != fixture.Info.DictationServerID || member != fixture.Info.Member.ID {
			t.Fatal("unexpected dictation destination")
		}
	}
	checkDestination(fixture.Clip.ExpectedServerID, fixture.Clip.ExpectedMemberID)
	if fixture.Clip.Provider != DictationDeepgram || fixture.Clip.TermsVersion != DictationTermsVersion {
		t.Fatal("unexpected clip choice")
	}
	if len(fixture.Stream) != 5 || !fixture.Stream[2].Final || !fixture.Stream[4].Cancel {
		t.Fatal("incomplete stream fixture")
	}
	for i, p := range fixture.Stream {
		checkDestination(p.ExpectedServerID, p.ExpectedMemberID)
		if p.Provider != DictationDeepgram || p.TermsVersion != DictationTermsVersion {
			t.Errorf("stream packet %d has an unexpected choice", i)
		}
	}
}
