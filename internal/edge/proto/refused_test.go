package edgeproto

import (
	"strings"
	"testing"
)

// A banner is structured only by its first line, and only when no field
// could drive the terminal its prose is printed to.
func TestParseRefusedBanner(t *testing.T) {
	r := &Refused{Kind: RefusedDeviceRevoked, Device: "laptop"}
	for _, ok := range []*Refused{
		{Kind: RefusedDevicePending, ApprovalCode: "ABCD-EFGH"},
		{Kind: RefusedDevicePending, DeviceID: "dev-7k2m9q4xbd"},
		{Kind: RefusedDevicePending, DeviceID: "01hzy3v8k2m9q4xbd7n5p6r0st"},
	} {
		if _, structured := ParseRefusedBanner(ok.Banner()); !structured {
			t.Errorf("ParseRefusedBanner(%q) is unstructured", ok.Banner())
		}
	}
	if got, ok := ParseRefusedBanner(r.Banner()); !ok || *got != *r {
		t.Fatalf("ParseRefusedBanner(%q) = %+v, %v", r.Banner(), got, ok)
	}
	for _, banner := range []string{
		r.Error() + "\n",
		"note\n" + r.Banner(),
		(&Refused{Kind: RefusedDeviceRevoked, Device: "laptop\x1b[2J"}).Banner(),
		refusedBanner + "{}\n",
		(&Refused{Kind: RefusedDevicePending, ApprovalCode: "ABCD-EFGH; sudo touch /tmp/x;#"}).Banner(),
		(&Refused{Kind: RefusedDevicePending, ApprovalCode: "abcd-efgh"}).Banner(),
		(&Refused{Kind: RefusedDevicePending, DeviceID: "dev-7k2m9q4xbd; sudo touch /tmp/x;#"}).Banner(),
		(&Refused{Kind: RefusedDevicePending, DeviceID: "$(touch /tmp/x)"}).Banner(),
	} {
		if got, ok := ParseRefusedBanner(banner); ok {
			t.Errorf("ParseRefusedBanner(%q) = %+v, want unstructured", banner, got)
		}
	}
}

// The commands in a refusal's prose: a person types the client's at their
// computer, so it says cloudfield; the server's runs on a host whose
// release may predate cloudfield-server (v0.8.7-beta.15), so it says
// aether-server.
func TestRefusedPromptsNameTheCommands(t *testing.T) {
	for _, tt := range []struct {
		r    Refused
		want []string
	}{
		{Refused{Kind: RefusedDevicePending, Device: "laptop", Account: "github account octo", DeviceID: "dev-7k2m9q4xbd"},
			[]string{"\n  cloudfield device approve dev-7k2m9q4xbd\n", "\n  sudo aether-server device review"}},
		{Refused{Kind: RefusedDevicePending, Device: "laptop", Account: "github account octo", ApprovalCode: "ABCD-EFGH"},
			[]string{"\n  cloudfield device approve ABCD-EFGH\n", "\n  sudo aether-server device approve ABCD-EFGH"}},
		{Refused{Kind: RefusedTooManyWaiting, Account: "github account octo", Waiting: 8},
			[]string{"\n  cloudfield device list\n", "\n  sudo aether-server device review"}},
	} {
		got := tt.r.Error()
		for _, want := range tt.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s refusal %q lacks %q", tt.r.Kind, got, want)
			}
		}
		if strings.Contains(got, "aether device") {
			t.Errorf("%s refusal %q names the client as aether", tt.r.Kind, got)
		}
	}
}
