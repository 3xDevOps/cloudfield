package profile

import "github.com/cloudfield-ai/cloudfield/internal/secretscan"

// Finding is one scanner hit in a candidate profile file.
type Finding struct {
	Location string
	Kind     string
}

func scanContent(rel string, content []byte) []Finding {
	hits := secretscan.Scan(rel, content)
	out := make([]Finding, len(hits))
	for i, h := range hits {
		out[i] = Finding{Location: h.Location, Kind: h.Kind}
	}
	return out
}
