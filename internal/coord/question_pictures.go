package coord

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// resolvePictures returns c with each picture's digest, revision, verified
// flag and size taken from the capture record of the packet it names, never
// from the asker, and refuses a packet that is not run's own unexpired one
// in its workspace or does not hold the capture.
// The problem it returns is the asker's to fix; the error is the server's.
func (s *Service) resolvePictures(ctx context.Context, run *domain.Run, c protocol.CoordQuestionChoice) (protocol.CoordQuestionChoice, string, error) {
	if !c.HasPictures() {
		return c, "", nil
	}
	if s.cfg.EvidencePackets == nil {
		return c, "", errors.New("coord: evidence packet lookup is not attached")
	}
	c.Options = slices.Clone(c.Options)
	for i := range c.Options {
		o := &c.Options[i]
		o.Pictures = slices.Clone(o.Pictures)
		for j := range o.Pictures {
			picture, problem, err := s.resolvePicture(ctx, run, o.Pictures[j])
			if err != nil || problem != "" {
				return c, fmt.Sprintf("option %s picture %d: %s", o.ID, j+1, problem), err
			}
			o.Pictures[j] = picture
		}
	}
	return c, "", nil
}

func (s *Service) resolvePicture(ctx context.Context, run *domain.Run, p protocol.QuestionPicture) (protocol.QuestionPicture, string, error) {
	packet, err := s.cfg.EvidencePackets.GetRunEvidencePacket(ctx, run.WorkspaceID, run.ID, p.PacketID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return p, "", err
	}
	if err != nil || packet == nil {
		return p, fmt.Sprintf("packet %s is not one this session retained; retain your captures with `cloudfield-internal artifact retain` and name the packet_id it returns", p.PacketID), nil
	}
	if packet.Expired(s.now()) {
		return p, fmt.Sprintf("packet %s has expired; take the pictures again and retain them in a new packet", p.PacketID), nil
	}
	i := slices.IndexFunc(packet.Captures, func(c store.DevelopmentArtifact) bool {
		return c.ID == p.ArtifactID && c.RunID == string(run.ID)
	})
	if i < 0 {
		return p, fmt.Sprintf("capture %s is not in packet %s", p.ArtifactID, p.PacketID), nil
	}
	capture := packet.Captures[i]
	if capture.Digest == "" {
		return p, fmt.Sprintf("capture %s in packet %s was retained before pictures carried a digest; retain it again", p.ArtifactID, p.PacketID), nil
	}
	return protocol.QuestionPicture{PacketID: p.PacketID, ArtifactID: p.ArtifactID, Viewport: p.Viewport, Caption: p.Caption, Alt: p.Alt,
		Digest: capture.Digest, Revision: capture.GitHead, Verified: capture.GitHead != "" && capture.Dirty != nil && !*capture.Dirty,
		Width: capture.Width, Height: capture.Height}, "", nil
}

// markExpiredPictures marks each picture of options whose packet is gone
// or past its expiry.
func (s *Service) markExpiredPictures(ctx context.Context, q *store.Question, options []protocol.CoordQuestionOption) error {
	for i := range options {
		for j := range options[i].Pictures {
			p := &options[i].Pictures[j]
			if s.cfg.EvidencePackets == nil {
				return errors.New("coord: evidence packet lookup is not attached")
			}
			packet, err := s.cfg.EvidencePackets.GetRunEvidencePacket(ctx, q.WorkspaceID, q.RunID, p.PacketID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			p.Expired = err != nil || packet == nil || packet.Expired(s.now())
		}
	}
	return nil
}
