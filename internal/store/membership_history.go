package store

import (
	"context"
	"database/sql"
	"maps"
)

type MembershipPosition struct {
	Version  int
	Stream   string
	Sequence int64
}

type MembershipChange struct {
	MembershipPosition
	Subject       string
	Before, After *Membership
}

type MembershipCheckpoint struct {
	MembershipPosition
	Roster map[string]Membership
}

const approvedRoster = `SELECT i.subject,m.role,i.revision FROM member_identities i
 JOIN members m ON m.id=i.member_id
 WHERE i.provider='github' AND m.pending=0 AND m.merged_into=''`

// StartMembershipHistory permanently opts this database into local recording.
// Existing approved bindings are the first entries. Never replace an existing stream.
func (d *DB) StartMembershipHistory(ctx context.Context) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Observe the revision assignment, independent of INSERT trigger ordering.
	// A subject move also retires the old key before the new revision is assigned.
	_, err = tx.ExecContext(ctx, `
 CREATE TABLE membership_stream(singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 version INTEGER NOT NULL,stream TEXT NOT NULL,head INTEGER NOT NULL);
 INSERT INTO membership_stream VALUES(1,1,lower(hex(randomblob(16))),0);
 CREATE TABLE membership_history(seq INTEGER PRIMARY KEY,subject TEXT NOT NULL,
 role TEXT NOT NULL,revision TEXT NOT NULL);
 CREATE INDEX membership_history_subject ON membership_history(subject,seq);
 CREATE TRIGGER membership_advance AFTER INSERT ON membership_history BEGIN
 UPDATE membership_stream SET head=head+1 WHERE version=1 AND head=NEW.seq-1;
 SELECT CASE WHEN changes()!=1 THEN RAISE(ABORT,'invalid membership position') END;
 END;
 INSERT INTO membership_history(subject,role,revision) `+approvedRoster+` ORDER BY i.subject;
 CREATE TRIGGER membership_record AFTER UPDATE OF revision ON member_identities
 WHEN NEW.provider='github' BEGIN
 INSERT INTO membership_history(subject,role,revision)
 SELECT NEW.subject,m.role,NEW.revision FROM members m WHERE m.id=NEW.member_id
 AND m.pending=0 AND m.merged_into=''
 UNION ALL SELECT NEW.subject,'','' WHERE NOT EXISTS(
 SELECT 1 FROM members WHERE id=NEW.member_id AND pending=0 AND merged_into='')
 AND (SELECT revision FROM membership_history WHERE subject=NEW.subject ORDER BY seq DESC LIMIT 1)<>'';
 END;
 CREATE TRIGGER membership_remove AFTER DELETE ON member_identities
 WHEN OLD.provider='github' BEGIN `+retireMembership+` END;
 CREATE TRIGGER membership_move BEFORE UPDATE OF provider,subject ON member_identities
 WHEN OLD.provider='github' AND (NEW.provider<>OLD.provider OR NEW.subject<>OLD.subject)
 BEGIN `+retireMembership+` END;`)
	if err != nil {
		return err
	}
	if _, _, err = readMembershipHistory(ctx, tx, nil); err != nil {
		return err
	}
	return tx.Commit()
}

const retireMembership = `INSERT INTO membership_history(subject,role,revision)
 SELECT OLD.subject,'','' WHERE
 (SELECT revision FROM membership_history WHERE subject=OLD.subject ORDER BY seq DESC LIMIT 1)<>'';`

// MembershipHistory returns a complete checkpoint and changes strictly after
// the supplied position. A nil position requests the entire stream.
func (d *DB) MembershipHistory(ctx context.Context, after *MembershipPosition) (*MembershipCheckpoint, []MembershipChange, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	return readMembershipHistory(ctx, tx, after)
}

func readMembershipHistory(ctx context.Context, tx *sql.Tx, after *MembershipPosition) (*MembershipCheckpoint, []MembershipChange, error) {
	c := &MembershipCheckpoint{Roster: make(map[string]Membership)}
	err := tx.QueryRowContext(ctx, "SELECT version,stream,head FROM membership_stream WHERE singleton=1").Scan(&c.Version, &c.Stream, &c.Sequence)
	if err != nil {
		return nil, nil, err
	}
	if c.Version != 1 || !validRevision(c.Stream) || after != nil && (after.Version != 1 || after.Stream != c.Stream || after.Sequence < 0 || after.Sequence > c.Sequence) {
		return nil, nil, ErrMembershipUncertain
	}
	rows, err := tx.QueryContext(ctx, "SELECT seq,subject,role,revision FROM membership_history ORDER BY seq")
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	var changes []MembershipChange
	var n int64
	for rows.Next() {
		n++
		e := MembershipChange{MembershipPosition: c.MembershipPosition}
		var m Membership
		if err := rows.Scan(&e.Sequence, &e.Subject, &m.Role, &m.Revision); err != nil {
			return nil, nil, err
		}
		if e.Sequence != n || !canonicalMembershipSubject(e.Subject) {
			return nil, nil, ErrMembershipUncertain
		}
		old, ok := c.Roster[e.Subject]
		if ok {
			e.Before = &old
		}
		if m == (Membership{}) {
			if !ok {
				return nil, nil, ErrMembershipUncertain
			}
			delete(c.Roster, e.Subject)
		} else {
			if !m.Role.Valid() || !validRevision(m.Revision) || old.Revision == m.Revision {
				return nil, nil, ErrMembershipUncertain
			}
			e.After = &m
			c.Roster[e.Subject] = m
		}
		if after == nil || n > after.Sequence {
			changes = append(changes, e)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if n != c.Sequence {
		return nil, nil, ErrMembershipUncertain
	}
	live, err := tx.QueryContext(ctx, approvedRoster)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = live.Close() }()
	roster := make(map[string]Membership)
	for live.Next() {
		var s string
		var m Membership
		if err := live.Scan(&s, &m.Role, &m.Revision); err != nil {
			return nil, nil, err
		}
		roster[s] = m
	}
	if err := live.Err(); err != nil {
		return nil, nil, err
	}
	if !maps.Equal(roster, c.Roster) {
		return nil, nil, ErrMembershipUncertain
	}
	return c, changes, nil
}

func canonicalMembershipSubject(s string) bool {
	if s == "" || s[0] == '0' {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
