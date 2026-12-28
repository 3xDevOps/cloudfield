package hostproto

import (
	"strings"
	"testing"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

const testServerID = "abcdefghijklmnopqrstuvwxyz"

func TestJoinCodeRoundTrip(t *testing.T) {
	t.Parallel()
	code, err := NewJoinCode(testServerID)
	if err != nil {
		t.Fatalf("NewJoinCode: %v", err)
	}
	normalized, serverID, err := ParseJoinCode("  " + strings.ToUpper(code) + "\n")
	if err != nil || normalized != code || serverID != testServerID {
		t.Fatalf("ParseJoinCode = %q, %q, %v; want %q for %q", normalized, serverID, err, code, testServerID)
	}
	if HashJoinCode(normalized) == normalized || HashJoinCode(normalized) != HashJoinCode(code) {
		t.Fatal("HashJoinCode does not hash the normalized code")
	}
	other, err := NewJoinCode(testServerID)
	if err != nil || other == code {
		t.Fatalf("a second code = %q, %v; want a different one", other, err)
	}
	if _, err = NewJoinCode("short"); err == nil {
		t.Fatal("NewJoinCode took an invalid server id")
	}
	for _, bad := range []string{"", testServerID, code + "a", code[:len(code)-1], strings.Replace(code, "-", ":", 1)} {
		if _, _, err = ParseJoinCode(bad); err == nil || !strings.Contains(err.Error(), "host join-code") {
			t.Errorf("ParseJoinCode(%q) = %v; want a refusal that names the command", bad, err)
		}
	}
}

func TestParseUser(t *testing.T) {
	t.Parallel()
	code, err := NewJoinCode(testServerID)
	if err != nil {
		t.Fatal(err)
	}
	user, serverID, err := JoinUser(" " + strings.ToUpper(code))
	if err != nil || user != "host-join:"+code || serverID != testServerID {
		t.Fatalf("JoinUser = %q, %q, %v", user, serverID, err)
	}
	if _, _, err = JoinUser("nonsense"); err == nil {
		t.Fatal("JoinUser took a malformed code")
	}
	account := edgeproto.Principal{Type: edgeproto.PrincipalAccount, Provider: "github", Subject: "42"}
	claim, _, err := edgeproto.ClaimUser(code, account)
	if err != nil {
		t.Fatal(err)
	}
	for user, want := range map[string]UserKind{
		"host":                               UserHostLink,
		user:                                 UserHostJoin,
		"host-join:":                         UserHostInvalid,
		"host-join:" + strings.ToUpper(code): UserHostInvalid,
		"host-join:" + code + ":more":        UserHostInvalid,
		"host-join:" + code + " ":            UserHostInvalid,
		"":                                   UserMember,
		"cloudfield":                         UserMember,
		"Host":                               UserMember,
		"host ":                              UserMember,
		"host:" + code:                       UserMember,
		"hostess":                            UserMember,
		"invite:abcdef":                      UserMember,
		claim:                                UserMember,
	} {
		kind, got := ParseUser(user)
		if kind != want || (got != "") != (want == UserHostJoin) || (want == UserHostJoin && got != code) {
			t.Errorf("ParseUser(%q) = %d, %q; want kind %d", user, kind, got, want)
		}
	}
}

func TestCheckVersion(t *testing.T) {
	t.Parallel()
	if err := CheckVersion(MinVersion - 1); err == nil {
		t.Error("a peer below the minimum was accepted")
	}
	for _, v := range []int{MinVersion, Version, Version + 1} {
		if err := CheckVersion(v); err != nil {
			t.Errorf("CheckVersion(%d) = %v", v, err)
		}
	}
}
