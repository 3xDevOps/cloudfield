package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

const memoryPageSize = 100

// ListMemoryEntries pages through the member's entries, newest first.
func (d *DB) ListMemoryEntries(ctx context.Context, member domain.MemberID, q memstore.List) ([]memstore.Entry, memstore.Page, error) {
	filter, err := audienceFilter(q.Audience)
	if err != nil {
		return nil, memstore.Page{}, err
	}
	where, args := memoryFilters(filter, q.Kind, q.State, q.WorkspaceID)
	limit := q.Limit
	if limit <= 0 || limit > memoryPageSize {
		limit = memoryPageSize
	}
	offset := 0
	if q.Cursor != "" {
		if offset, err = strconv.Atoi(q.Cursor); err != nil || offset < 0 {
			return nil, memstore.Page{}, ErrInvalidCursor
		}
	}
	var page memstore.Page
	if err = d.db.QueryRowContext(ctx, `SELECT count(*) FROM assistant_memory m WHERE m.member_id = ? AND `+where,
		append([]any{member}, args...)...).Scan(&page.Total); err != nil {
		return nil, page, fmt.Errorf("store: list memory: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+memoryColumns+` FROM assistant_memory m WHERE m.member_id = ? AND `+where+`
		ORDER BY m.updated_at DESC, m.id LIMIT ? OFFSET ?`, append(append([]any{member}, args...), limit, offset)...)
	if err != nil {
		return nil, page, fmt.Errorf("store: list memory: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []memstore.Entry
	for rows.Next() {
		e, serr := scanMemoryEntry(rows)
		if serr != nil {
			return nil, page, fmt.Errorf("store: list memory: %w", serr)
		}
		out = append(out, e)
	}
	if err = rows.Err(); err != nil {
		return nil, page, fmt.Errorf("store: list memory: %w", err)
	}
	if offset+len(out) < page.Total {
		page.Next = strconv.Itoa(offset + len(out))
	}
	if err = d.markIfPrivate(ctx, member, q.Audience, out...); err != nil {
		return nil, memstore.Page{}, err
	}
	return out, page, nil
}

func memoryFilters(filter string, kind memstore.Kind, state memstore.State, ws domain.WorkspaceID) (string, []any) {
	where, args := filter, []any{}
	if kind != "" {
		where, args = where+` AND m.kind = ?`, append(args, string(kind))
	}
	if state != "" {
		where, args = where+` AND m.state = ?`, append(args, string(state))
	}
	if ws != "" {
		where, args = where+` AND (m.workspace_id IS NULL OR m.workspace_id = ?)`, append(args, string(ws))
	}
	return where, args
}

// memoryReviewAge is how long an active entry goes unused before Keep or
// remove lists it.
const memoryReviewAge = 60 * 24 * time.Hour

func (d *DB) MemoryFolderCounts(ctx context.Context, member domain.MemberID) (memstore.Counts, error) {
	var c memstore.Counts
	rows, err := d.db.QueryContext(ctx, `SELECT kind, state, count(*), COALESCE(sum(length(CAST(body AS BLOB))), 0),
		COALESCE(sum(state = 'active' AND kind NOT IN ('rule', 'decision') AND COALESCE(last_used_at, created_at) < ?), 0)
		FROM assistant_memory WHERE member_id = ? GROUP BY kind, state`,
		time.Now().Add(-memoryReviewAge).UnixMilli(), member)
	if err != nil {
		return c, fmt.Errorf("store: memory counts: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	byKind := map[memstore.Kind]*memstore.FolderCount{}
	for _, k := range memstore.Kinds {
		c.Folders = append(c.Folders, memstore.FolderCount{Kind: k})
	}
	for i := range c.Folders {
		byKind[c.Folders[i].Kind] = &c.Folders[i]
	}
	for rows.Next() {
		var (
			kind, state      string
			n, bytes, review int
		)
		if err = rows.Scan(&kind, &state, &n, &bytes, &review); err != nil {
			return c, fmt.Errorf("store: memory counts: %w", err)
		}
		f := byKind[memstore.Kind(kind)]
		if f == nil {
			continue
		}
		c.All += n
		c.Review += review
		switch memstore.State(state) {
		case memstore.StateActive:
			f.Active, c.Active, c.ActiveBytes = n, c.Active+n, c.ActiveBytes+bytes
		case memstore.StateQuarantined:
			f.Quarantined, c.Quarantined = n, c.Quarantined+n
		case memstore.StateRetired:
			f.Retired = n
		case memstore.StateSuperseded:
			f.Superseded = n
		}
	}
	return c, rows.Err()
}

// memorySearchCandidates bounds the candidates one search scores.
const memorySearchCandidates = 500

// SearchAssistantMemory finds the member's entries holding any query word.
// Candidates are selected inside the member's own filtered rows and scored
// here from those candidates alone, so no other row moves a result.
func (d *DB) SearchAssistantMemory(ctx context.Context, member domain.MemberID, q memstore.Search) ([]memstore.Entry, error) {
	filter, err := audienceFilter(q.Audience)
	if err != nil {
		return nil, err
	}
	words := searchWords(q.Query)
	if len(words) == 0 {
		return nil, nil
	}
	phrases := make([]string, len(words))
	for i, w := range words {
		phrases[i] = ftsPhrase(w)
	}
	where, args := memoryFilters(filter, q.Kind, q.State, q.Scope)
	if q.ReachOnly {
		reached, jerr := json.Marshal(append([]domain.WorkspaceID{}, q.Reached...))
		if jerr != nil {
			return nil, jerr
		}
		where, args = where+` AND (m.workspace_id IS NULL OR m.workspace_id IN (SELECT value FROM json_each(?)))`, append(args, string(reached))
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+memoryColumns+` FROM assistant_memory_fts f
		JOIN assistant_memory m ON m.rowid = f.rowid
		WHERE assistant_memory_fts MATCH ? AND m.member_id = ? AND `+where+`
		ORDER BY m.updated_at DESC, m.id LIMIT ?`,
		append(append([]any{strings.Join(phrases, " OR "), member}, args...), memorySearchCandidates)...)
	if err != nil {
		return nil, fmt.Errorf("store: search memory: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var cands []memstore.Entry
	for rows.Next() {
		e, serr := scanMemoryEntry(rows)
		if serr != nil {
			return nil, fmt.Errorf("store: search memory: %w", serr)
		}
		cands = append(cands, e)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: search memory: %w", err)
	}
	scores := scoreMemory(cands, words, time.Now())
	order := make([]int, len(cands))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		i, j := order[a], order[b]
		if scores[i] != scores[j] {
			return scores[i] > scores[j]
		}
		if !cands[i].UpdatedAt.Equal(cands[j].UpdatedAt) {
			return cands[i].UpdatedAt.After(cands[j].UpdatedAt)
		}
		return cands[i].ID < cands[j].ID
	})
	out := make([]memstore.Entry, 0, len(cands))
	for _, i := range order {
		out = append(out, cands[i])
	}
	out = out[min(q.Offset, len(out)):]
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	if err = d.markIfPrivate(ctx, member, q.Audience, out...); err != nil {
		return nil, err
	}
	return out, nil
}

func searchWords(query string) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

// scoreMemory scores each candidate: per word idf = ln(1 + N/n) over the
// candidates, times its count in the slug (weight 2) and body (weight 1),
// halved every 30 days of age, and halved again for an entry no longer
// active.
func scoreMemory(cands []memstore.Entry, words []string, now time.Time) []float64 {
	type counts struct{ slug, body map[string]int }
	per := make([]counts, len(cands))
	holding := map[string]int{}
	for i, e := range cands {
		per[i] = counts{wordCounts(strings.ReplaceAll(e.Slug, "-", " ")), wordCounts(e.Body)}
		for _, w := range words {
			if per[i].slug[w]+per[i].body[w] > 0 {
				holding[w]++
			}
		}
	}
	scores := make([]float64, len(cands))
	n := float64(len(cands))
	for i, e := range cands {
		var s float64
		for _, w := range words {
			if holding[w] == 0 {
				continue
			}
			idf := math.Log(1 + n/float64(holding[w]))
			s += idf * float64(2*per[i].slug[w]+per[i].body[w])
		}
		age := now.Sub(e.UpdatedAt).Hours() / 24
		if age < 0 {
			age = 0
		}
		s /= 1 + age/30
		if e.State == memstore.StateSuperseded || e.State == memstore.StateRetired {
			s *= 0.5
		}
		scores[i] = s
	}
	return scores
}

func wordCounts(s string) map[string]int {
	out := map[string]int{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		out[w]++
	}
	return out
}
