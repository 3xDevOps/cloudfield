package quota

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
)

// Two logins of one member are read with their own tokens and cached apart,
// and an added Console login reports that it has no usage windows.
func TestReadLoginKeepsTwoLoginsOfOneMemberApart(t *testing.T) {
	homes, member := fixtureHomes(t, `{"claudeAiOauth":{"accessToken":"test-access-default","expiresAt":4102444800000,"scopes":["user:inference"]}}`, ``)
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	sub, console := domain.LoginID("lgn-sub0000000"), domain.LoginID("lgn-console000")
	for id, identity := range map[domain.LoginID]memberhome.LoginIdentity{sub: {Kind: memberhome.LoginSubscription}, console: {Kind: memberhome.LoginConsole}} {
		dir, addErr := logins.Add(member, "claude", id)
		if addErr != nil {
			t.Fatal(addErr)
		}
		if id == sub {
			if err = os.WriteFile(filepath.Join(dir, memberhome.LoginCredentials), []byte(`{"claudeAiOauth":{"accessToken":"test-access-two","expiresAt":4102444800000,"scopes":["user:inference"]}}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err = logins.Settle(member, "claude", id, identity); err != nil {
			t.Fatal(err)
		}
	}
	oldTransport := usageHTTPClient.Transport
	usageHTTPClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		used := map[string]string{"Bearer test-access-default": "96", "Bearer test-access-two": "10"}[req.Header.Get("Authorization")]
		return fixtureResponse(`{"five_hour":{"utilization":` + used + `,"resets_at":"2100-01-01T00:00:00Z"}}`), nil
	})
	t.Cleanup(func() { usageHTTPClient.Transport = oldTransport })

	service := New(homes, logins)
	ctx := context.Background()
	def, err := service.Read(ctx, member, false)
	if err != nil {
		t.Fatal(err)
	}
	two, err := service.ReadLogin(ctx, domain.Account{Member: member, Login: sub}, false)
	if err != nil {
		t.Fatal(err)
	}
	if def[0].Windows[0].UsedPercent != 96 || two[0].Windows[0].UsedPercent != 10 {
		t.Fatalf("default %v, added %v; want 96 and 10", def[0].Windows, two[0].Windows)
	}
	if two[1].Provider != "codex" || two[1].Status != "unsupported" {
		t.Fatalf("added login's Codex row = %+v; want unsupported", two[1])
	}
	per, err := service.ReadLogin(ctx, domain.Account{Member: member, Login: console}, false)
	if err != nil || per[0].Status != "unsupported" || !strings.Contains(per[0].Error, "billed by the API") {
		t.Fatalf("Console login = %+v, %v; want unsupported, billed by the API", per, err)
	}
	if _, err := New(homes, nil).ReadLogin(ctx, domain.Account{Member: member, Login: sub}, false); err == nil {
		t.Fatal("ReadLogin without logins configured succeeded")
	}
}

func TestNamedCodexUsage(t *testing.T) {
	homes, member := fixtureHomes(t, "", "")
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	service := New(homes, logins)
	var calls atomic.Int32
	old := usageHTTPClient.Transport
	usageHTTPClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		id := req.Header.Get("ChatGPT-Account-Id")
		if req.URL.String() != codexUsageEndpoint || req.Header.Get("Authorization") != "Bearer invented-"+id || id != "a" && id != "b" {
			return nil, errors.New("wrong fake usage credentials")
		}
		return fixtureResponse(`{"plan_type":"` + id + `","rate_limit":{"primary_window":{"used_percent":30,"limit_window_seconds":1800}}}`), nil
	})
	t.Cleanup(func() { usageHTTPClient.Transport = old })
	for _, name := range []string{"a", "b", "key"} {
		id := domain.LoginID("lgn-" + name)
		dir, err := logins.Add(member, "codex", id)
		if err != nil {
			t.Fatal(err)
		}
		data := `{"tokens":{"account_id":"` + name + `","access_token":"invented-` + name + `","refresh_token":"invented"}}`
		if name == "key" {
			data = `{"OPENAI_API_KEY":"invented"}`
		}
		file := filepath.Join(dir, ".codex", "auth.json")
		if err = os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		identity, err := logins.Inspect(member, "codex", id)
		if err != nil {
			t.Fatal(err)
		}
		if err = logins.Settle(member, "codex", id, identity); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			rows, err := service.ReadLogin(t.Context(), domain.Account{Member: member, Login: id}, false)
			if err != nil || len(rows) != 2 || rows[0].Status != "unsupported" {
				t.Fatalf("read %s: %v", name, err)
			}
			if name == "key" && rows[1].Status != "unsupported" || name != "key" && rows[1].Plan != name {
				t.Fatalf("wrong usage row for %s: %s", name, rows[1].Status)
			}
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != data {
			t.Fatal("usage modified auth.json")
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("usage calls %d", calls.Load())
	}
}
