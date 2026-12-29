package protocol

import (
	"encoding/json"
	"testing"
)

func TestDictationChoiceFields(t *testing.T) {
	for _, tc := range []struct {
		value          any
		server, member string
		binding        bool
	}{
		{ServerInfoResult{DictationServerID: "server"}, "server", "", false},
		{GatewayCapabilities{DictationBinding: true}, "", "", true},
		{DictationTranscribeParams{ExpectedServerID: "server", ExpectedMemberID: "member"}, "server", "member", false},
		{DictationStreamParams{ExpectedServerID: "server", ExpectedMemberID: "member"}, "server", "member", false},
		{DictationTranscribeParams{Provider: DictationLocal}, "", "", false},
		{DictationStreamParams{Provider: DictationLocal}, "", "", false},
		{ServerInfoResult{}, "", "", false},
	} {
		b, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(b, &fields); err != nil {
			t.Fatal(err)
		}
		serverField := "expected_server_id"
		if _, ok := tc.value.(ServerInfoResult); ok {
			serverField = "dictation_server_id"
		}
		for name, want := range map[string]any{serverField: tc.server, "expected_member_id": tc.member, "dictation_binding": tc.binding} {
			got, ok := fields[name]
			if want == "" || want == false {
				if ok {
					t.Errorf("%T included %s", tc.value, name)
				}
			} else if got != want {
				t.Errorf("%T unexpected %s", tc.value, name)
			}
		}
	}
}
