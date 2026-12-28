package edgeclient

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestChooseKeepsTheHostedAddressInUse(t *testing.T) {
	const self, other = "https://edge.example", "https://edge2.example"
	for _, tc := range []struct {
		name             string
		signedIn, linked []string
		want             string
	}{
		{"nothing", nil, nil, DefaultURL},
		{"one token at a self-hosted edge", []string{self}, []string{DefaultURL}, self},
		{"hosted and self-hosted tokens", []string{DefaultURL, self}, nil, DefaultURL},
		{"hosted token keeps its port over a link", []string{self, DefaultURL + ":443"}, []string{DefaultURL}, DefaultURL + ":443"},
		{"two self-hosted tokens, a hosted link", []string{self, other}, []string{self, DefaultURL + ":443"}, DefaultURL + ":443"},
		{"no token, a hosted link", nil, []string{"https://EDGE.cloudfield.ai:443/"}, DefaultURL + ":443"},
		{"no token, a self-hosted link", nil, []string{self}, DefaultURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			edges := map[string]map[string]any{}
			for _, o := range tc.signedIn {
				edges[o] = map[string]any{}
			}
			raw, err := json.Marshal(map[string]any{"edges": edges})
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(dir, "edge-tokens.json"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			c, err := Choose(dir, "", tc.linked)
			if err != nil {
				t.Fatal(err)
			}
			if c.URL() != tc.want {
				t.Errorf("Choose = %s, want %s", c.URL(), tc.want)
			}
			if c, err = Choose(dir, self, tc.linked); err != nil || c.URL() != self {
				t.Errorf("Choose with an edge named = %v, %v; want %s", c, err, self)
			}
		})
	}
}

func TestHostedMatchesOnlyTheCanonicalRelay(t *testing.T) {
	for u, want := range map[string]bool{
		DefaultURL: true, "https://edge.cloudfield.ai:443": true, "https://Edge.cloudfield.ai/": true,
		"https://edge.cloudfield.ai:8443": false, "https://auth.cloudfield.ai": false, "https://cloudfield.ai": false, "https://x.edge.cloudfield.ai": false, "not a url": false,
	} {
		if got := Hosted(u); got != want {
			t.Errorf("Hosted(%q) = %v, want %v", u, got, want)
		}
	}
}
