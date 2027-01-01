package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// InstallIdentity is an independent observation for this installation.
// Observe must check the active, reconciled writer on every read and reject
// an unavailable or stale observation. The subject must not come from a card.
type InstallIdentity struct {
	Cluster, Team, Subject string
	Member                 domain.MemberID
	Binding                store.Membership
	WriterGeneration       int64
}

// InstallImages supplies the immutable worker evidence described by
// draftterminal.Publications. The controller checks the grants separately.
type InstallImages interface {
	// OpenImage returns the verified, immutable raw image for this pin.
	// The caller owns the read-only file and closes it after staging.
	OpenImage(context.Context, draft.Request, draft.Result) (*os.File, error)
	Open(context.Context, draftterminal.Transfer, draft.Request) (*os.File, error)
	Seal(context.Context, *sql.Tx, draftterminal.Transfer, draft.Request) (draft.Seal, error)
	Program(context.Context, *sql.Tx, draft.Request, draft.Result, *draft.Snapshot) (draft.Publication, string, error)
}

// InstallLaunchRequest identifies a new session and its owner's live editor grant.
type InstallLaunchRequest struct {
	Cluster, Team, Member, Workspace, Session, Image           string
	ControllerRevision, MembershipRevision, PermissionRevision int64
}

type InstallGrants struct {
	Observe func(context.Context, domain.MemberID) (InstallIdentity, error)
	// RequestLaunch may wait for a controller decision until the context ends.
	// Only a committed GrantInstallLaunch permits publication.
	RequestLaunch func(context.Context, InstallLaunchRequest) error
	// FenceEditor reserves the worker for the exact approved edit in tx.
	// It must not issue work. A rollback releases the reservation.
	FenceEditor func(context.Context, *sql.Tx, assistant.InstallJob) error
	Current     draftterminal.Current
	Released    assistant.AuthorizeInterrupt
	Images      InstallImages
}

type InstallController struct {
	cluster, team string
	grants        InstallGrants
	workerEditors bool
}

func NewInstallController(cluster, team string, grants *InstallGrants) (*InstallController, error) {
	if cluster == "" || team == "" || grants == nil || grants.Observe == nil || grants.FenceEditor == nil || grants.Current == nil ||
		grants.Released == nil || grants.Images == nil {
		return nil, errInstallScope
	}
	return &InstallController{cluster: cluster, team: team, grants: *grants}, nil
}

type InstallEditorGrant struct {
	assistant.InstallAuthority
	Expires int64
}

// InstallLaunchGrant is for one session, requested image and private pin
// directory. A previous selection requires its own explicit consent.
type InstallLaunchGrant struct {
	Launch             draftterminal.Launch
	EditorRevision     int64
	Image, ImageDigest string
	AllowPrevious      bool
}

func (i *installations) checkIdentity(ctx context.Context, tx *sql.Tx, a assistant.InstallAuthority) (permissions.Actor, error) {
	if a.Cluster != i.cluster || a.Team != i.team || a.Member == "" || a.Session == "" || a.ControllerRevision <= 0 || a.PermissionRevision <= 0 {
		return permissions.Actor{}, assistant.ErrInstallDenied
	}
	w, err := i.grants.Observe(ctx, a.Member)
	if err != nil {
		return permissions.Actor{}, err
	}
	if w.Cluster != i.cluster || w.Team != i.team || w.Member != a.Member || w.WriterGeneration != a.ControllerRevision {
		return permissions.Actor{}, assistant.ErrInstallDenied
	}
	seq, err := store.MembershipRevisionTx(ctx, tx, a.Member, "github", w.Subject, w.Binding)
	if errors.Is(err, store.ErrMembershipUncertain) || err == nil && seq != a.MembershipRevision {
		return permissions.Actor{}, assistant.ErrInstallDenied
	}
	return permissions.Actor{ID: a.Member, Role: w.Binding.Role}, err
}

func (i *installations) checkEditor(ctx context.Context, tx *sql.Tx, a assistant.InstallAuthority) error {
	actor, err := i.checkIdentity(ctx, tx, a)
	if err != nil {
		return err
	}
	if permissions.Check(permissions.Launch, actor, permissions.Target{}) != nil {
		return assistant.ErrInstallDenied
	}
	return nil
}

const installTables = `
CREATE TABLE IF NOT EXISTS editor_captures(
 operation TEXT PRIMARY KEY, evidence BLOB NOT NULL, removed INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS install_grants(
 cluster TEXT, team TEXT, scope TEXT, subject TEXT, revision INTEGER NOT NULL,
 terms BLOB NOT NULL, revoked INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(cluster,team,scope,subject));
CREATE TABLE IF NOT EXISTS install_reservations(
 operation TEXT PRIMARY KEY, request BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS install_editors(
 operation TEXT PRIMARY KEY, route BLOB NOT NULL, job BLOB NOT NULL,
 session TEXT NOT NULL, generation INTEGER NOT NULL, stopped INTEGER NOT NULL DEFAULT 0,
 retained INTEGER NOT NULL DEFAULT 0, staged INTEGER NOT NULL DEFAULT 0,
 UNIQUE(session,generation));
CREATE TABLE IF NOT EXISTS install_destinations(
 session TEXT, generation INTEGER, selection BLOB NOT NULL,
 PRIMARY KEY(session,generation));`

func (i *installations) grant(ctx context.Context, tx *sql.Tx, scope, subject string, revision int64, terms any) error {
	data, err := json.Marshal(terms)
	if err != nil {
		return err
	}
	// Keep the last revision after revocation. A delayed issuance
	// cannot restore the old permission or change its terms in place.
	var saved int64
	return tx.QueryRowContext(ctx, `INSERT INTO install_grants(cluster,team,scope,subject,revision,terms)
 VALUES(?,?,?,?,?,?) ON CONFLICT(cluster,team,scope,subject) DO UPDATE
 SET revision=excluded.revision,terms=excluded.terms,revoked=0
 WHERE excluded.revision>revision OR (excluded.revision=revision AND excluded.terms=terms AND revoked=0)
 RETURNING revision`, i.cluster, i.team, scope, subject, revision, data).Scan(&saved)
}

// GrantInstallEditor is for the trusted controller only. It permits the
// isolated Assistant to propose work. It cannot decide a member's card.
func (s *Server) GrantInstallEditor(ctx context.Context, editor InstallEditorGrant) error {
	i := s.installs
	if i == nil || editor.Expires <= time.Now().Unix() {
		return errInstallScope
	}
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = i.checkEditor(ctx, tx, editor.InstallAuthority); err != nil {
		return err
	}
	if err = i.grant(ctx, tx, "edit", string(editor.Member), editor.PermissionRevision, editor); err != nil {
		return err
	}
	return tx.Commit()
}

// GrantInstallLaunch records the controller's independent decision. A card
// or a previous launch does not grant permission to start another session.
func (s *Server) GrantInstallLaunch(ctx context.Context, g InstallLaunchGrant) error {
	i := s.installs
	if i == nil {
		return errInstallScope
	}
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = i.checkLaunch(ctx, tx, g); err != nil {
		return err
	}
	p := g.Launch.Pin
	if err = i.grant(ctx, tx, "launch", p.Session, p.AuthorizationRevision, g); err != nil {
		return err
	}
	return tx.Commit()
}

// RevokeInstallGrant retires revisions through revision, including a grant
// still in transit. The subject is a member for edit, a run for launch,
// or the original edit operation for finish and interrupt.
func (s *Server) RevokeInstallGrant(ctx context.Context, scope, subject string, revision int64) error {
	i := s.installs
	if i == nil || subject == "" || revision <= 0 || scope != "edit" && scope != "launch" && scope != "finish" && scope != "interrupt" {
		return errInstallScope
	}
	_, err := i.db.ExecContext(ctx, `INSERT INTO install_grants(cluster,team,scope,subject,revision,terms,revoked)
 VALUES(?,?,?,?,?,X'',1) ON CONFLICT(cluster,team,scope,subject) DO UPDATE
 SET revision=excluded.revision,terms=excluded.terms,revoked=1 WHERE excluded.revision>=revision`,
		i.cluster, i.team, scope, subject, revision)
	return err
}

func (i *installations) readGrant(ctx context.Context, tx *sql.Tx, scope, subject string, dst any) error {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT terms FROM install_grants WHERE cluster=? AND team=? AND scope=? AND subject=? AND revoked=0`,
		i.cluster, i.team, scope, subject).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return assistant.ErrInstallDenied
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func (i *installations) access(ctx context.Context, tx *sql.Tx, member domain.MemberID) (assistant.InstallAccess, error) {
	var editor InstallEditorGrant
	var a assistant.InstallAccess
	if err := i.readGrant(ctx, tx, "edit", string(member), &editor); err != nil {
		return a, err
	}
	if editor.Member != member || editor.Expires <= time.Now().Unix() {
		return a, assistant.ErrInstallDenied
	}
	if err := i.checkEditor(ctx, tx, editor.InstallAuthority); err != nil {
		return a, err
	}
	a.InstallAuthority = editor.InstallAuthority
	if err := i.server.assistant.ObserveInstallTurn(ctx, tx, member, &a); err != nil {
		return a, err
	}
	if a.OutsideRead || editor.Expires <= time.Now().Unix() {
		return assistant.InstallAccess{}, assistant.ErrInstallDenied
	}
	a.Granted = true
	a.WorkerEditor = i.editors != nil
	return a, nil
}

func (i *installations) requestLaunch(ctx context.Context, run, image string) error {
	if run == "" || image == "" {
		return errInstallScope
	}
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var member domain.MemberID
	var workspace string
	err = tx.QueryRowContext(ctx, `SELECT member_id, workspace_id FROM visible_runs
 WHERE id=? AND member_id=COALESCE(account_member_id, member_id) AND adoption_needed=0
 AND status IN ('queued','provisioning') AND started_at IS NULL AND finished_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM install_grants WHERE cluster=? AND team=? AND scope='launch' AND subject=visible_runs.id)`,
		run, i.cluster, i.team).Scan(&member, &workspace)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	a, err := i.access(ctx, tx, member)
	if err != nil {
		return err
	}
	// The controller may commit its grant while the request waits.
	if err = tx.Commit(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err = i.grants.RequestLaunch(ctx, InstallLaunchRequest{
		Cluster: i.cluster, Team: i.team, Member: string(member), Workspace: workspace, Session: run, Image: image,
		ControllerRevision: a.ControllerRevision, MembershipRevision: a.MembershipRevision, PermissionRevision: a.PermissionRevision,
	}); err != nil {
		return err
	}
	return ctx.Err()
}

func (i *installations) checkLaunch(ctx context.Context, tx *sql.Tx, g InstallLaunchGrant) error {
	p, e := g.Launch.Pin, g.Launch.Edit
	gen := p.Expected
	if p.PreviousGeneration != 0 {
		gen = p.PreviousGeneration
	}
	if p.Version != 1 || p.Action != "pin" || p.Scope != "launch" || p.AuthorizationRevision <= 0 ||
		p.Team != i.team || p.Cluster != i.cluster || p.Member == "" || p.Session == "" || p.Operation == "" || p.Expires <= time.Now().Unix() ||
		p.Owner != e.Owner || p.Draft == "" || p.Draft != e.Draft || e.Operation == "" || p.Operation == e.Operation ||
		e.Generation != gen || gen <= 0 || !vmimage.ValidDigest(p.ArgumentDigest) || !vmimage.ValidDigest(g.ImageDigest) ||
		g.Image == "" || !filepath.IsAbs(g.Launch.Dir) || g.AllowPrevious != (p.PreviousGeneration != 0) ||
		g.AllowPrevious && (p.PreviousDigest != g.ImageDigest || gen >= p.Expected) || !g.AllowPrevious && p.PreviousDigest != "" {
		return errInstallScope
	}
	a, err := i.access(ctx, tx, domain.MemberID(p.Member))
	if err != nil {
		return err
	}
	if p.MembershipRevision != a.MembershipRevision || p.ControllerRevision != a.ControllerRevision || g.EditorRevision != a.PermissionRevision {
		return errInstallScope
	}
	var run string
	if err = tx.QueryRowContext(ctx, `SELECT id FROM visible_runs WHERE id=? AND member_id=? AND adoption_needed=0`, p.Session, p.Member).Scan(&run); err != nil {
		return err
	}
	if p.Expires <= time.Now().Unix() {
		return errInstallScope
	}
	return nil
}

func (i *installations) reserve(ctx context.Context, tx *sql.Tx, job assistant.InstallJob) error {
	if err := i.recordReservation(ctx, tx, job); err != nil {
		return err
	}
	return i.grants.FenceEditor(ctx, tx, job)
}

func (i *installations) recordReservation(ctx context.Context, tx *sql.Tx, job assistant.InstallJob) error {
	request, err := json.Marshal(job.Edit)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO install_reservations(operation,request) VALUES(?,?)", job.Edit.Operation, request); err != nil {
		return err
	}
	return nil
}

func (i *installations) current(ctx context.Context, tx *sql.Tx, r draft.Request, t draftterminal.Transfer) (int64, workerrecovery.Target, error) {
	request, err := json.Marshal(r)
	if err != nil {
		return 0, workerrecovery.Target{}, err
	}
	var op string
	if err = tx.QueryRowContext(ctx, "SELECT operation FROM install_reservations WHERE operation=? AND request=?", r.Operation, request).Scan(&op); err != nil {
		return 0, workerrecovery.Target{}, err
	}
	return i.grants.Current(ctx, tx, r, t)
}
