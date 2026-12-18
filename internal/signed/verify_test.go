package signed

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
)

func TestVerify(t *testing.T) {
	priv := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	pub := priv.Public().(ed25519.PublicKey)
	sign := func(kind, body string) string {
		sig := ed25519.Sign(priv, []byte("cloudfield-"+kind+"-v1\x00"+body))
		enc := base64.RawURLEncoding
		return enc.EncodeToString([]byte(body)) + "." + enc.EncodeToString(sig)
	}
	type document struct {
		Team string `json:"team"`
	}
	const body = `{"team":"sample"}`
	token := sign("limits", body)
	var got document
	if err := Verify(pub, "limits", token, &got); err != nil || got.Team != "sample" {
		t.Fatalf("verified %+v, %v", got, err)
	}
	for name, bad := range map[string]string{
		"kind":         sign("settings", body),
		"truncated":    token[:len(token)-1],
		"multiline":    token[:1] + "\n" + token[1:],
		"padding":      token + "=",
		"no signature": "e30",
		"duplicate":    sign("limits", `{"team":"a","team":"b"}`),
		"case":         sign("limits", `{"Team":"a"}`),
		"extra":        sign("limits", `{"team":"a","timer":10}`),
		"spacing":      sign("limits", body+" "),
	} {
		t.Run(name, func(t *testing.T) {
			dst := document{"unchanged"}
			if err := Verify(pub, "limits", bad, &dst); err == nil || dst.Team != "unchanged" {
				t.Fatalf("got %+v, %v", dst, err)
			}
		})
	}
	if err := Verify(make(ed25519.PublicKey, ed25519.PublicKeySize), "limits", token, &got); err == nil || !strings.Contains(err.Error(), "key") {
		t.Fatalf("small-order key: %v", err)
	}
	if err := Verify(pub, "limits", sign("settings", "{"), &got); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("expected signature check before JSON decoding, got %v", err)
	}
	if err := Verify(pub, "other", sign("other", body), &got); err == nil {
		t.Fatal("accepted an unknown kind")
	}
	for _, kind := range []string{"limits", "settings", "owner-statement"} {
		large := sign(kind, `{"team":"`+strings.Repeat("a", 8192)+`"}`)
		if err := Verify(pub, kind, large, &got); (err == nil) != (kind != "owner-statement") {
			t.Fatalf("size check for %s: %v", kind, err)
		}
		oversize := sign(kind, `{"team":"`+strings.Repeat("a", 65536)+`"}`)
		if err := Verify(pub, kind, oversize, &got); err == nil {
			t.Fatalf("oversized %s accepted", kind)
		}
	}
}
