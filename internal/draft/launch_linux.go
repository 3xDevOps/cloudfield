package draft

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

type Publication struct {
	Cluster, Draft, Digest, Session string
	Version                         int
	Total                           int64
	Disk                            vmimage.ProgramVersion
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
	source, ok := s.source.(ProgramSource)
	if !ok || r.Action != "pin" || dir == "" {
		return Result{}, vmimage.Disk{}, errors.New("invalid program request")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, vmimage.Disk{}, err
	}
	defer tx.Rollback()
	out, err := s.ApplyTx(ctx, tx, r)
	if err != nil {
		return Result{}, vmimage.Disk{}, err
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
	disk := pub.Disk
	if pub.Session != r.Session || pub.Version != out.Version || pub.Total != out.Total || out.Total <= 0 ||
		pub.Cluster != r.Cluster || pub.Draft != r.Draft || pub.Digest != out.Digest ||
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
	var selected vmimage.ProgramVersion
	err = tx.QueryRowContext(ctx, `SELECT version,team,member,generation,size,digest FROM draft_programs
 WHERE session=? AND operation=? AND cluster=? AND draft=? AND publication=? AND total=?`, r.Session, r.Operation, r.Cluster, r.Draft, out.Digest, out.Total).Scan(&selected.Version, &selected.Team, &selected.Member, &selected.Generation, &selected.Size, &selected.Digest)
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
