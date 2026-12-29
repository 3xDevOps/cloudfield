package server

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/children"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/evidence"
	"github.com/cloudfield-ai/cloudfield/internal/overlap"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The per-run authenticated transport remains available independently of the
// conflict-coordination policy. Disabled coordination still blocks peer/radar
// and lifecycle-report actions without removing run identity.
func init() {
	registerService("coord", func(d Deps) (Service, error) {
		mail, ok := d.Store.(store.MessageStore)
		if !ok {
			return nil, errors.New("coordination needs a store with the session mailbox")
		}
		questions, ok := d.Store.(store.QuestionStore)
		if !ok {
			return nil, errors.New("coordination needs a store that keeps questions")
		}
		var memberEvents coord.Events
		if rec := d.memberEvents(); rec != nil {
			memberEvents = rec
		}
		childSvc, _ := d.SSH.Services.Children.(*children.Service)
		var childAuthority coord.ChildService
		if childSvc != nil {
			childAuthority = childSvc
		}
		rooms, ok := d.SSH.Services.Rooms.(*collab.Service)
		if !ok {
			return nil, errors.New("coordination needs the collaboration service, which must register before it")
		}
		var risks func(context.Context, domain.RunID, domain.RunID) map[string]string
		if d.Git != nil {
			risks = overlap.NewChecker(d.Radar, d.Git.CompareSnapshots).Risks
		}
		svc, err := coord.New(coord.Config{
			Dir:              filepath.Join(d.DataDir, "coord"),
			Disabled:         d.Config.CoordinationDisabled,
			Store:            d.Store,
			Self:             d.Spares.GetRun,
			RetainsContainer: d.Runs.RetainsContainer,
			Mail:             mail,
			Bus:              d.Bus,
			Peers:            d.Radar,
			PeerFiles:        d.Radar.MatchingFiles,
			PeerRisks:        risks,
			SteerOverlap:     d.Runs.SteerOverlap,
			// The scheduler is the single writer of run statuses, so the
			// agent's own status reports land on it.
			Reports:      d.Runs,
			Waits:        d.Runs,
			Held:         d.Runs,
			Outcomes:     d.Runs,
			Branches:     d.Runs,
			Sizes:        d.Runs,
			Copies:       d.Runs,
			Sudo:         d.Runs,
			Development:  d.Runs,
			ContextPacks: d.Runs,
			Memory:       d.Memory,
			// coord.report captures evidence before accepting the durable
			// outcome; the coordination service publishes its evidence event
			// only after finalization.
			Evidence:          coordEvidenceCapture{service: d.Evidence},
			EvidencePackets:   d.Store,
			Until:             lazyWaits{ssh: d.SSH},
			Controlled:        controlled(d.Control),
			Children:          childAuthority,
			Carry:             lazyCarryPR{server: d.SSHServer},
			CarryMail:         carryMail(d.SSH.Carry),
			CarriedReads:      d.SSH.Carry,
			WakeAdmission:     newCoordWakeAdmission(d),
			Waker:             d.Runs,
			ReminderAdmission: newCoordReminderAdmission(d),
			HoldWake:          rooms.HoldWake,
			WakeSweep:         d.Config.WakeSweep,
			Questions:         questions,
			MailWakes:         d.Runs.MailWakes,
			SuccessStands:     d.Runs.SuccessStands,
			Reopen:            d.Runs.Reopen,
			KeepSuccess:       d.Runs.KeepSuccess,
			Events:            memberEvents,
			PictureQuestions:  true,
		})
		if err != nil {
			return nil, err
		}
		rooms.SetWaker(svc.TypeHeldWake)
		d.SSH.Services.Questions = svc
		if childSvc != nil {
			childSvc.SetMailer(svc)
		}
		// Every new container receives the verified CLI; runs receive identity
		// transport even when conflict coordination is disabled. The policy flag
		// still gates harness lifecycle reporting.
		d.Runs.UseCoordination(
			svc,
			filepath.Join(d.DataDir, "runtime", "bin"),
			!d.Config.CoordinationDisabled,
		)
		return svc, nil
	})
}

// coordEvidenceCapture keeps the report seam narrow. Publication is owned by
// coord.CoordReport and happens only after its durable finalization; capturing
// alone must never create an externally visible event.
type coordEvidenceCapture struct {
	service *evidence.Service
}

func (c coordEvidenceCapture) Capture(ctx context.Context, req evidence.Request) (protocol.EvidencePacket, error) {
	if c.service == nil {
		return protocol.EvidencePacket{}, errors.New("server: evidence service is unavailable")
	}
	return c.service.Capture(ctx, req)
}

// controlled reports whether a member holds a run's control lease.
func controlled(svc *control.Service) func(domain.RunID) bool {
	if svc == nil {
		return nil
	}
	return func(run domain.RunID) bool {
		_, held := svc.Status(string(run))
		return held
	}
}
