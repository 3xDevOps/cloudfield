package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// mergeRows moves what grants access or carries ongoing work from absorbed
// to survivor, tombstones absorbed, and gives the survivor its credentials
// and role. Account shares absorbed granted go with its discarded
// settings; shares it received move, once each, and none to itself. Open
// account links of either member are revoked, and when demoted, so are
// the open invitations either created, as member.role does; otherwise
// the survivor becomes their creator, so a later demotion revokes them.
func mergeRows(ctx context.Context, tx *sql.Tx, survivor, absorbed domain.Member, role domain.Role, demoted bool, now time.Time) error {
	sur, abs := survivor.ID, absorbed.ID
	// The merge hands the absorbed member's sessions to the survivor, whose
	// setting would then cover those with no row of their own, though the
	// survivor chose nothing there. Each gets an off: the end of a choice
	// whose member may no longer steer it where the absorbed member's
	// setting covered it, a handoff's elsewhere. The absorbed member's
	// setting row stays on its tombstone and covers nothing: no session is
	// the tombstone's after the move.
	at, terr := encodeTime(now)
	if terr != nil {
		return fmt.Errorf("store: merge: %w", terr)
	}
	// Moving the absorbed member's member-scope rules to the survivor must
	// not leave the survivor two equal active rules, one of which would
	// stay active after the other is withdrawn.
	rows, kerr := tx.QueryContext(ctx, `SELECT `+knowledgeCols+knowledgeFrom+`
		WHERE i.type = 'rule' AND i.scope_kind = 'member' AND i.scope_ref = ? AND i.state = 'active'`, abs)
	if kerr != nil {
		return fmt.Errorf("store: merge: read the absorbed member's rules: %w", kerr)
	}
	var rules []*KnowledgeItem
	for rows.Next() {
		item, serr := scanKnowledge(rows)
		if serr != nil {
			_ = rows.Close()
			return fmt.Errorf("store: merge: read the absorbed member's rules: %w", serr)
		}
		rules = append(rules, item)
	}
	if kerr = errors.Join(rows.Err(), rows.Close()); kerr != nil {
		return fmt.Errorf("store: merge: read the absorbed member's rules: %w", kerr)
	}
	for _, item := range rules {
		if item.State != KnowledgeActive {
			continue
		}
		item.ScopeRef = string(sur)
		if kerr = refuseEqualActiveRule(ctx, tx, item); kerr != nil {
			return fmt.Errorf("store: merge: rule %s: %w; withdraw one, then merge", item.ID, kerr)
		}
	}
	if _, ierr := tx.ExecContext(ctx, `INSERT INTO run_auto_allow (run_id, state, set_by, set_at, source, client)
		SELECT r.id, 'off', CASE WHEN covered THEN ?1 ELSE '' END, ?2, CASE WHEN covered THEN 'steer-lost' ELSE 'handoff' END, ''
		FROM (SELECT r.id, r.member_id = ?1 AND `+memberAutoAllowCandidate+`
				AND r.id NOT IN (SELECT run_id FROM run_children WHERE detached = 0 AND parent_run_id <> '') AS covered
			FROM visible_runs r WHERE r.member_id = ?1 OR r.home_member_id = ?1) r
		WHERE true
		ON CONFLICT (run_id) DO NOTHING`, abs, at); ierr != nil {
		return fmt.Errorf("store: merge: keep the absorbed member's sessions from following the survivor's Always allow setting: %w", ierr)
	}
	steps := []struct{ what, query string }{
		{"connection sign-ins", `DELETE FROM connection_members WHERE member_id = ?1`},
		{"account shares", `DELETE FROM account_shares WHERE owner_member_id = ?1 OR (owner_member_id = ?2 AND grantee_member_id = ?1)`},
		{"account shares", `UPDATE OR IGNORE account_shares SET grantee_member_id = ?2 WHERE grantee_member_id = ?1`},
		{"account shares", `DELETE FROM account_shares WHERE grantee_member_id = ?1`},
		{"run steerers", `UPDATE OR IGNORE run_steerers SET member_id = ?2 WHERE member_id = ?1`},
		{"run steerers", `DELETE FROM run_steerers WHERE member_id = ?1
			OR (member_id = ?2 AND run_id IN (SELECT id FROM visible_runs WHERE member_id IN (?1, ?2)))`},
		{"account links", `DELETE FROM identity_invitations WHERE consumed_at IS NULL AND member_id IN (?1, ?2)`},
		{"identities", `UPDATE member_identities SET member_id = ?2 WHERE member_id = ?1`},
		{"picture", `DELETE FROM member_pictures WHERE member_id = ?1`},
		{"devices", `UPDATE member_devices SET member_id = ?2 WHERE member_id = ?1`},
		// A start request of a tree the absorbed member owned waits on the
		// survivor once its sessions move, and is pushed to them anew.
		{"start requests' pushes", `UPDATE carry_requests SET pushes = 0, first_pushed_at = NULL
			WHERE kind = 'unconfined_start' AND state = 'waiting' AND run_id IN (
				SELECT r.id FROM visible_runs r LEFT JOIN run_children c ON c.run_id = r.id AND c.detached = 0
				JOIN visible_runs root ON root.id = COALESCE(c.root_run_id, r.id)
				WHERE COALESCE(NULLIF(root.home_member_id, ''), root.member_id) = ?1)`},
		{"runs", `UPDATE runs SET member_id = ?2 WHERE member_id = ?1`},
		{"questions", `UPDATE questions SET owner_member_id = ?2 WHERE owner_member_id = ?1`},
		{"pictures requests", `UPDATE questions SET pictures_requested_by = ?2 WHERE pictures_requested_by = ?1`},
		{"run accounts", `UPDATE runs SET account_member_id = ?2 WHERE account_member_id = ?1`},
		{"run homes", `UPDATE runs SET home_member_id = ?2 WHERE home_member_id = ?1`},
		{"run accounts", `UPDATE runs SET requested_account_member_id = ?2 WHERE requested_account_member_id = ?1`},
		{"run fallback order", `UPDATE runs SET fallback_order = replace(fallback_order, '"' || ?1 || '"', '"' || ?2 || '"')
			WHERE instr(fallback_order, '"' || ?1 || '"') > 0`},
		{"run child settings", `UPDATE runs SET children_set_by = ?2 WHERE children_set_by = ?1`},
		{"carried writers", `UPDATE runs SET carried_writer = ?2 WHERE carried_writer = ?1`},
		{"subsessions", `UPDATE run_children SET owner_member_id = ?2 WHERE owner_member_id = ?1`},
		{"subsessions' carried writers", `UPDATE run_children SET parent_writer = ?2 WHERE parent_writer = ?1`},
		// A key the survivor has used stays its own: a launch under it must
		// not answer the survivor's request, so it moves without the key.
		{"waiting launches' keys", `UPDATE launch_intents SET idempotency_key = ''
			WHERE member_id = ?1 AND idempotency_key IN (
				SELECT idempotency_key FROM run_launch_receipts WHERE member_id = ?2
				UNION SELECT idempotency_key FROM launch_intents WHERE member_id = ?2)`},
		// A retry of the absorbed member's launch is the survivor's now and
		// must be answered with its session: its receipt moves, a reserved
		// one too, except under a key the survivor holds, which stays the
		// survivor's alone.
		{"launch receipts", `UPDATE OR IGNORE run_launch_receipts SET member_id = ?2
			WHERE member_id = ?1 AND idempotency_key NOT IN (SELECT idempotency_key FROM launch_intents WHERE member_id = ?2)`},
		{"launch receipts", `DELETE FROM run_launch_receipts WHERE member_id = ?1`},
		{"waiting launches", `UPDATE launch_intents SET member_id = ?2 WHERE member_id = ?1`},
		{"subsessions", `UPDATE run_children SET account_member_id = ?2 WHERE account_member_id = ?1`},
		{"subsession fallback order", `UPDATE run_children SET fallback_order = replace(fallback_order, '"' || ?1 || '"', '"' || ?2 || '"')
			WHERE instr(fallback_order, '"' || ?1 || '"') > 0`},
		{"subsession accounts off", `UPDATE child_settings SET off = replace(off, '"' || ?1 || '"', '"' || ?2 || '"')
			WHERE instr(off, '"' || ?1 || '"') > 0`},
		{"schedules", `UPDATE schedules SET member_id = ?2 WHERE member_id = ?1`},
		{"push subscriptions", `UPDATE push_subscriptions SET member_id = ?2 WHERE member_id = ?1`},
		{"mentions", `UPDATE room_mentions SET member_id = ?2 WHERE member_id = ?1`},
		{"watches", `UPDATE watches SET member_id = ?2, idempotency_key = NULL, version = version + 1 WHERE member_id = ?1`},
		{"notification settings", `UPDATE OR IGNORE notify_prefs SET member_id = ?2 WHERE member_id = ?1`},
		{"notification settings", `DELETE FROM notify_prefs WHERE member_id = ?1`},
		{"notification digest", `UPDATE OR IGNORE push_digest SET member_id = ?2,
			key = CASE WHEN source = 'run' AND key LIKE ?1 || '|%' THEN ?2 || substr(key, length(?1) + 1) ELSE key END
			WHERE member_id = ?1`},
		{"notification digest", `DELETE FROM push_digest WHERE member_id = ?1`},
		{"pushed cards", `UPDATE OR IGNORE push_cards SET member_id = ?2 WHERE member_id = ?1`},
		{"pushed cards", `DELETE FROM push_cards WHERE member_id = ?1`},
		{"assistant preferences", `UPDATE member_preferences SET member_id = ?2 WHERE member_id = ?1`},
		// The survivor's Assistant level stays its own; the absorbed
		// member's changes stay as its history.
		{"assistant level", `DELETE FROM assistant_levels WHERE member_id = ?1`},
		{"assistant memory paths", `UPDATE assistant_memory SET slug = rtrim(substr(slug, 1, 41), '-') || '-' || substr(id, -6)
			WHERE member_id = ?1 AND EXISTS (SELECT 1 FROM assistant_memory s
				WHERE s.member_id = ?2 AND s.kind = assistant_memory.kind AND s.slug = assistant_memory.slug)`},
		{"assistant memory", `UPDATE assistant_memory SET member_id = ?2 WHERE member_id = ?1`},
		{"assistant memory purges", `UPDATE assistant_memory_purges SET member_id = ?2 WHERE member_id = ?1`},
		{"rules", `UPDATE member_rules SET member_id = ?2 WHERE member_id = ?1`},
		{"rule events", `UPDATE member_rule_events SET member_id = ?2 WHERE member_id = ?1`},
		{"rule requests", `UPDATE present_requests SET member_id = ?2, idempotency_key = CASE WHEN EXISTS (SELECT 1 FROM present_requests p
			WHERE p.member_id = ?2 AND p.idempotency_key = present_requests.idempotency_key) THEN 'merged-' || id ELSE idempotency_key END
			WHERE member_id = ?1`},
		{"launch defaults", `INSERT OR REPLACE INTO launch_defaults (member_id, agent, agents, account_member_id, fallback_policy, fallback_order, source, updated_at)
			SELECT l.member_id, l.agent, l.agents, CASE l.account_member_id WHEN ?1 THEN ?2 ELSE l.account_member_id END, l.fallback_policy,
				(SELECT json_group_array(member ORDER BY first) FROM (
					SELECT CASE value WHEN ?1 THEN ?2 ELSE value END AS member, MIN(key) AS first FROM json_each(l.fallback_order) GROUP BY member)),
				l.source, l.updated_at
			FROM launch_defaults l WHERE l.account_member_id = ?1 OR instr(l.fallback_order, '"' || ?1 || '"') > 0`},
		{"memory pins", `UPDATE memory SET pinned_by = ?2 WHERE pinned_by = ?1`},
		{"knowledge pins", `UPDATE knowledge_items SET pinned_by = ?2 WHERE pinned_by = ?1`},
		{"knowledge owners", `UPDATE knowledge_items SET owner_member_id = ?2 WHERE owner_member_id = ?1`},
		{"knowledge member scopes", `UPDATE knowledge_items SET scope_ref = ?2 WHERE scope_kind = 'member' AND scope_ref = ?1`},
		{"context packs given", `UPDATE knowledge_deliveries SET member_id = ?2 WHERE member_id = ?1`},
		{"workspace grants", `UPDATE OR IGNORE workspace_grants SET member_id = ?2 WHERE member_id = ?1`},
		{"workspace grants", `DELETE FROM workspace_grants WHERE member_id = ?1`},
		// The absorbed member's home is not the survivor's: which hosts may
		// serve the survivor's home stays the survivor's choice.
		{"hosts serving the home", `DELETE FROM host_members WHERE member_id = ?1`},
		{"workspace owners", `UPDATE workspaces SET owner_member_id = ?2 WHERE owner_member_id = ?1`},
		{"connectors", `UPDATE connectors SET member_id = ?2 WHERE member_id = ?1`},
		{"slack links", `UPDATE OR IGNORE slack_links SET member_id = ?2 WHERE member_id = ?1`},
		{"slack links", `DELETE FROM slack_links WHERE member_id = ?1`},
		// A person who chose off for new logins on either side gets no
		// login shared they did not choose.
		{"share new logins", `UPDATE members SET share_new_logins = share_new_logins AND (SELECT share_new_logins FROM members WHERE id = ?1) WHERE id = ?2`},
		{"merge records", `UPDATE member_merges SET survivor_id = ?2 WHERE survivor_id = ?1`},
		{"tombstones", `UPDATE members SET merged_into = ?2 WHERE merged_into = ?1`},
		{"tombstone", `UPDATE members SET merged_into = ?2, public_key = '', tailnet_login = '' WHERE id = ?1`},
	}
	if demoted {
		steps = append(steps, struct{ what, query string }{"invitations",
			`DELETE FROM identity_invitations WHERE consumed_at IS NULL AND created_by IN (?1, ?2)`})
	}
	steps = append(steps, struct{ what, query string }{"invitations",
		`UPDATE identity_invitations SET created_by = ?2 WHERE consumed_at IS NULL AND created_by = ?1`})
	for _, s := range steps {
		if _, err := tx.ExecContext(ctx, s.query, abs, sur); err != nil {
			return fmt.Errorf("store: merge %s: %w", s.what, err)
		}
	}
	if err := mergeAgentLogins(ctx, tx, sur, abs); err != nil {
		return fmt.Errorf("store: merge logins: %w", err)
	}
	if survivor.PublicKey == "" {
		survivor.PublicKey = absorbed.PublicKey
	}
	if survivor.TailnetLogin == "" {
		survivor.TailnetLogin = absorbed.TailnetLogin
	}
	if _, err := tx.ExecContext(ctx, `UPDATE members SET public_key = ?, tailnet_login = ?, role = ? WHERE id = ?`,
		survivor.PublicKey, survivor.TailnetLogin, role, sur); err != nil {
		return fmt.Errorf("store: merge: give %s the merged credentials: %w", sur, mapConstraint(err, ErrConflict))
	}
	return nil
}
