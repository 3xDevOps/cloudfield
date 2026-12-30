package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

type installCompletion struct {
	Edit    draftterminal.Edit
	Request draft.Request
	Env     []string
	Dir     string
}

func (c installCompletion) matches(original draft.Request) bool {
	r := c.Request
	if editorEdit(original) != c.Edit || r.Owner != original.Owner || r.Session != original.Session || r.Draft != original.Draft ||
		r.Version != 1 || r.Scope != "edit" || r.Expected != c.Edit.Generation || r.Operation == "" || r.Operation == original.Operation ||
		!vmimage.ValidDigest(r.ArgumentDigest) || r.Expires <= time.Now().Unix() || r.PreviousGeneration != 0 || r.PreviousDigest != "" {
		return false
	}
	if r.Action == "interrupt" {
		return c.Env == nil && c.Dir == "" && r.ControllerRevision >= original.ControllerRevision
	}
	want := original
	want.Operation, want.Action, want.ArgumentDigest, want.Expires = r.Operation, "finish", r.ArgumentDigest, r.Expires
	want.Expected++
	if want != r || c.Env == nil || !utf8.ValidString(c.Dir) || strings.IndexByte(c.Dir, 0) >= 0 ||
		c.Dir != "" && (!filepath.IsAbs(c.Dir) || filepath.Clean(c.Dir) != c.Dir) {
		return false
	}
	seen := make(map[string]bool)
	for _, v := range c.Env {
		k, _, ok := strings.Cut(v, "=")
		if !ok || k == "" || seen[k] || strings.IndexByte(v, 0) >= 0 || !utf8.ValidString(v) {
			return false
		}
		seen[k] = true
	}
	return true
}

// GrantInstallCompletion records an independent decision for one editor.
// Defaults come from the approved image configuration, never a session.
func (s *Server) GrantInstallCompletion(ctx context.Context, e draftterminal.Edit, r draft.Request, env []string, dir string) error {
	i := s.installs
	if i == nil || i.editors == nil || e.Cluster != i.cluster || e.Team != i.team {
		return errInstallScope
	}
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	job, removed, err := editorJob(ctx, tx, e)
	if err != nil {
		return err
	}
	c := installCompletion{e, r, env, dir}
	if !removed || !c.matches(job.Edit) {
		return errInstallScope
	}
	route, err := RetainedEditor(ctx, tx, job.Edit)
	if err != nil {
		return err
	}
	if r.Action == "finish" {
		current, pickErr := i.installs.Pickup(ctx, tx, e)
		if pickErr != nil {
			return pickErr
		}
		if job != current || !route.Point.Clean {
			return errInstallScope
		}
	} else if _, err = i.checkIdentity(ctx, tx, interruptAuthority(r)); err != nil {
		return err
	}
	if err = i.grant(ctx, tx, r.Action, e.Operation, r.AuthorizationRevision, c); err != nil {
		return err
	}
	return tx.Commit()
}

func interruptAuthority(stop draft.Request) assistant.InstallAuthority {
	return assistant.InstallAuthority{Cluster: stop.Cluster, Team: stop.Team, Member: domain.MemberID(stop.Member), Session: stop.Session,
		ControllerRevision: stop.ControllerRevision, PermissionRevision: stop.AuthorizationRevision, MembershipRevision: stop.MembershipRevision}
}

func (i *installations) approvedFinish(ctx context.Context, tx *sql.Tx, e draftterminal.Edit) (assistant.InstallJob, installCompletion, error) {
	var c installCompletion
	// ApplyTx reauthorizes after Finish has cleared the active editor.
	// The original job and grant must still match on both reads.
	job, removed, err := editorJob(ctx, tx, e)
	if err != nil {
		return assistant.InstallJob{}, c, err
	}
	if !removed {
		return assistant.InstallJob{}, c, errInstallScope
	}
	if err = i.installs.CheckEdit(ctx, tx, job); err != nil {
		return assistant.InstallJob{}, c, err
	}
	if err = i.readGrant(ctx, tx, "finish", e.Operation, &c); err != nil {
		return assistant.InstallJob{}, installCompletion{}, err
	}
	if c.Edit != e || c.Request.Action != "finish" || !c.matches(job.Edit) {
		return assistant.InstallJob{}, installCompletion{}, errInstallScope
	}
	return job, c, nil
}

func (s *Server) InstallApproval(ctx context.Context, e draftterminal.Edit) (assistant.InstallJob, draft.Request, []string, string, error) {
	var job assistant.InstallJob
	i := s.installs
	if i == nil || i.editors == nil {
		return job, draft.Request{}, nil, "", errInstallScope
	}
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return job, draft.Request{}, nil, "", err
	}
	defer func() { _ = tx.Rollback() }()
	live, c, err := i.approvedFinish(ctx, tx, e)
	if err != nil {
		return job, draft.Request{}, nil, "", err
	}
	pending, err := i.installs.Pickup(ctx, tx, e)
	if err != nil {
		return job, draft.Request{}, nil, "", err
	}
	if pending != live {
		return job, draft.Request{}, nil, "", errInstallScope
	}
	if err = tx.Commit(); err != nil {
		return job, draft.Request{}, nil, "", err
	}
	return live, c.Request, c.Env, c.Dir, nil
}

// ReadInstallInterrupt binds the original worker and its retained capture
// to the current interrupt decision. The caller independently verifies
// the worker's stop receipt and the active writer, including on replay.
func ReadInstallInterrupt(ctx context.Context, tx *sql.Tx, original, stop draft.Request) (EditorRoute, error) {
	var raw []byte
	if tx == nil || stop.Action != "interrupt" {
		return EditorRoute{}, errInstallScope
	}
	if err := tx.QueryRowContext(ctx, `SELECT terms FROM install_grants WHERE cluster=? AND team=? AND scope='interrupt'
 AND subject=? AND revision=? AND revoked=0`, original.Cluster, original.Team, original.Operation, stop.AuthorizationRevision).Scan(&raw); err != nil {
		return EditorRoute{}, err
	}
	var grant installCompletion
	if json.Unmarshal(raw, &grant) != nil || grant.Request != stop || !grant.matches(original) {
		return EditorRoute{}, errInstallScope
	}
	return RetainedEditor(ctx, tx, original)
}

func (s *Server) StopInstall(ctx context.Context, e draftterminal.Edit) (draft.Result, error) {
	i := s.installs
	if i == nil || i.editors == nil {
		return draft.Result{}, errInstallScope
	}
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return draft.Result{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var c installCompletion
	if err = i.readGrant(ctx, tx, "interrupt", e.Operation, &c); err != nil {
		return draft.Result{}, err
	}
	if c.Edit != e {
		return draft.Result{}, errInstallScope
	}
	if err = tx.Commit(); err != nil {
		return draft.Result{}, err
	}
	return s.InterruptInstall(ctx, e, c.Request)
}
