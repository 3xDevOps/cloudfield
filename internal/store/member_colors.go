package store

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/attribution"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func colorOn(m *domain.Member, theme attribution.Theme) string {
	if theme == attribution.Dark {
		return cmp.Or(m.ColorDark, m.Color)
	}
	return m.Color
}

// drawColors draws on each theme, in join order, the color of every
// member free names from their picture's hues, holding everyone else's
// stored color, and stores it in the member. It returns the members whose
// colors changed.
func drawColors(members []*domain.Member, free func(*domain.Member, attribution.Theme) bool,
	hues map[domain.MemberID][]attribution.Candidate) []*domain.Member {
	var changed []*domain.Member
	for _, theme := range attribution.Themes {
		drawn := make([]bool, len(members))
		inputs := make([]attribution.MemberInput, len(members))
		for i, m := range members {
			drawn[i] = free(m, theme)
			inputs[i].ID, inputs[i].Candidates = string(m.ID), hues[m.ID]
			if !drawn[i] {
				inputs[i].Fixed = colorOn(m, theme)
			}
		}
		for i, color := range attribution.Assign(inputs, theme) {
			m := members[i]
			if !drawn[i] || colorOn(m, theme) == color {
				continue
			}
			if theme == attribution.Dark {
				m.ColorDark = color
			} else {
				m.Color = color
			}
			if !slices.Contains(changed, m) {
				changed = append(changed, m)
			}
		}
	}
	return changed
}

func (d *DB) SetMemberColor(ctx context.Context, id domain.MemberID, color string) (*domain.Member, []*domain.Member, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("store: begin set member color: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	members, err := listMembers(ctx, tx)
	if err != nil {
		return nil, nil, fmt.Errorf("store: set member color: %w", err)
	}
	at := slices.IndexFunc(members, func(m *domain.Member) bool { return m.ID == id })
	if at < 0 {
		return nil, nil, fmt.Errorf("%w: member %s", ErrNotFound, id)
	}
	me := members[at]
	hues, err := memberHues(ctx, tx)
	if err != nil {
		return nil, nil, fmt.Errorf("store: set member color: %w", err)
	}
	var changed []*domain.Member
	switch {
	case color != "":
		if !me.ColorChosen || me.Color != color || me.ColorDark != color {
			changed = append(changed, me)
		}
		me.Color, me.ColorDark, me.ColorChosen = color, color, true
		changed = append(changed, drawColors(members, func(m *domain.Member, theme attribution.Theme) bool {
			return !m.ColorChosen && attribution.Distance(colorOn(m, theme), color) < attribution.MinDistance
		}, hues)...)
	case me.ColorChosen:
		me.ColorChosen = false
		drawColors(members, func(m *domain.Member, _ attribution.Theme) bool { return m == me }, hues)
		changed = append(changed, me)
	}
	for _, m := range changed {
		if err := storeColors(ctx, tx, m); err != nil {
			return nil, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("store: commit set member color: %w", err)
	}
	return me, changed, nil
}

func storeColors(ctx context.Context, tx *sql.Tx, m *domain.Member) error {
	if _, err := tx.ExecContext(ctx, `UPDATE members SET color = ?, color_dark = ?, color_chosen = ? WHERE id = ?`,
		m.Color, m.ColorDark, m.ColorChosen, m.ID); err != nil {
		return fmt.Errorf("store: store the colors of member %s: %w", m.ID, err)
	}
	return nil
}

// memberColorsMigration is the migration that gives members a color per
// theme; migrateMemberColors fills them in.
const memberColorsMigration = 209

// oldPalette is every color the server handed out before it drew one per
// theme.
var oldPalette = []string{"#e6194b", "#3cb44b", "#ffe119", "#4363d8", "#f58231", "#911eb4", "#46f0f0", "#f032e6"}

// chosenBefore reports whether a member's color from before colors were
// drawn per theme was chosen by hand: the server handed out only
// oldPalette's colors. Returning err == nil && hex != "" instead keeps
// every valid color as chosen, and leaves oldPalette unused.
func chosenBefore(color string) bool {
	hex, err := attribution.Normalize(color)
	return err == nil && !slices.Contains(oldPalette, hex)
}

// migrateMemberColors keeps each member's chosen color on both themes and
// draws, in join order, every other member's colors.
func migrateMemberColors(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, color FROM members WHERE merged_into = '' ORDER BY created_at, rowid`)
	if err != nil {
		return fmt.Errorf("read members' colors: %w", err)
	}
	members, err := collect(rows, func(row interface{ Scan(...any) error }) (*domain.Member, error) {
		var m domain.Member
		if serr := row.Scan(&m.ID, &m.Color); serr != nil {
			return nil, serr
		}
		if chosenBefore(m.Color) {
			m.Color, _ = attribution.Normalize(m.Color)
			m.ColorDark, m.ColorChosen = m.Color, true
		}
		return &m, nil
	})
	if err != nil {
		return fmt.Errorf("read members' colors: %w", err)
	}
	drawColors(members, func(m *domain.Member, _ attribution.Theme) bool { return !m.ColorChosen }, nil)
	for _, m := range members {
		if err := storeColors(ctx, tx, m); err != nil {
			return err
		}
	}
	return nil
}

// ListMemberRoles lists, in join order, the members a merge did not
// absorb, with only their id, name, tailnet login, pending and role. It
// reads no column memberColorsMigration added, so a server command reads
// a database the server has yet to migrate.
func (d *DB) ListMemberRoles(ctx context.Context) ([]*domain.Member, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT id, display_name, tailnet_login, pending, role FROM members WHERE merged_into = '' ORDER BY created_at, rowid`)
	if err != nil {
		return nil, fmt.Errorf("store: list members: %w", err)
	}
	return collect(rows, func(row interface{ Scan(...any) error }) (*domain.Member, error) {
		var m domain.Member
		if err := row.Scan(&m.ID, &m.DisplayName, &m.TailnetLogin, &m.Pending, &m.Role); err != nil {
			return nil, err
		}
		return &m, nil
	})
}
