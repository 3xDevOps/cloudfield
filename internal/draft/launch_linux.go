package draft

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

type Publication struct {
	Snapshot
	Session string
	Disk    vmimage.ProgramVersion
}

// ProgramSource resolves validated immutable evidence for the exact publication,
// including historical pins. Path may be empty after local cache eviction.
type ProgramSource interface {
	Source
	Program(context.Context, *sql.Tx, Request, Result) (publication Publication, path string, err error)
}

// PinProgram reserves the session before linking bytes in its private directory.
// Retry the same request and directory after a lost reply or local I/O error.
// Only a pinned result with a nil error supplies a disk. It grants no launch authority.
func (s *Store) PinProgram(ctx context.Context, r Request, dir string) (Result, vmimage.Disk, error) {
	return s.PinOnLaunch(ctx, r, dir, nil)
}

// PinOnLaunch runs finish only for an authorized launch still waiting on
// its edit. The approval receipt, publication and selection commit together.
// An explicit request for a previous version never finishes an edit.
func (s *Store) PinOnLaunch(ctx context.Context, r Request, dir string, finish func(context.Context, *sql.Tx, *Store) (Result, error)) (Result, vmimage.Disk, error) {
	source, ok := s.source.(ProgramSource)
	if !ok || r.Action != "pin" || dir == "" {
		return Result{}, vmimage.Disk{}, errors.New("invalid program request")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, vmimage.Disk{}, err
	}
	defer func() { _ = tx.Rollback() }()
	out, err := s.ApplyTx(ctx, tx, r)
	if err != nil {
		return Result{}, vmimage.Disk{}, err
	}
	if out.Status == "pending" && r.PreviousGeneration == 0 && finish != nil {
		receipt, finishErr := finish(ctx, tx, s)
		if finishErr != nil {
			return Result{}, vmimage.Disk{}, finishErr
		}
		if receipt.Version != 1 || receipt.Owner != r.Owner || receipt.Draft != r.Draft || receipt.Generation != r.Expected ||
			receipt.Replayed || receipt.Operation == r.Operation || receipt.Operation == "" {
			return Result{}, vmimage.Disk{}, errors.New("unexpected publication receipt")
		}
		if receipt.Status == "failed" && (receipt.Failure == "oversize" || receipt.Failure == "invalid") {
			// Preserve the measured rejection on retries of the same launch.
			out.Status, out.Failure, out.Total = "failed", receipt.Failure, receipt.Total
			raw, marshalErr := json.Marshal(out)
			if marshalErr != nil {
				return Result{}, vmimage.Disk{}, marshalErr
			}
			if _, err = tx.ExecContext(ctx, "UPDATE draft_operations SET result=? WHERE operation=?", raw, r.Operation); err != nil {
				return Result{}, vmimage.Disk{}, err
			}
			if err = s.source.Authorize(ctx, tx, r); err != nil {
				return Result{}, vmimage.Disk{}, err
			}
			if r.Expires <= time.Now().Unix() {
				return Result{}, vmimage.Disk{}, errors.New("draft request expired")
			}
			return out, vmimage.Disk{}, tx.Commit()
		}
		out, err = s.ApplyTx(ctx, tx, r)
		if err != nil {
			return Result{}, vmimage.Disk{}, err
		}
		if receipt.Status != "published" || out.Status != "pinned" || out.Digest != receipt.Digest || out.Total != receipt.Total {
			return Result{}, vmimage.Disk{}, errors.New("unexpected publication result")
		}
	}
	if out.Status != "pinned" {
		if out.Status != "pending" && out.Status != "failed" {
			return Result{}, vmimage.Disk{}, errors.New("invalid pin result")
		}
		return out, vmimage.Disk{}, tx.Commit()
	}
	gen := r.Expected
	if r.PreviousGeneration != 0 {
		gen = r.PreviousGeneration
		if out.Digest != r.PreviousDigest || gen >= r.Expected {
			return Result{}, vmimage.Disk{}, errors.New("invalid previous pin")
		}
	}
	if out.Owner != r.Owner || out.Draft != r.Draft || out.Operation != r.Operation || out.Generation != gen || gen <= 0 || !vmimage.ValidDigest(out.Digest) {
		return Result{}, vmimage.Disk{}, errors.New("invalid publication")
	}
	pub, path, err := source.Program(ctx, tx, r, out)
	if err != nil {
		return Result{}, vmimage.Disk{}, err
	}
	if err = ValidateImport(out, pub.Snapshot); err != nil {
		return Result{}, vmimage.Disk{}, err
	}
	disk := pub.Disk
	if pub.Session != r.Session ||
		disk.Version != 1 || disk.Team != r.Team || disk.Member != r.Member || disk.Generation != uint64(gen) ||
		disk.Size <= 0 || !vmimage.ValidDigest(disk.Digest) {
		return Result{}, vmimage.Disk{}, errors.New("invalid program evidence")
	}
	_, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS draft_programs (
 session TEXT PRIMARY KEY, operation TEXT UNIQUE, version INTEGER, cluster TEXT,
 team TEXT, member TEXT, draft TEXT, generation INTEGER, publication TEXT, total INTEGER,
 size INTEGER, digest TEXT)`)
	if err != nil {
		return Result{}, vmimage.Disk{}, err
	}
	if !out.Replayed {
		_, err = tx.ExecContext(ctx, `INSERT INTO draft_programs VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, r.Session, r.Operation, disk.Version, r.Cluster, r.Team, r.Member, r.Draft, gen, out.Digest, out.Total, disk.Size, disk.Digest)
		if err != nil {
			return Result{}, vmimage.Disk{}, err
		}
	}
	_, selected, err := SelectedProgram(ctx, tx, r)
	if err != nil {
		return Result{}, vmimage.Disk{}, err
	}
	if selected != disk || r.Expires <= time.Now().Unix() {
		return Result{}, vmimage.Disk{}, errors.New("program selection unavailable")
	}
	if err = tx.Commit(); err != nil {
		return Result{}, vmimage.Disk{}, err
	}
	local, err := vmimage.PinProgramDisk(ctx, dir, path, selected, disk)
	if err != nil {
		return Result{}, vmimage.Disk{}, err
	}
	if r.Expires <= time.Now().Unix() {
		return Result{}, vmimage.Disk{}, errors.New("draft request expired")
	}
	return out, local, nil
}

// SelectedProgram reads the exact receipt and program selection without
// pinning a new version. The caller must separately authorize the launch.
func SelectedProgram(ctx context.Context, tx *sql.Tx, pin Request) (Result, vmimage.ProgramVersion, error) {
	request, err := json.Marshal(pin)
	if err != nil {
		return Result{}, vmimage.ProgramVersion{}, err
	}
	var raw []byte
	var image string
	var total int64
	var disk vmimage.ProgramVersion
	err = tx.QueryRowContext(ctx, `SELECT o.result, p.publication, p.total, p.version, p.team, p.member, p.generation, p.size, p.digest
 FROM draft_programs p JOIN draft_operations o ON o.operation=p.operation
 WHERE p.session=? AND p.operation=? AND p.cluster=? AND p.draft=? AND o.request=?`,
		pin.Session, pin.Operation, pin.Cluster, pin.Draft, request).Scan(&raw, &image, &total,
		&disk.Version, &disk.Team, &disk.Member, &disk.Generation, &disk.Size, &disk.Digest)
	if err != nil {
		return Result{}, vmimage.ProgramVersion{}, err
	}
	gen := pin.Expected
	if pin.PreviousGeneration != 0 {
		gen = pin.PreviousGeneration
		if image != pin.PreviousDigest || gen >= pin.Expected {
			return Result{}, vmimage.ProgramVersion{}, errors.New("invalid previous pin")
		}
	}
	var out Result
	if json.Unmarshal(raw, &out) != nil || out.Status != "pinned" || out.Version != 1 || out.Failure != "" ||
		pin.Action != "pin" || out.Operation != pin.Operation || out.Owner != pin.Owner || out.Draft != pin.Draft ||
		out.Generation != gen || gen <= 0 || out.Total != total || out.Digest != image || !vmimage.ValidDigest(image) ||
		disk.Team != pin.Team || disk.Member != pin.Member || disk.Generation != uint64(gen) ||
		disk.Version != 1 || disk.Size <= 0 || !vmimage.ValidDigest(disk.Digest) {
		return Result{}, vmimage.ProgramVersion{}, errors.New("invalid program selection")
	}
	return out, disk, nil
}
