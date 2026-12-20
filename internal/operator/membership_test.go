package operator

import (
	"errors"
	"strings"
	"testing"
)

func TestParseMembershipRequest(t *testing.T) {
	t.Parallel()
	const team = "tabcdefghijkl"
	got, err := ParseMembershipRequest([]byte(`{"subject":"9223372036854775807","team":"` + team + `","provider":"github"}`))
	if err != nil || got != (MembershipRequest{Team: team, Provider: "github", Subject: "9223372036854775807"}) {
		t.Fatalf("valid request = %+v, %v", got, err)
	}
	if got, err = ParseMembershipRequest([]byte(`{"team":"` + team + `","provider":"other","subject":"a-b_C.1"}`)); err != nil || got.Subject != "a-b_C.1" {
		t.Fatalf("another provider's subject = %+v, %v", got, err)
	}
	object := func(provider, subject string) string {
		return `{"team":"` + team + `","provider":"` + provider + `","subject":"` + subject + `"}`
	}
	for what, body := range map[string]string{
		"empty":             ``,
		"array":             `[]`,
		"missing subject":   `{"team":"` + team + `","provider":"github"}`,
		"role in request":   `{"team":"` + team + `","provider":"github","subject":"1","role":"admin"}`,
		"repeated key":      `{"team":"` + team + `","provider":"github","subject":"1","subject":"2"}`,
		"key case":          `{"Team":"` + team + `","provider":"github","subject":"1"}`,
		"null subject":      `{"team":"` + team + `","provider":"github","subject":null}`,
		"number subject":    `{"team":"` + team + `","provider":"github","subject":1}`,
		"trailing value":    object("github", "1") + `{}`,
		"invalid UTF-8":     object("github", "1\xff"),
		"team shape":        `{"team":"team","provider":"github","subject":"1"}`,
		"empty provider":    object("", "1"),
		"provider case":     object("GitHub", "1"),
		"empty subject":     object("github", ""),
		"zero":              object("github", "0"),
		"negative":          object("github", "-1"),
		"plus sign":         object("github", "+1"),
		"leading zero":      object("github", "01"),
		"past int64":        object("github", "9223372036854775808"),
		"not a number":      object("github", "1a"),
		"space in subject":  object("other", "a b"),
		"control character": object("other", `a\u0000`),
		"non-ASCII subject": object("other", "é"),
		"long subject":      object("other", strings.Repeat("a", 256)),
	} {
		if refused, parseErr := ParseMembershipRequest([]byte(body)); parseErr == nil {
			t.Errorf("%s: accepted %+v", what, refused)
		}
	}
}

func TestCheckTeam(t *testing.T) {
	t.Parallel()
	var none *Policy
	if err := none.CheckTeam("tabcdefghijkl"); !errors.Is(err, ErrNoTeam) {
		t.Fatalf("no policy: %v", err)
	}
	p := &Policy{}
	if err := p.CheckTeam(""); !errors.Is(err, ErrNoTeam) {
		t.Fatalf("no accepted file: %v", err)
	}
	p.current.Store(&Snapshot{Seq: 1, TeamID: "tabcdefghijkl"})
	if err := p.CheckTeam("tabcdefghijkl"); err != nil {
		t.Fatal(err)
	}
	if err := p.CheckTeam("tbbbbbbbbbbbb"); !errors.Is(err, ErrOtherTeam) {
		t.Fatalf("another team: %v", err)
	}
	p.current.Store(&Snapshot{Seq: 1, TeamID: "T"})
	if err := p.CheckTeam("T"); !errors.Is(err, ErrNoTeam) {
		t.Fatalf("invalid stored team: %v", err)
	}
}
