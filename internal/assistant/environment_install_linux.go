package assistant

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// InstallRequest describes the proposed change. Identity, permission,
// operation ID, digest of the arguments and deadline come from the server.
type InstallRequest = tools.InstallRequest

// EnvironmentInstalls shares a database with the draft journal and worker.
type EnvironmentInstalls struct {
	db      *sql.DB
	records environmentRecords
	edits   *draft.Store
}

// NewEnvironmentInstalls opts a server into persistent installs. current
// must independently resolve the grant, revisions and Assistant context
// for the authenticated member inside the supplied transaction.
func NewEnvironmentInstalls(ctx context.Context, db *sql.DB, current func(context.Context, *sql.Tx, domain.MemberID) (InstallAccess, error)) (*EnvironmentInstalls, error) {
	records, err := newEnvironmentRecords(ctx, db, current)
	if err != nil {
		return nil, err
	}
	edits, err := draft.New(ctx, db, environmentSource{records})
	if err != nil {
		return nil, err
	}
	return &EnvironmentInstalls{db: db, records: records, edits: edits}, nil
}

// RequestInstall runs only for the authenticated member's own Assistant
// turn. A session-local install leaves the persistent environment alone.
func (s *Service) RequestInstall(ctx context.Context, actor domain.MemberID, request InstallRequest) (*protocol.AssistantConfirmation, error) {
	return s.requestInstall(ctx, actor, "", request)
}

func (s *Service) bindInstallTool(m *member, srv *tools.Server, adapter string) {
	srv.ProposeInstall = func(ctx context.Context, proposal tools.InstallProposal) (tools.InstallReply, error) {
		if proposal.Adapter != adapter || !proposal.Persistent {
			return tools.InstallReply{}, ErrInstallDenied
		}
		m.mu.Lock()
		turn := m.running
		sent := m.sentOn != nil && m.sentOn.tools == srv && m.sentOn == m.liveLocked() && m.trustedInstallTurnLocked()
		m.mu.Unlock()
		if !sent {
			return tools.InstallReply{}, ErrInstallDenied
		}
		// A pending install can only be decided in this exact turn.
		changes, stop := m.updates()
		defer stop()
		card, err := s.requestInstall(ctx, m.id, turn, proposal.InstallRequest)
		if err != nil {
			return tools.InstallReply{}, err
		}
		for card.State == protocol.AssistantCardPending {
			select {
			case <-ctx.Done():
				return tools.InstallReply{}, ctx.Err()
			case <-changes:
			case <-time.After(time.Until(card.ExpiresAt)):
			}
			card, err = s.cfg.Installs.Card(ctx, m.id, card.ID)
			if err != nil {
				return tools.InstallReply{}, err
			}
		}
		return tools.InstallReply{ID: card.ID, State: card.State}, nil
	}
}

func (s *Service) requestInstall(ctx context.Context, actor domain.MemberID, turn string, request InstallRequest) (*protocol.AssistantConfirmation, error) {
	if !request.Persistent {
		return nil, nil
	}
	installs := s.cfg.Installs
	if installs == nil || !s.cfg.Sandbox || actor == "" {
		return nil, ErrInstallDenied
	}
	m := s.member(actor)
	m.raising.Lock()
	defer m.raising.Unlock()
	if err := s.refuseOff(ctx, actor); err != nil {
		return nil, err
	}
	if s.outsideRead(ctx, m) {
		return nil, ErrInstallDenied
	}
	tx, err := installs.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	records := installs.records
	live, err := records.current(ctx, tx, actor)
	if err != nil {
		return nil, err
	}
	if !live.Granted || !live.TrustedTurn || live.OutsideRead || turn != "" && live.Turn != turn {
		return nil, ErrInstallDenied
	}
	op := environmentOperation{
		InstallAuthority: live.InstallAuthority, ID: InstallCardPrefix + rand.Text(), Action: "install", Draft: request.Draft,
		Package: request.Package, Version: request.Version, Digest: request.Digest,
		Generation: request.Generation, Expires: records.now().Add(confirmTTL).Unix(),
	}
	op.ArgumentDigest = op.argumentDigest()
	card, err := records.issue(ctx, tx, s, m, op, live.Turn)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	s.InstallChanged(actor)
	return &card.AssistantConfirmation, nil
}

func (s *Service) confirmInstall(ctx context.Context, m *member, id string, approve bool) error {
	m.raising.Lock()
	defer m.raising.Unlock()
	if err := s.refuseOff(ctx, m.id); err != nil {
		return err
	}
	if s.outsideRead(ctx, m) {
		return ErrInstallDenied
	}
	_, err := s.cfg.Installs.Decide(ctx, m.id, id, approve)
	if errors.Is(err, ErrInstallDenied) || errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", ErrNoConfirmation, id)
	}
	if err != nil {
		return fmt.Errorf("assistant: decide environment install: %w", err)
	}
	s.InstallChanged(m.id)
	return nil
}

// InstallChanged refreshes the member's status after an install transaction
// commits. A worker must call it after publication, outside the transaction.
func (s *Service) InstallChanged(actor domain.MemberID) {
	if s.cfg.Sandbox && s.cfg.Installs != nil {
		s.member(actor).notify()
		s.cardsChanged(actor)
	}
}

// Decide records one member decision. Approval and any resulting edit
// reservation commit together. A decline returns an empty result.
func (i *EnvironmentInstalls) Decide(ctx context.Context, actor domain.MemberID, id string, approve bool) (draft.Result, error) {
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return draft.Result{}, err
	}
	defer func() { _ = tx.Rollback() }()
	op, err := i.records.load(ctx, tx, id, false)
	if err != nil {
		return draft.Result{}, err
	}
	if err = i.records.decide(ctx, tx, actor, op, approve); err != nil {
		return draft.Result{}, err
	}
	var out draft.Result
	if approve {
		out, err = op.applyInstall(ctx, tx, i.edits, actor)
		if err != nil {
			return draft.Result{}, err
		}
	}
	if !approve || out.Status == "failed" {
		if err = op.recordLatest(ctx, tx); err != nil {
			return draft.Result{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return draft.Result{}, err
	}
	return out, nil
}

// Card includes the member's durable publication outcome, if one exists.
func (i *EnvironmentInstalls) Card(ctx context.Context, actor domain.MemberID, id string) (*protocol.AssistantConfirmation, error) {
	return i.records.memberCard(ctx, i.db, actor, id)
}

func (i *EnvironmentInstalls) clearRecent(ctx context.Context, actor domain.MemberID) error {
	_, err := i.db.ExecContext(ctx, "DELETE FROM install_recent WHERE member=?", actor)
	return err
}

// Cards shows this member's active installs and the newest closed card.
// Authorization is checked in the same snapshot as the list.
func (i *EnvironmentInstalls) Cards(ctx context.Context, actor domain.MemberID) ([]protocol.AssistantConfirmation, error) {
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT id FROM install_cards LEFT JOIN install_jobs USING(id)
 WHERE revoked=0 AND CASE WHEN json_valid(CAST(terms AS TEXT))
   THEN json_extract(CAST(terms AS TEXT),'$.Member') END=?
 AND (claimed=1 AND result IS NULL OR
      decision IS NULL AND json_extract(CAST(terms AS TEXT),'$.Expires')>? OR
      id=(SELECT id FROM install_recent WHERE member=?))
 ORDER BY created_ns,id`, actor, i.records.now().Unix(), actor)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var cards []protocol.AssistantConfirmation
	for _, id := range ids {
		card, err := i.records.memberCardTx(ctx, tx, actor, id)
		if errors.Is(err, ErrInstallDenied) || errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		cards = append(cards, *card)
	}
	return cards, nil
}

// InstallJob is the exact approved work for a reserved editor.
type InstallJob struct {
	Edit                     draft.Request
	Package, Version, Digest string
}

// Pending lists unfinished edits, including those already reserved before
// a restart. Only Reserve can grant work to a new editor.
func (i *EnvironmentInstalls) Pending(ctx context.Context) ([]draftterminal.Edit, error) {
	rows, err := i.db.QueryContext(ctx, `SELECT id,generation,payload FROM install_jobs JOIN install_cards USING(id)
 WHERE result IS NULL AND claimed=1 AND decision=1 AND revoked=0 AND failure='' AND terms=payload
 ORDER BY created_ns,id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var edits []draftterminal.Edit
	for rows.Next() {
		var id string
		var generation int64
		var raw []byte
		if err = rows.Scan(&id, &generation, &raw); err != nil {
			return nil, err
		}
		var op environmentOperation
		if json.Unmarshal(raw, &op) != nil || op.ID != id || op.Generation+1 != generation {
			return nil, ErrInstallDenied
		}
		edits = append(edits, op.reservation())
	}
	return edits, rows.Err()
}

// MarkPlacing records the attempt before the placer can contact a holder.
// A retry must find the same session's durable placement request.
func (i *EnvironmentInstalls) MarkPlacing(ctx context.Context, tx *sql.Tx, edit draftterminal.Edit, recorded bool) error {
	var id string
	return tx.QueryRowContext(ctx, `UPDATE install_queue SET placing=1
 WHERE id=? AND generation=? AND placing=? AND payload=(SELECT payload FROM install_jobs WHERE id=? AND result IS NULL)
 RETURNING id`, edit.Operation, edit.Generation, recorded, edit.Operation).Scan(&id)
}

func (i *EnvironmentInstalls) takeQueued(ctx context.Context, tx *sql.Tx, edit draftterminal.Edit) (InstallJob, bool, error) {
	job, err := i.Pickup(ctx, tx, edit)
	if err != nil {
		return InstallJob{}, false, err
	}
	var placing bool
	if err = tx.QueryRowContext(ctx, `DELETE FROM install_queue
 WHERE id=? AND generation=? AND payload=(SELECT payload FROM install_jobs WHERE id=? AND result IS NULL)
 RETURNING placing`, edit.Operation, edit.Generation, edit.Operation).Scan(&placing); err != nil {
		return InstallJob{}, false, err
	}
	return job, placing, nil
}

// ExpireQueued retires only an edit that never reached a worker. A placement
// hold may exist outside the journal. Its cancellation must be safe to retry.
func (i *EnvironmentInstalls) ExpireQueued(ctx context.Context, edit draftterminal.Edit,
	check func(context.Context, *sql.Tx, InstallJob, bool) error, release func(context.Context, InstallJob) error) error {
	if check == nil {
		return ErrInstallDenied
	}
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	job, placing, err := i.takeQueued(ctx, tx, edit)
	if err != nil {
		return err
	}
	if job.Edit.Expires > i.records.now().Unix() {
		return ErrInstallDenied
	}
	if err = check(ctx, tx, job, placing); err != nil {
		return err
	}
	if placing {
		if release == nil {
			return ErrInstallDenied
		}
		// Return the hold outside the database lock. Consume the marker
		// only if the same job and grant still own it after the reply.
		if err = tx.Rollback(); err != nil {
			return err
		}
		if err = release(ctx, job); err != nil {
			return err
		}
		next, beginErr := i.db.BeginTx(ctx, nil)
		if beginErr != nil {
			return beginErr
		}
		tx = next
		current, marked, readErr := i.takeQueued(ctx, tx, edit)
		if readErr != nil {
			return readErr
		}
		if !marked || current != job {
			return ErrInstallDenied
		}
		if err = check(ctx, tx, current, marked); err != nil {
			return err
		}
	}
	op, err := (environmentSource{i.records}).committedEdit(ctx, tx, edit)
	if err != nil {
		return err
	}
	if op.edit() != job.Edit || op.Expires > i.records.now().Unix() {
		return ErrInstallDenied
	}
	var generation int64
	if err = tx.QueryRowContext(ctx, `UPDATE drafts SET editor=''
 WHERE cluster=? AND team=? AND member=? AND draft=? AND generation=? AND editor=? AND published<generation
 RETURNING generation`, edit.Cluster, edit.Team, edit.Member, edit.Draft, edit.Generation, op.Session).Scan(&generation); err != nil {
		return err
	}
	if err = i.records.completeInstall(ctx, tx, environmentResult{Schema: 1, Operation: op, Generation: generation, Status: "expired"}); err != nil {
		return err
	}
	return tx.Commit()
}

// Reserve returns work only after the worker reservation commits. reserve
// must fence its writer and consume the exact edit operation once in tx.
// It must not dispatch work itself.
func (i *EnvironmentInstalls) Reserve(ctx context.Context, edit draftterminal.Edit, reserve func(context.Context, *sql.Tx, InstallJob) error) (InstallJob, error) {
	if reserve == nil {
		return InstallJob{}, ErrInstallDenied
	}
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return InstallJob{}, err
	}
	defer func() { _ = tx.Rollback() }()
	job, _, err := i.takeQueued(ctx, tx, edit)
	if err != nil {
		return InstallJob{}, err
	}
	if err = reserve(ctx, tx, job); err != nil {
		return InstallJob{}, err
	}
	current, err := i.Pickup(ctx, tx, edit)
	if err != nil {
		return InstallJob{}, err
	}
	if current != job || job.Edit.Expires <= i.records.now().Unix() {
		return InstallJob{}, ErrInstallDenied
	}
	if err = tx.Commit(); err != nil {
		return InstallJob{}, err
	}
	return job, nil
}

// Pickup rechecks a pending job in the controller's transaction. On retry
// the controller must also verify its existing reservation and writer fence.
func (i *EnvironmentInstalls) Pickup(ctx context.Context, tx *sql.Tx, edit draftterminal.Edit) (InstallJob, error) {
	if tx == nil {
		return InstallJob{}, ErrInstallDenied
	}
	op, err := (environmentSource{i.records}).committedEdit(ctx, tx, edit)
	if err != nil {
		return InstallJob{}, err
	}
	var id string
	err = tx.QueryRowContext(ctx, `SELECT j.id FROM drafts d JOIN install_jobs j ON j.generation=d.generation
 WHERE d.cluster=? AND d.team=? AND d.member=? AND d.draft=? AND d.editor=?
 AND d.generation=? AND d.published<d.generation AND j.id=? AND j.result IS NULL`,
		edit.Cluster, edit.Team, edit.Member, edit.Draft, op.Session, edit.Generation, edit.Operation).Scan(&id)
	if err != nil {
		return InstallJob{}, err
	}
	return InstallJob{Edit: op.edit(), Package: op.Package, Version: op.Version, Digest: op.Digest}, nil
}

// CheckEdit also accepts an interrupted edit for recovery of its partial disk.
func (i *EnvironmentInstalls) CheckEdit(ctx context.Context, tx *sql.Tx, job InstallJob) error {
	r := job.Edit
	e := draftterminal.Edit{Owner: r.Owner, Draft: r.Draft, Operation: r.Operation, Generation: r.Expected + 1}
	op, err := (environmentSource{i.records}).committedEdit(ctx, tx, e)
	if err != nil {
		return err
	}
	if op.edit() != r || op.Package != job.Package || op.Version != job.Version || op.Digest != job.Digest {
		return ErrInstallDenied
	}
	return nil
}

// CheckPublication verifies the approval for the pinned generation, which
// may predate the current draft. The caller separately authorizes the launch.
func (i *EnvironmentInstalls) CheckPublication(ctx context.Context, tx *sql.Tx, edit draftterminal.Edit, out draft.Result) error {
	if tx == nil || out.Version != 1 || out.Status != "pinned" || out.Failure != "" ||
		out.Operation == "" || out.Operation == edit.Operation || out.Owner != edit.Owner || out.Draft != edit.Draft {
		return ErrInstallDenied
	}
	op, err := claimedEdit(ctx, tx, edit, false)
	if err != nil {
		return err
	}
	live, err := i.records.current(ctx, tx, op.Member)
	if err != nil {
		return err
	}
	if !live.Granted || live.OutsideRead || live.Member != op.Member || live.Team != op.Team || live.Cluster != op.Cluster || live.Session != op.Session {
		return ErrInstallDenied
	}
	result, err := storedOutcome(ctx, tx, op)
	if err != nil {
		return err
	}
	if result.Status != "published" || result.InterruptedBy != (InstallAuthority{}) || result.Generation != out.Generation || result.Digest != out.Digest || result.UncompressedBytes != out.Total {
		return ErrInstallDenied
	}
	return nil
}

// Publisher binds capture, recovery and completion to the claimed edit.
// current still checks the worker fence and reservation. source separately
// authorizes each launch and finish, and supplies the sealed evidence.
func (i *EnvironmentInstalls) Publisher(ctx context.Context, edit draftterminal.Edit, objects *artifact.Folder, current draftterminal.Current, source draftterminal.Publications) (draftterminal.Publisher, error) {
	if current == nil || source == nil || edit.Cluster == "" || edit.Team == "" || edit.Member == "" {
		return draftterminal.Publisher{}, ErrInstallDenied
	}
	approvals := environmentSource{i.records}
	guard := func(ctx context.Context, tx *sql.Tx, r draft.Request, t draftterminal.Transfer) (int64, workerrecovery.Target, error) {
		if t.Edit != edit {
			return 0, workerrecovery.Target{}, ErrInstallDenied
		}
		op, err := approvals.committedEdit(ctx, tx, edit)
		if err != nil {
			return 0, workerrecovery.Target{}, err
		}
		if op.edit() != r {
			return 0, workerrecovery.Target{}, ErrInstallDenied
		}
		return current(ctx, tx, r, t)
	}
	journal, err := draftterminal.NewJournal(ctx, i.db, edit.Owner, objects, guard)
	if err != nil {
		return draftterminal.Publisher{}, err
	}
	return draftterminal.Publisher{Journal: journal, Source: source, Complete: func(ctx context.Context, tx *sql.Tx, store *draft.Store, r draft.Request) (draft.Result, error) {
		if r.Action != "finish" {
			return draft.Result{}, ErrInstallDenied
		}
		return approvals.finishInstall(ctx, tx, store, edit, r)
	}}, nil
}
