package coord

import (
	"context"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const compactTaskBytes = 120

func compactTask(text string) string {
	short, _, _ := statusText(text, compactTaskBytes)
	return short
}

type peerRoute struct {
	state   string
	overlap *authorizedPeer
	order   int
}

type peerHit struct {
	peerRoute
	run   *store.RunSummary
	score int
	match string
}

type peerSelection struct {
	params  protocol.CoordStatusParams
	best    []peerHit
	matches int
	words   []string
	found   []bool
	files   map[domain.RunID][]string
	looked  bool
}

func newPeerSelection(p protocol.CoordStatusParams, live int) peerSelection {
	limit := protocol.CoordMaxStatusPeers
	switch {
	case p.Peer != "":
		limit = 1
	case p.Search != "" || p.File != "":
		limit = 5
	}
	q := peerSelection{params: p, best: make([]peerHit, 0, min(limit, live))}
	if p.Search != "" {
		q.words = strings.Fields(strings.ToLower(p.Search))
		slices.Sort(q.words)
		q.words = slices.Compact(q.words)
		q.found = make([]bool, len(q.words))
	}
	return q
}

// consider sees only messageable live runs, newest first. Keep just the
// response window, inserting after equal hits so recency breaks ties.
func (q *peerSelection) consider(ctx context.Context, s *Service, ws domain.WorkspaceID, reads *carry.Reads, r *store.RunSummary, route peerRoute) {
	hit := peerHit{peerRoute: route, run: r}
	switch p := q.params; {
	case p.Peer != "":
		if string(r.ID) != p.Peer {
			return
		}
		hit.match = "peer ID"
		q.matches++
	case p.Search != "" || p.File != "":
		var paths []string
		if s.cfg.PeerFiles != nil && reads.Line(ctx, r.ID) == "" {
			// The index knows nothing about permissions. Never consult a
			// hidden run's entry, even for the count or as a tie breaker.
			if !q.looked {
				q.files = s.cfg.PeerFiles(ws, p.File, q.words)
				q.looked = true
			}
			paths = q.files[r.ID]
		}
		if p.File != "" {
			if !slices.Contains(paths, p.File) {
				return
			}
			hit.match = fileMatch(p.File)
		} else {
			hit.score, hit.match = q.search(ctx, reads, r, paths)
			if hit.score == 0 {
				return
			}
		}
		q.matches++
		switch route.state {
		case protocol.CoordPeerLineage:
			hit.order = 0
		case protocol.CoordPeerActive:
			hit.order = 1
		case protocol.CoordPeerGrace:
			hit.order = 2
		default:
			hit.order = 3
		}
	case !p.Full && route.state != protocol.CoordPeerLineage && route.state != protocol.CoordPeerActive:
		return
	}
	i := len(q.best)
	for i > 0 {
		prev := &q.best[i-1]
		if prev.score > hit.score || prev.score == hit.score && prev.order <= hit.order {
			break
		}
		i--
	}
	if i == cap(q.best) {
		return
	}
	if len(q.best) == cap(q.best) {
		q.best = q.best[:len(q.best)-1]
	}
	q.best = slices.Insert(q.best, i, hit)
}

func fileMatch(path string) string {
	name, _, _ := statusText(path, protocol.CoordMaxStatusPathBytes)
	return "file: " + name
}

// Score distinct search words, not occurrences: a long task or a directory
// repeated across many changed paths should not crowd out a better match.
// Never search the replacement text of a redacted field.
func (q *peerSelection) search(ctx context.Context, reads *carry.Reads, r *store.RunSummary, paths []string) (int, string) {
	clear(q.found)
	score := 0
	match := func(text string, hidden bool) bool {
		if hidden || text == "" || score == len(q.words) {
			return false
		}
		text = strings.ToLower(text)
		before := score
		for i, word := range q.words {
			if !q.found[i] && strings.Contains(text, word) {
				q.found[i] = true
				score++
			}
		}
		return score > before
	}
	var reasons []string
	if match(reads.Title(ctx, r.ID, r.Title)) {
		reasons = append(reasons, "title")
	}
	if !r.Untasked && match(reads.Task(ctx, r.Parent, r.Task)) {
		reasons = append(reasons, "task")
	}
	if match(reads.Branch(ctx, r.ID, r.Branch, r.BranchSource)) {
		reasons = append(reasons, "branch")
	}
	var first string
	for _, path := range paths {
		if score == len(q.words) {
			break
		}
		if match(path, false) && first == "" {
			first = path
		}
	}
	if first != "" {
		reasons = append(reasons, fileMatch(first))
	}
	return score, strings.Join(reasons, ", ")
}
