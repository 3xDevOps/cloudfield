package edgeproto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func validMessages(t *testing.T) []Message {
	t.Helper()
	signer := seedSigner(t, 1)
	sig, err := SignEnrollment(signer, testOrigin, testNonce(1))
	if err != nil {
		t.Fatal(err)
	}
	conn := NewConnID()
	exp := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	return []Message{
		Challenge{Version: Version, Nonce: testNonce(1), Origin: testOrigin},
		Hello{Version: Version, HostKey: signer.PublicKey().Marshal(), Signature: sig, AgentVersion: "v0.0.0-test", Name: "devbox"},
		Hello{Version: Version, HostKey: signer.PublicKey().Marshal(), Signature: sig, Name: "devbox", AccessPolicy: PolicyAccount},
		Hello{Version: Version, HostKey: signer.PublicKey().Marshal(), Signature: sig, Name: "devbox", AccessPolicy: PolicyApprovedDevices},
		Ready{ServerID: ServerID(signer.PublicKey()), State: StateUnclaimed, EdgeKey: edgeKey(1).Public().(ed25519.PublicKey)},
		Ready{ServerID: ServerID(signer.PublicKey()), State: StateClaimed, EdgeKey: edgeKey(1).Public().(ed25519.PublicKey)},
		Ready{ServerID: ServerID(signer.PublicKey()), State: StateClaimed, EdgeKey: edgeKey(1).Public().(ed25519.PublicKey),
			RegionalRelays: []string{"https://relay.example", "https://relay2.example:8443"}},
		Ready{ServerID: ServerID(signer.PublicKey()), State: StateUnclaimed, EdgeKey: edgeKey(1).Public().(ed25519.PublicKey), ConfirmsClaims: true},
		Open{ConnID: conn, Ticket: NewToken(), Kind: KindSSH, Grant: "payload.sig", ClientAddr: "192.0.2.1:5555"},
		Open{ConnID: conn, Ticket: NewToken(), Kind: KindClaim, Grant: "payload.sig"},
		Open{ConnID: conn, Ticket: NewToken(), Kind: KindHTTP},
		Open{ConnID: conn, Ticket: NewToken(), Kind: KindSSH, Grant: "payload.sig", RegionalRelay: "https://relay.example", RegionalPass: "payload.sig"},
		OpenResult{ConnID: conn},
		OpenResult{ConnID: conn, Error: "device is pending approval: run aether device approve fake"},
		Claimed{ConnID: conn, Owner: Principal{Type: PrincipalAccount, Provider: ProviderGitHub, Subject: "1001"}},
		Claimed{ConnID: conn, Owner: Principal{Type: PrincipalAccount, Provider: ProviderGitHub, Subject: "1001"}, Confirm: true},
		ClaimResult{ConnID: conn, Owner: Principal{Type: PrincipalAccount, Provider: ProviderGitHub, Subject: "1001"}},
		ClaimResult{ConnID: conn, Owner: Principal{Type: PrincipalAccount, Provider: ProviderGitHub, Subject: "1001"},
			Error: "ownership report refused: server is already claimed"},
		OwnerTransferred{ID: conn, Owner: Principal{Type: PrincipalAccount, Provider: ProviderGitHub, Subject: "1002"}},
		OwnerTransferResult{ID: conn, Owner: Principal{Type: PrincipalAccount, Provider: ProviderGitHub, Subject: "1002"}},
		OwnerTransferResult{ID: conn, Owner: Principal{Type: PrincipalAccount, Provider: ProviderGitHub, Subject: "1002"},
			Error: "ownership report refused: account is blocked by this edge's operator"},
		Ownerless{},
		Directory{Entries: []DirectoryEntry{
			{Kind: EntryMember, Provider: ProviderGitHub, Subject: "1001", Role: "admin"},
			{Kind: EntryInvitation, Email: "new@example.com", Role: "viewer", ExpiresAt: exp},
		}},
		Directory{},
		DeviceRevoked{DeviceID: "dev-fake-1"},
		DeviceRevoked{DeviceID: "dev-fake-1", DeviceKey: DeviceKeyLine(signer.PublicKey()), RevokedAt: exp, Account: Account{Provider: ProviderGitHub, Subject: "1001"}},
		DeviceSignOutApplied{DeviceKey: DeviceKeyLine(signer.PublicKey()), RevokedAt: exp},
		AccountDeleted{Provider: ProviderGitHub, Subject: "1001"},
		AccountDeletionApplied{Provider: ProviderGitHub, Subject: "1001"},
		Unenroll{},
		Drain{},
		Drain{RetryAfterMS: 3000, JitterMS: 5000},
		Home{},
		Home{RegionalRelay: "https://relay.example"},
		ConnClosed{ConnID: conn},
		ConnClosed{ConnID: conn, Error: "dial https://relay.example: connection refused"},
		CloseConn{ConnID: conn},
		Carried{Conns: []CarriedConn{}},
		Carried{Conns: []CarriedConn{{ConnID: conn}, {ConnID: NewConnID()}}},
		// More than an edge holds for one server today: a server still reads it.
		Carried{Conns: slices.Repeat([]CarriedConn{{ConnID: conn}}, MaxSSHConnsPerServer+1)},
		Ping{},
		Pong{},
		Signing{},
	}
}

func TestControlRoundTrip(t *testing.T) {
	for _, m := range validMessages(t) {
		data, err := EncodeControl(m)
		if err != nil {
			t.Fatalf("EncodeControl(%T) = %v", m, err)
		}
		if !bytes.HasPrefix(data, []byte(`{"type":"`+m.controlType()+`"`)) || !json.Valid(data) {
			t.Fatalf("EncodeControl(%T) = %s", m, data)
		}
		got, err := DecodeControl(data)
		if err != nil {
			t.Fatalf("DecodeControl(%s) = %v", data, err)
		}
		if reflect.TypeOf(got) != reflect.TypeOf(m) {
			t.Fatalf("DecodeControl(%s) = %T, want %T", data, got, m)
		}
		if d, ok := m.(Directory); ok && len(d.Entries) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, m) {
			t.Fatalf("round trip of %T = %+v, want %+v", m, got, m)
		}
	}
}

func TestControlEnvelope(t *testing.T) {
	data, err := EncodeControl(Ping{})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"type":"ping"}` {
		t.Fatalf("EncodeControl(Ping) = %s", data)
	}
	data, err = EncodeControl(DeviceRevoked{DeviceID: "dev-fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"type":"device_revoked","device_id":"dev-fake-1"}` {
		t.Fatalf("EncodeControl(DeviceRevoked) = %s", data)
	}
	// A drain without a hint is the message edges sent before the hint.
	if data, err = EncodeControl(Drain{}); err != nil || string(data) != `{"type":"drain"}` {
		t.Fatalf("EncodeControl(Drain) = %s, %v", data, err)
	}
	// A report that asks for no answer is the message servers sent before
	// Confirm.
	claimed := Claimed{ConnID: "84535b44d88d7b5ddcfbe645e6053415", Owner: Principal{Type: PrincipalAccount, Provider: ProviderGitHub, Subject: "1001"}}
	want := `{"type":"claimed","conn_id":"84535b44d88d7b5ddcfbe645e6053415","owner":{"type":"account","provider":"github","subject":"1001"}}`
	if data, err = EncodeControl(claimed); err != nil || string(data) != want {
		t.Fatalf("EncodeControl(Claimed) = %s, %v", data, err)
	}
}

func TestDecodeControlRefusals(t *testing.T) {
	conn := NewConnID()
	hostKey := seedSigner(t, 1).PublicKey().Marshal()
	tests := []struct {
		name    string
		data    string
		unknown bool
	}{
		{"not json", `{"type":`, false},
		{"no type", `{"conn_id":"x"}`, true},
		{"unknown type", `{"type":"teleport"}`, true},
		{"short nonce", `{"type":"challenge","version":1,"nonce":"AAAA","origin":"https://edge.example"}`, false},
		{"non-canonical origin", `{"type":"challenge","version":1,"nonce":"` + b64(testNonce(1)) + `","origin":"https://EDGE.example/"}`, false},
		{"hello with garbage key", `{"type":"hello","version":1,"host_key":"AAAA","signature":"AAAA"}`, false},
		{"ready with short edge key", `{"type":"ready","server_id":"wqc4lsjvzdzrwq3k5dabdtajwj","state":"claimed","edge_key":"AAAA"}`, false},
		{"ready with unknown state", `{"type":"ready","server_id":"wqc4lsjvzdzrwq3k5dabdtajwj","state":"owned","edge_key":"` + b64(edgeKey(1).Public().(ed25519.PublicKey)) + `"}`, false},
		{"open with path in conn id", `{"type":"open","conn_id":"../../v1/connect/x","ticket":"` + NewToken() + `","kind":"ssh","grant":"a.b"}`, false},
		{"ssh open without grant", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"ssh"}`, false},
		{"open with bad ticket", `{"type":"open","conn_id":"` + conn + `","ticket":"short","kind":"ssh","grant":"a.b"}`, false},
		{"open with log-injecting address", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"ssh","grant":"a.b","client_addr":"1.2.3.4:5\nforged log line"}`, false},
		{"open of unknown kind", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"admin","grant":"a.b"}`, false},
		{"claim open without grant", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"claim"}`, false},
		{"http open with a grant", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"http","grant":"a.b"}`, false},
		{"http open without a ticket", `{"type":"open","conn_id":"` + conn + `","kind":"http"}`, false},
		{"hello with unknown policy", `{"type":"hello","version":1,"host_key":"` + b64(hostKey) + `","signature":"AAAA","access_policy":"anyone"}`, false},
		{"web open, a kind no longer carried", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"web"}`, false},
		{"result with escape in error", `{"type":"open_result","conn_id":"` + conn + `","error":"\u001b[2J"}`, false},
		{"claim, which the edge no longer sends", `{"type":"claim","id":"` + conn + `","code":"wqc4lsjvabcdefghijklmnopqr-abcdefghijklmnop","grant":"a.b"}`, true},
		{"claim result in an early draft's shape", `{"type":"claim_result","id":"` + conn + `"}`, false},
		{"claimed without owner", `{"type":"claimed","conn_id":"` + conn + `","owner":{}}`, false},
		{"claimed without conn id", `{"type":"claimed","owner":{"type":"account","provider":"github","subject":"1"}}`, false},
		{"claimed by a team", `{"type":"claimed","conn_id":"` + conn + `","owner":{"type":"team","provider":"github","subject":"1"}}`, false},
		{"transferred to a team", `{"type":"owner_transferred","id":"` + conn + `","owner":{"type":"team"}}`, false},
		{"transferred to nobody", `{"type":"owner_transferred","id":"` + conn + `","owner":{"type":"account"}}`, false},
		{"transfer without id", `{"type":"owner_transferred","owner":{"type":"account","provider":"github","subject":"1"}}`, false},
		{"transfer with path in id", `{"type":"owner_transferred","id":"../` + conn[3:] + `","owner":{"type":"account","provider":"github","subject":"1"}}`, false},
		{"transfer result without id", `{"type":"owner_transfer_result","owner":{"type":"account","provider":"github","subject":"1"}}`, false},
		{"account deleted without subject", `{"type":"account_deleted","provider":"github"}`, false},
		{"account deleted with unknown provider", `{"type":"account_deleted","provider":"gitlab","subject":"1"}`, false},
		{"account deleted for google", `{"type":"account_deleted","provider":"google","subject":"1"}`, false},
		{"directory with a google member", `{"type":"directory","entries":[{"kind":"member","provider":"google","subject":"1","role":"admin"}]}`, false},
		{"deletion applied without subject", `{"type":"account_deletion_applied","provider":"github"}`, false},
		{"transfer result for nobody", `{"type":"owner_transfer_result","id":"` + conn + `","owner":{"type":"account"}}`, false},
		{"transfer result with escape in error", `{"type":"owner_transfer_result","id":"` + conn + `","owner":{"type":"account","provider":"github","subject":"1"},"error":"\u001b[2J"}`, false},
		{"claim result without conn id", `{"type":"claim_result","owner":{"type":"account","provider":"github","subject":"1"}}`, false},
		{"claim result for a team", `{"type":"claim_result","conn_id":"` + conn + `","owner":{"type":"team","provider":"github","subject":"1"}}`, false},
		{"claim result with escape in error", `{"type":"claim_result","conn_id":"` + conn + `","owner":{"type":"account","provider":"github","subject":"1"},"error":"\u001b[2J"}`, false},
		{"directory with bad entry", `{"type":"directory","entries":[{"kind":"member","provider":"github","role":"admin"}]}`, false},
		{"device revoked without id", `{"type":"device_revoked"}`, false},
		{"device revoked with a key and no time", `{"type":"device_revoked","device_id":"dev-1","device_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8"}`, false},
		{"device revoked with a key and a zero time", `{"type":"device_revoked","device_id":"dev-1","device_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8","revoked_at":"0001-01-01T00:00:00Z"}`, false},
		{"device revoked with a key and a time before 1970", `{"type":"device_revoked","device_id":"dev-1","device_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8","revoked_at":"1969-12-31T23:59:59Z"}`, false},
		{"device revoked with a key and a time after 2262", `{"type":"device_revoked","device_id":"dev-1","device_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8","revoked_at":"2263-01-01T00:00:00Z"}`, false},
		{"device revoked with a key and a time in year 9999", `{"type":"device_revoked","device_id":"dev-1","device_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8","revoked_at":"9999-12-31T23:59:59Z"}`, false},
		{"device revoked with a time and no key", `{"type":"device_revoked","device_id":"dev-1","revoked_at":"2027-01-01T00:00:00Z"}`, false},
		{"device revoked with an rsa key", `{"type":"device_revoked","device_id":"dev-1","device_key":"ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAAAgQC","revoked_at":"2027-01-01T00:00:00Z"}`, false},
		{"device revoked with escape in key", `{"type":"device_revoked","device_id":"dev-1","device_key":"\u001b[2J","revoked_at":"2027-01-01T00:00:00Z"}`, false},
		{"device revoked with a key and a time and no account", `{"type":"device_revoked","device_id":"dev-1","device_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8","revoked_at":"2027-01-01T00:00:00Z"}`, false},
		{"device revoked with an account and no key", `{"type":"device_revoked","device_id":"dev-1","account":{"provider":"github","subject":"1001"}}`, false},
		{"device revoked with an account of an unknown provider", `{"type":"device_revoked","device_id":"dev-1","device_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8","revoked_at":"2027-01-01T00:00:00Z","account":{"provider":"gitlab","subject":"1001"}}`, false},
		{"device revoked with an account without subject", `{"type":"device_revoked","device_id":"dev-1","device_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8","revoked_at":"2027-01-01T00:00:00Z","account":{"provider":"github"}}`, false},
		{"sign-out applied without key", `{"type":"device_sign_out_applied","revoked_at":"2027-01-01T00:00:00Z"}`, false},
		{"sign-out applied without time", `{"type":"device_sign_out_applied","device_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8"}`, false},
		{"sign-out applied with a time after 2262", `{"type":"device_sign_out_applied","device_key":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8","revoked_at":"2263-01-01T00:00:00Z"}`, false},
		{"open naming a relay without a pass", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"ssh","grant":"a.b","regional_relay":"https://relay.example"}`, false},
		{"open with a pass and no relay", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"ssh","grant":"a.b","regional_pass":"a.b"}`, false},
		{"open naming a relay with its default port", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"ssh","grant":"a.b","regional_relay":"https://relay.example:443","regional_pass":"a.b"}`, false},
		{"open naming a relay by a path", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"ssh","grant":"a.b","regional_relay":"https://relay.example/x","regional_pass":"a.b"}`, false},
		{"open with an oversize pass", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"ssh","grant":"a.b","regional_relay":"https://relay.example","regional_pass":"` + strings.Repeat("a", MaxGrantSize+1) + `"}`, false},
		{"claim open naming a relay", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"claim","grant":"a.b","regional_relay":"https://relay.example","regional_pass":"a.b"}`, false},
		{"http open naming a relay", `{"type":"open","conn_id":"` + conn + `","ticket":"` + NewToken() + `","kind":"http","regional_relay":"https://relay.example","regional_pass":"a.b"}`, false},
		{"conn closed with path in conn id", `{"type":"conn_closed","conn_id":"../` + conn[3:] + `"}`, false},
		{"conn closed with escape in error", `{"type":"conn_closed","conn_id":"` + conn + `","error":"\u001b[2J"}`, false},
		{"close conn without conn id", `{"type":"close_conn"}`, false},
		{"carried with a bad conn id", `{"type":"carried","conns":[{"conn_id":"x"}]}`, false},
	}
	for _, tt := range tests {
		_, err := DecodeControl([]byte(tt.data))
		if err == nil {
			t.Errorf("%s: DecodeControl accepted it", tt.name)
			continue
		}
		if errors.Is(err, ErrUnknownMessage) != tt.unknown {
			t.Errorf("%s: DecodeControl = %v, unknown type %v", tt.name, err, tt.unknown)
		}
	}
}

func TestControlSizeLimits(t *testing.T) {
	big := []byte(`{"type":"ping","pad":"` + strings.Repeat("a", MaxControlMessageSize) + `"}`)
	if _, err := DecodeControl(big); err == nil {
		t.Fatal("DecodeControl accepted an oversize message")
	}

	entries := make([]DirectoryEntry, MaxDirectoryEntries+1)
	for i := range entries {
		entries[i] = DirectoryEntry{Kind: EntryMember, Provider: ProviderGitHub, Subject: "1", Role: "admin"}
	}
	if _, err := EncodeControl(Directory{Entries: entries}); err == nil {
		t.Fatal("EncodeControl accepted too many directory entries")
	}

	long := strings.Repeat("x", maxShortText)
	for i := range entries {
		entries[i].Subject = long
	}
	if _, err := EncodeControl(Directory{Entries: entries[:MaxDirectoryEntries]}); err != nil {
		t.Fatalf("largest directory does not encode: %v", err)
	}
}

func TestEncodeControlValidates(t *testing.T) {
	if _, err := EncodeControl(Open{ConnID: NewConnID(), Ticket: NewToken(), Kind: KindSSH}); err == nil {
		t.Fatal("EncodeControl sent an ssh open without a grant")
	}
	if _, err := EncodeControl(Claimed{ConnID: NewConnID(), Owner: Principal{Type: PrincipalTeam}}); err == nil {
		t.Fatal("EncodeControl sent a claim by a team")
	}
}

// A server that predates access policies sends no access_policy; its
// hello decodes, and the policy it stands for is the stricter one.
func TestHelloWithoutPolicy(t *testing.T) {
	signer := seedSigner(t, 1)
	data := `{"type":"hello","version":1,"host_key":"` + b64(signer.PublicKey().Marshal()) + `","signature":"AAAA","name":"devbox"}`
	m, err := DecodeControl([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseAccessPolicy(string(m.(Hello).AccessPolicy))
	if err != nil || p != PolicyApprovedDevices {
		t.Fatalf("policy of a hello without one = %q, %v; want %q", p, err, PolicyApprovedDevices)
	}
}

func b64(b []byte) string {
	data, _ := json.Marshal(b)
	return strings.Trim(string(data), `"`)
}

// TestDecodesVersion1Fixtures decodes control messages as builds speaking
// protocol version 1 send them. Every later build must keep decoding them
// to the same values: an edge accepts the servers of the previous version,
// and a server the edges of the previous version. A fixture may carry a
// member this build does not know, which it ignores; unknown_type is a
// message type it does not know, which a reader skips.
func TestDecodesVersion1Fixtures(t *testing.T) {
	const conn = "84535b44d88d7b5ddcfbe645e6053415"
	account := func(subject string) Principal {
		return Principal{Type: PrincipalAccount, Provider: ProviderGitHub, Subject: subject}
	}
	hello := Hello{Version: 1, HostKey: unb64(t, "AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8"),
		Signature:    unb64(t, "AAAAC3NzaC1lZDI1NTE5AAAAQAr+l1EewoxI2CWsih4ooJYBCv6geC+TUnQv7ztyto9FL/JTiIUc6J9ik4XCjDkVueYu9iV2IrOKJfC6n/Y4tAc="),
		AgentVersion: "v0.0.0-test", Name: "devbox"}
	retiring := Notice{State: NoticeRetiring, Origin: "https://edge.example", Replacement: "https://edge2.example", Date: "2027-03-01"}
	retired := Notice{State: NoticeRetired, Origin: "https://edge0.example", Replacement: "https://edge2.example"}
	noticesSig := unb64(t, "9JFPavmgDE0LBmPZeYz/awFOEt7P2tAKDOpdS6ByqXeEl1Phe8+HTyUD//YXMVkyo7FLdICZwVFvuNAN9odSCw==")
	withNonce := hello
	withNonce.NoticeNonce = bytes.Repeat([]byte{2}, NonceSize)
	want := map[string]Message{
		"account_deleted":          AccountDeleted{Provider: ProviderGitHub, Subject: "1001"},
		"account_deletion_applied": AccountDeletionApplied{Provider: ProviderGitHub, Subject: "1001"},
		"challenge":                Challenge{Version: 1, Nonce: bytes.Repeat([]byte{1}, 32), Origin: "https://edge.example"},
		"claimed":                  Claimed{ConnID: conn, Owner: account("1001")},
		"claimed_confirm":          Claimed{ConnID: conn, Owner: account("1001"), Confirm: true},
		"claim_result":             ClaimResult{ConnID: conn, Owner: account("1001")},
		"claim_result_error":       ClaimResult{ConnID: conn, Owner: account("1001"), Error: "ownership report refused: server is already claimed"},
		"device_revoked":           DeviceRevoked{DeviceID: "dev-fake-1"},
		"device_revoked_key_unknown_fields": DeviceRevoked{DeviceID: "dev-fake-1", DeviceKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8",
			RevokedAt: time.Date(2027, 1, 1, 0, 0, 0, 123456789, time.UTC), Account: Account{Provider: ProviderGitHub, Subject: "1001"}},
		"device_sign_out_applied": DeviceSignOutApplied{DeviceKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM7MFQfcHd1ylZUcKQiI8JWtuQRNG3PWlubfBl1oO9T8",
			RevokedAt: time.Date(2027, 1, 1, 0, 0, 0, 123456789, time.UTC)},
		"directory": Directory{Entries: []DirectoryEntry{
			{Kind: "member", Provider: ProviderGitHub, Subject: "1001", Role: "admin"},
			{Kind: "invitation", Email: "new@example.com", Role: "viewer", ExpiresAt: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)},
		}},
		"drain":                           Drain{},
		"drain_hint":                      Drain{RetryAfterMS: 3000, JitterMS: 5000},
		"drain_unknown_fields":            Drain{RetryAfterMS: 3000, JitterMS: 5000},
		"drain_out_of_range":              Drain{RetryAfterMS: -1, JitterMS: 99999999999999},
		"hello":                           hello,
		"hello_unknown_fields":            hello,
		"hello_notice_nonce":              withNonce,
		"hello_bad_notice_nonce":          hello,
		"hello_notice_nonce_not_a_string": hello,
		"home":                            Home{RegionalRelay: "https://relay.example"},
		"home_edge":                       Home{},
		"conn_closed":                     ConnClosed{ConnID: conn},
		"conn_closed_error":               ConnClosed{ConnID: conn, Error: "dial https://relay.example/v1/relay/conn/" + conn + ": 503 Service Unavailable"},
		"close_conn":                      CloseConn{ConnID: conn},
		"carried":                         Carried{Conns: []CarriedConn{{ConnID: conn}}},
		"carried_empty":                   Carried{Conns: []CarriedConn{}},
		"carried_unknown_fields":          Carried{Conns: []CarriedConn{{ConnID: conn}}},
		"open_regional": Open{ConnID: conn, Ticket: "S2-Wb5bWULbHSO81DjrP99AnnrLlBv2KKS_-qolTRqI", Kind: "ssh", Grant: "payload.sig", ClientAddr: "192.0.2.1:5555",
			RegionalRelay: "https://relay.example", RegionalPass: "payload.sig"},
		"open":                  Open{ConnID: conn, Ticket: "S2-Wb5bWULbHSO81DjrP99AnnrLlBv2KKS_-qolTRqI", Kind: "ssh", Grant: "payload.sig", ClientAddr: "192.0.2.1:5555"},
		"open_result":           OpenResult{ConnID: conn},
		"owner_transfer_result": OwnerTransferResult{ID: conn, Owner: account("1002")},
		"owner_transferred":     OwnerTransferred{ID: conn, Owner: account("1002")},
		"ownerless":             Ownerless{},
		"ping":                  Ping{},
		"pong":                  Pong{},
		"ready":                 Ready{ServerID: "7ozstx3hvprfzhna3cakjwhdnw", State: StateUnclaimed, EdgeKey: unb64(t, "zswVB9wd3XKVlRwpCIjwla25BE0bc9aW5t8GXWg71Pw=")},
		"ready_notices": Ready{ServerID: "7ozstx3hvprfzhna3cakjwhdnw", State: StateClaimed, EdgeKey: unb64(t, "zswVB9wd3XKVlRwpCIjwla25BE0bc9aW5t8GXWg71Pw="),
			RelayOrigins: []string{"https://edge.example", "https://edge2.example"}, Notices: Notices{Sent: []Notice{retiring, retired}}, NoticesSignature: noticesSig},
		"ready_bad_notices": Ready{ServerID: "7ozstx3hvprfzhna3cakjwhdnw", State: StateClaimed, EdgeKey: unb64(t, "zswVB9wd3XKVlRwpCIjwla25BE0bc9aW5t8GXWg71Pw="),
			Notices: Notices{Err: errors.New("edgeproto: notice 1 is not an object")}, NoticesSignature: noticesSig},
		"ready_bad_notices_signature": Ready{ServerID: "7ozstx3hvprfzhna3cakjwhdnw", State: StateClaimed, EdgeKey: unb64(t, "zswVB9wd3XKVlRwpCIjwla25BE0bc9aW5t8GXWg71Pw="),
			Notices: Notices{Sent: []Notice{{State: NoticeRetiring, Origin: "https://edge.example", Replacement: "https://edge2.example"}}}},
		"ready_notices_signature_not_a_string": Ready{ServerID: "7ozstx3hvprfzhna3cakjwhdnw", State: StateClaimed, EdgeKey: unb64(t, "zswVB9wd3XKVlRwpCIjwla25BE0bc9aW5t8GXWg71Pw="),
			Notices: Notices{Sent: []Notice{{State: NoticeRetiring, Origin: "https://edge.example", Replacement: "https://edge2.example"}}}},
		"ready_notices_not_a_list": Ready{ServerID: "7ozstx3hvprfzhna3cakjwhdnw", State: StateClaimed, EdgeKey: unb64(t, "zswVB9wd3XKVlRwpCIjwla25BE0bc9aW5t8GXWg71Pw="),
			Notices: Notices{Err: errors.New("edgeproto: the notices are not a list")}, NoticesSignature: []byte("sig")},
		"ready_regional_relays": Ready{ServerID: "7ozstx3hvprfzhna3cakjwhdnw", State: StateClaimed, EdgeKey: unb64(t, "zswVB9wd3XKVlRwpCIjwla25BE0bc9aW5t8GXWg71Pw="),
			RegionalRelays: []string{"https://relay.example", "https://relay2.example:8443"}},
		"ready_confirms_claims": Ready{ServerID: "7ozstx3hvprfzhna3cakjwhdnw", State: StateUnclaimed, EdgeKey: unb64(t, "zswVB9wd3XKVlRwpCIjwla25BE0bc9aW5t8GXWg71Pw="),
			ConfirmsClaims: true},
		"ready_sign_frames": Ready{ServerID: "7ozstx3hvprfzhna3cakjwhdnw", State: StateClaimed, EdgeKey: unb64(t, "zswVB9wd3XKVlRwpCIjwla25BE0bc9aW5t8GXWg71Pw="),
			SignFrames: true},
		"signing":  Signing{},
		"unenroll": Unenroll{},
	}
	files, err := filepath.Glob("testdata/v1/*.json")
	if err != nil || len(files) != len(want)+1 {
		t.Fatalf("fixtures %v, %v: want one per message in the table plus unknown_type", files, err)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		got, err := DecodeControl(bytes.TrimSpace(data))
		if name == "unknown_type" {
			if !errors.Is(err, ErrUnknownMessage) {
				t.Errorf("%s: DecodeControl = %v, want ErrUnknownMessage", f, err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, want[name]) {
			t.Errorf("%s: DecodeControl = %#v, %v, want %#v", f, got, err, want[name])
		}
	}
}

func unb64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestReadyKeepsUsableRelayOrigins decodes a ready whose relay_origins a
// later edge might send: more entries than MaxRelayOrigins and forms this
// build does not accept. The ready is accepted, with the canonical
// origins, MaxRelayOrigins at most.
func TestReadyKeepsUsableRelayOrigins(t *testing.T) {
	var sent []string
	for i := range MaxRelayOrigins + 4 {
		sent = append(sent, fmt.Sprintf("https://edge%d.example.test", i))
	}
	sent = append([]string{"https://EDGE.example.test", "edge.example.test", "https://edge.example.test/path"}, sent...)
	data, err := json.Marshal(map[string]any{"type": "ready", "server_id": "7ozstx3hvprfzhna3cakjwhdnw", "state": StateClaimed,
		"edge_key": edgeKey(1).Public(), "relay_origins": sent})
	if err != nil {
		t.Fatal(err)
	}
	m, err := DecodeControl(data)
	if err != nil {
		t.Fatalf("ready with unusable relay origins refused: %v", err)
	}
	if got := m.(Ready).RelayOrigins; !slices.Equal(got, sent[3:3+MaxRelayOrigins]) {
		t.Fatalf("relay origins kept %v, want the first %d canonical ones", got, MaxRelayOrigins)
	}
}

// TestReadyTellsUnusableOriginsFromNone checks that a ready whose relay
// origins are all unusable decodes with an empty list, and one without
// the member with none, so a server tells the two apart.
func TestReadyTellsUnusableOriginsFromNone(t *testing.T) {
	for _, tc := range []struct {
		origins any
		wantNil bool
	}{{nil, true}, {[]string{}, true}, {[]string{"edge.example.test", "https://EDGE.example.test"}, false}} {
		fields := map[string]any{"type": "ready", "server_id": "7ozstx3hvprfzhna3cakjwhdnw", "state": StateClaimed, "edge_key": edgeKey(1).Public()}
		if tc.origins != nil {
			fields["relay_origins"] = tc.origins
		}
		data, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		m, err := DecodeControl(data)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.(Ready).RelayOrigins; (got == nil) != tc.wantNil || len(got) != 0 {
			t.Errorf("relay_origins %v: decoded %#v, want nil %v and empty", tc.origins, got, tc.wantNil)
		}
	}
}

// TestReadyKeepsUsableRegionalRelays decodes a ready whose regional_relays
// a later edge might send: more entries than MaxRegionalRelays and forms
// that are not canonical. The ready is accepted, with the canonical
// origins, MaxRegionalRelays at most.
func TestReadyKeepsUsableRegionalRelays(t *testing.T) {
	var sent []string
	for i := range MaxRegionalRelays + 4 {
		sent = append(sent, fmt.Sprintf("https://relay%d.example.test", i))
	}
	sent = append([]string{"https://relay.example.test:443", "https://RELAY.example.test", "relay.example.test", "https://relay.example.test/v1",
		"http://relay.example.test"}, sent...)
	data, err := json.Marshal(map[string]any{"type": "ready", "server_id": "7ozstx3hvprfzhna3cakjwhdnw", "state": StateClaimed,
		"edge_key": edgeKey(1).Public(), "regional_relays": sent})
	if err != nil {
		t.Fatal(err)
	}
	m, err := DecodeControl(data)
	if err != nil {
		t.Fatalf("ready with unusable regional relays refused: %v", err)
	}
	if got := m.(Ready).RegionalRelays; !slices.Equal(got, sent[5:5+MaxRegionalRelays]) {
		t.Fatalf("regional relays kept %v, want the first %d canonical ones", got, MaxRegionalRelays)
	}
}
