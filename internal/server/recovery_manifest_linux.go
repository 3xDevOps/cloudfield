package server

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	providerv1 "github.com/cloudfield-ai/cloudfield/wire/provider/v1"
	releasev1 "github.com/cloudfield-ai/cloudfield/wire/release/v1"
)

// RecoverySession identifies an approved publication and one timed capture.
// It conveys no launch or release authority.
type RecoverySession struct {
	Capture     releasev1.Capture
	Edit        string
	Pin         draft.Request
	Publication draft.Result
	Program     vmimage.ProgramVersion
}

// RecoverySession records the source selection while the approval is current.
// The original reservation must match the binding made before first boot.
func (s *Server) RecoverySession(ctx context.Context, c releasev1.Capture, r workerplacement.Reservation) (RecoverySession, error) {
	var none RecoverySession
	q := r.Request
	if s.installs == nil || c.Operator != r.Operator || c.Cell != q.Cell || c.Team != q.Team ||
		c.Controller != q.Controller || c.Worker != r.Worker || c.Run != q.Session ||
		c.Generation != q.Generation || c.CreateID != q.CreateID || c.Epoch < q.Epoch {
		return none, store.ErrConflict
	}
	tx, err := s.installs.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return none, err
	}
	defer func() { _ = tx.Rollback() }()
	p, err := s.installs.readSelection(ctx, tx, c.Run)
	if err != nil {
		return none, err
	}
	if p.Result.Digest != r.ImageDigest || p.Result.Team != c.Team {
		return none, store.ErrConflict
	}
	if err = matchInstallDestination(ctx, tx, r, p, false); err != nil {
		return none, err
	}
	if err = p.commit(tx); err != nil {
		return none, err
	}
	c.Challenge = [32]byte{}
	session := RecoverySession{c, p.Grant.Launch.Edit.Operation, p.Grant.Launch.Pin, p.Result, p.Disk}
	if !session.valid() {
		return none, store.ErrConflict
	}
	return session, nil
}

func (s RecoverySession) valid() bool {
	c := s.Capture
	if !guest.ValidCheckoutKey(c.Run) || c.Operator == "" || c.Cell == "" || c.Team == "" ||
		c.Epoch <= 0 || c.Generation <= 0 || c.Controller == "" || c.Worker == "" || c.CreateID == "" ||
		c.OperationID != timedReleaseID(domain.RunID(c.Run), c.Generation, c.Wake) || c.PauseID == "" || c.PauseSeq <= 0 {
		return false
	}
	for _, digest := range [][32]byte{c.OperationDigest, c.State, c.Park, c.Tree, c.Carry, c.Native} {
		if digest == ([32]byte{}) {
			return false
		}
	}
	return s.validPublication(c.Run, c.Team)
}

func (s RecoverySession) validPublication(run, team string) bool {
	pin, p, disk := s.Pin, s.Publication, s.Program
	return pin.Action == "pin" && pin.Session == run && pin.Owner == p.Owner && pin.Operation == p.Operation && pin.Draft == p.Draft &&
		p.Cluster != "" && p.Team == team && p.Member != "" && p.Version == 1 && p.Status == "pinned" && p.Failure == "" &&
		p.Draft != "" && p.Operation != "" && s.Edit != "" && s.Edit != p.Operation && p.Generation > 0 && vmimage.ValidDigest(p.Digest) &&
		disk.Team == p.Team && disk.Member == p.Member && disk.Generation == uint64(p.Generation) &&
		disk.Version == 1 && disk.Size > 0 && vmimage.ValidDigest(disk.Digest)
}

// RecoveryManifestDigest covers the complete independent source inventory.
// A delivery challenge is fresh even on retry and never identifies saved data.
func RecoveryManifestDigest(operator string, prior providerv1.Writer, inventory []RecoverySession) (string, error) {
	if len(inventory) == 0 {
		return "", store.ErrConflict
	}
	sessions := slices.Clone(inventory)
	slices.SortFunc(sessions, func(a, b RecoverySession) int { return strings.Compare(a.Capture.Run, b.Capture.Run) })
	for j, session := range sessions {
		c := session.Capture
		if !session.valid() || c.Operator != operator || c.Team != prior.TeamID || c.Cell != prior.Host.CellID ||
			session.Publication.Cluster != sessions[0].Publication.Cluster || j > 0 && sessions[j-1].Capture.Run == c.Run {
			return "", store.ErrConflict
		}
		sessions[j].Capture.Challenge = [32]byte{}
	}
	raw, err := json.Marshal(struct {
		Version  int
		Prior    providerv1.Writer
		Sessions []RecoverySession
	}{1, prior, sessions})
	if err != nil {
		return "", err
	}
	return providerv1.Digest(string(raw)), nil
}

// RecoveryCopy names an immutable controller cut and its two raw disks.
// Disk paths are relative to the cut and supplied by the independent reader.
type RecoveryCopy struct {
	DataDir, Image, Program string
}

// VerifyRecoveryManifest checks restored content against the signed move and
// the independent inventory. The caller still checks current writer authority,
// fencing, and fresh independent confirmation before removing any source.
func VerifyRecoveryManifest(ctx context.Context, doc string, key ed25519.PublicKey, want providerv1.Header, prior, destination providerv1.Writer, inventory []RecoverySession, copies map[string]RecoveryCopy) error {
	move, err := providerv1.OpenCutover(doc, key, want, prior, destination)
	if err != nil {
		return err
	}
	digest, err := RecoveryManifestDigest(want.Operator, prior, inventory)
	if err != nil {
		return err
	}
	if digest != move.RecoveryManifestDigest || len(copies) != len(inventory) {
		return store.ErrConflict
	}
	for _, session := range inventory {
		c := session.Capture
		c.Challenge = [32]byte{}
		cut, ok := copies[c.Run]
		if !ok {
			return store.ErrConflict
		}
		got, err := inspectRelease(ctx, cut.DataDir, c.OperationID, session.Publication.Digest)
		if err != nil {
			return err
		}
		if got != c {
			return store.ErrConflict
		}
		if err = verifySessionCapture(ctx, cut.DataDir, c, &session); err != nil {
			return err
		}
		if err = cut.checkDisks(ctx, session); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// The immutable journal must still resolve the original pin. Expiry and
// current permissions are checked separately before a launch.
func (s RecoverySession) checkSelection(ctx context.Context, db *store.DB) error {
	return s.checkPublication(ctx, db, nil)
}

func (s RecoverySession) checkPublication(ctx context.Context, db *store.DB, prior *workerplacement.Reservation) error {
	return db.AttachDraftJournal(ctx, func(journal *sql.DB) error {
		tx, err := journal.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		publication, program, err := draft.SelectedProgram(ctx, tx, s.Pin)
		if err != nil {
			return err
		}
		if publication != s.Publication || program != s.Program {
			return store.ErrConflict
		}
		if prior != nil {
			i := installations{InstallController: InstallController{cluster: publication.Cluster, team: publication.Team}}
			selected := installSelection{Result: publication, Disk: program}
			if err = i.readGrant(ctx, tx, "launch", s.Pin.Session, &selected.Grant); err != nil {
				return err
			}
			var editor InstallEditorGrant
			if err = i.readGrant(ctx, tx, "edit", publication.Member, &editor); err != nil {
				return err
			}
			if string(editor.Member) != publication.Member || editor.PermissionRevision != selected.Grant.EditorRevision ||
				editor.MembershipRevision != s.Pin.MembershipRevision || editor.ControllerRevision != s.Pin.ControllerRevision ||
				selected.Grant.Launch.Pin != s.Pin || selected.Grant.Launch.Edit.Operation != s.Edit || selected.Grant.ImageDigest != prior.ImageDigest {
				return store.ErrConflict
			}
			if err = matchInstallDestination(ctx, tx, *prior, selected, false); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

func (c RecoveryCopy) checkDisks(ctx context.Context, session RecoverySession) error {
	root, err := OpenCutRoot(c.DataDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	image, err := OpenCutFile(root, c.Image)
	if err != nil {
		return err
	}
	defer func() { _ = image.Close() }()
	if _, err = vmimage.CheckRawDisk(ctx, image, session.Publication.Digest); err != nil {
		return err
	}
	program, err := OpenCutFile(root, c.Program)
	if err != nil {
		return err
	}
	defer func() { _ = program.Close() }()
	size, err := vmimage.CheckRawDisk(ctx, program, session.Program.Digest)
	if err != nil {
		return err
	}
	if size != session.Program.Size {
		return store.ErrConflict
	}
	return nil
}
