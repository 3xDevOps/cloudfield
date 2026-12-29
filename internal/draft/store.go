package draft

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

const limit = 32_000_000_000

type Owner struct{ Cluster, Team, Member string }

type Request struct {
	PreviousGeneration int64
	PreviousDigest     string
	Owner
	Version                                                       int
	ControllerRevision, MembershipRevision, AuthorizationRevision int64
	Session, Draft, Operation, Scope, Action, ArgumentDigest      string
	Expected, Expires                                             int64
}

type Result struct {
	Replayed bool `json:"-"`
	Version  int
	Owner
	Draft, Operation, Status, Failure, Digest string
	Generation, Total                         int64
}

// Snapshot describes a sealed copy of the durable draft, measured uncompressed.
type Snapshot struct {
	Owner
	Draft, Digest            string
	Generation, OS, Programs int64
	Complete, Verified       bool
}

// Source checks the full request against current authority in the transaction.
// Authorize is read-only, including on retries after consumption.
// Enqueue conditionally consumes authorization and inserts work in tx.
// It must not execute work before commit.
// Snapshot reads existing evidence only. The terminal adapter fences writers
// by generation and retains the mutable volume independently of the worker.
type Source interface {
	// AuthorizePrevious checks consent for this draft generation and exact publication.
	AuthorizePrevious(context.Context, *sql.Tx, Request) error
	Enqueue(context.Context, *sql.Tx, Request, int64) error
	Authorize(context.Context, *sql.Tx, Request) error
	Snapshot(context.Context, *sql.Tx, Request) (Snapshot, error)
}

type Store struct {
	db     *sql.DB
	source Source
}

func New(ctx context.Context, db *sql.DB, source Source) (*Store, error) {
	if source == nil {
		return nil, errors.New("missing draft source")
	}
	_, err := db.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS drafts (
 cluster TEXT, team TEXT, member TEXT, draft TEXT, generation INTEGER,
 editor TEXT, published INTEGER DEFAULT 0, total INTEGER DEFAULT 0, digest TEXT DEFAULT '',
 PRIMARY KEY(cluster,team,member));
 CREATE TABLE IF NOT EXISTS draft_operations (
 operation TEXT PRIMARY KEY, request BLOB, result BLOB);`)
	if err != nil {
		return nil, err
	}
	return &Store{db, source}, nil
}

func (s *Store) Apply(ctx context.Context, r Request) (Result, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback()
	out, err := s.ApplyTx(ctx, tx, r)
	if err != nil {
		return Result{}, err
	}
	if err = tx.Commit(); err != nil {
		return Result{}, err
	}
	return out, nil
}

// ApplyTx requires a transaction on the same database. Roll back on error.
// The store enqueues fresh edits. Callers must not enqueue them again.
func (s *Store) ApplyTx(ctx context.Context, tx *sql.Tx, r Request) (Result, error) {
	if r.Version != 1 || r.Cluster == "" || r.Team == "" || r.Member == "" ||
		r.ControllerRevision <= 0 || r.MembershipRevision <= 0 || r.AuthorizationRevision <= 0 ||
		r.Session == "" || r.Draft == "" || r.Operation == "" || r.Scope == "" ||
		!vmimage.ValidDigest(r.ArgumentDigest) || r.Expected < 0 || r.Expires <= time.Now().Unix() {
		return Result{}, errors.New("invalid draft request")
	}
	if r.PreviousGeneration != 0 || r.PreviousDigest != "" {
		if r.Action != "pin" || r.PreviousGeneration <= 0 || !vmimage.ValidDigest(r.PreviousDigest) {
			return Result{}, errors.New("invalid previous publication")
		}
	}
	if (r.Action == "pin" && r.Scope != "launch") || (r.Action != "pin" && r.Scope != "edit") {
		return Result{}, errors.New("invalid draft scope")
	}
	switch r.Action {
	case "edit", "finish", "interrupt", "pin":
	default:
		return Result{}, errors.New("unknown draft action")
	}
	// Take the SQLite writer lock before reading either the receipt or the pin.
	_, err := tx.ExecContext(ctx, "INSERT INTO draft_operations(operation) VALUES (?) ON CONFLICT DO NOTHING", r.Operation)
	if err != nil {
		return Result{}, err
	}
	if err = s.source.Authorize(ctx, tx, r); err != nil {
		return Result{}, err
	}
	var request, result []byte
	if err = tx.QueryRowContext(ctx, "SELECT request,result FROM draft_operations WHERE operation=?", r.Operation).Scan(&request, &result); err != nil {
		return Result{}, err
	}
	var out Result
	if request != nil {
		var original Request
		if json.Unmarshal(request, &original) != nil || original != r || json.Unmarshal(result, &out) != nil || out.Version != 1 {
			return Result{}, errors.New("draft operation mismatch")
		}
		out.Replayed = out.Status != "pending"
	}
	if !out.Replayed {
		request, err = json.Marshal(r)
		if err != nil {
			return Result{}, err
		}
		var check Request
		if json.Unmarshal(request, &check) != nil || check != r {
			return Result{}, errors.New("invalid draft encoding")
		}
		out, err = s.transition(ctx, tx, r)
		if err != nil {
			return Result{}, err
		}
		result, err = json.Marshal(out)
		if err != nil {
			return Result{}, err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE draft_operations SET request=?,result=? WHERE operation=?", request, result, r.Operation); err != nil {
			return Result{}, err
		}
	}
	if err = s.source.Authorize(ctx, tx, r); err != nil {
		return Result{}, err
	}
	if !out.Replayed && out.Status == "editing" {
		if err = s.source.Enqueue(ctx, tx, r, out.Generation); err != nil {
			return Result{}, err
		}
	}
	if r.Expires <= time.Now().Unix() {
		return Result{}, errors.New("draft request expired")
	}
	return out, nil
}

func (s *Store) transition(ctx context.Context, tx *sql.Tx, r Request) (Result, error) {
	out := Result{Version: 1, Owner: r.Owner, Draft: r.Draft, Operation: r.Operation, Generation: r.Expected, Status: "failed"}
	var id, editor, digest string
	var generation, published, total int64
	err := tx.QueryRowContext(ctx, `SELECT draft,generation,editor,published,total,digest FROM drafts WHERE cluster=? AND team=? AND member=?`, r.Cluster, r.Team, r.Member).Scan(&id, &generation, &editor, &published, &total, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		if r.Action != "edit" || r.Expected != 0 {
			out.Failure = "missing"
			return out, nil
		}
		id = r.Draft
	} else if err != nil {
		return Result{}, err
	}
	if id != r.Draft || generation != r.Expected {
		out.Failure = "stale"
		return out, nil
	}
	switch r.Action {
	case "pin":
		if editor != "" {
			out.Status = "pending"
			return out, nil
		}
		if published == 0 {
			out.Failure = "unavailable"
			return out, nil
		}
		if r.PreviousGeneration != 0 {
			if published >= generation || r.PreviousGeneration != published || r.PreviousDigest != digest {
				out.Failure = "stale"
				return out, nil
			}
			if err := s.source.AuthorizePrevious(ctx, tx, r); err != nil {
				return Result{}, err
			}
		} else if published != generation {
			out.Failure = "selection-required"
			return out, nil
		}
		out.Status, out.Generation, out.Total, out.Digest = "pinned", published, total, digest
		return out, nil
	case "edit":
		if editor != "" || generation == math.MaxInt64 {
			out.Failure = "busy"
			return out, nil
		}
		generation++
		editor = r.Session
		out.Status, out.Generation = "editing", generation
	case "finish", "interrupt":
		if editor == "" || (r.Action == "finish" && editor != r.Session) {
			out.Failure = "inactive"
			return out, nil
		}
		editor = ""
		out.Failure = "interrupted"
		if r.Action == "finish" {
			snap, err := s.source.Snapshot(ctx, tx, r)
			if err != nil {
				return Result{}, err
			}
			out.Failure = "invalid"
			if snap.Owner == r.Owner && snap.Draft == id && snap.Generation == generation && snap.OS > 0 && snap.Programs >= 0 && snap.Programs <= math.MaxInt64-snap.OS {
				out.Total = snap.OS + snap.Programs
				if out.Total > limit {
					out.Failure = "oversize"
				} else if snap.Complete && snap.Verified && vmimage.ValidDigest(snap.Digest) {
					published, total, digest = generation, out.Total, snap.Digest
					out.Status, out.Failure, out.Digest = "published", "", digest
				}
			}
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO drafts(cluster,team,member,draft,generation,editor,published,total,digest)
 VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(cluster,team,member) DO UPDATE SET
 generation=excluded.generation,editor=excluded.editor,published=excluded.published,total=excluded.total,digest=excluded.digest`, r.Cluster, r.Team, r.Member, id, generation, editor, published, total, digest)
	return out, err
}
