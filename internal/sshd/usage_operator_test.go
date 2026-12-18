package sshd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// An operator's file that turns usage reads off answers account.usage
// itself, before the server's reader is asked; a file that leaves them on
// passes the same call to the reader.
func TestAccountUsageUnderAnOperatorsFile(t *testing.T) {
	for _, tc := range []struct {
		name, settings string
		off            bool
	}{
		{name: "off", settings: `{"usage_reads":"off"}`, off: true},
		{name: "left on", settings: `{}`},
		{name: "another setting only", settings: `{"added_logins":"keys_only"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := `{"seq":1,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{},"settings":` + tc.settings + `}`
			if err := os.WriteFile(filepath.Join(dir, "operator.last.json"), []byte(file), 0o600); err != nil {
				t.Fatal(err)
			}
			policy, err := operator.Open(filepath.Join(dir, "operator.json"), dir)
			if err != nil {
				t.Fatal(err)
			}
			e := newTestEnv(t, func(c *Config) { c.Operator = policy })
			reader := &usageReaderStub{providers: usageProviderFixture()}
			installUsageStub(e, reader)
			result, perr := dispatchUsage(t, e, e.member.ID, nil)
			if tc.off {
				if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "set by your operator") || reader.Calls() != 0 {
					t.Fatalf("account.usage = %+v, reader asked %d times; want it denied as set by the operator and the reader never asked", perr, reader.Calls())
				}
				return
			}
			if perr != nil || len(result.Providers) != 1 || reader.Calls() != 1 {
				t.Fatalf("account.usage = %+v, %+v, reader asked %d times; want the reader's one provider", result, perr, reader.Calls())
			}
		})
	}
}
