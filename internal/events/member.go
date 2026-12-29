package events

import "github.com/cloudfield-ai/cloudfield/internal/domain"

// TypeMemberChanged reports a member's display name, colors and picture
// version after any of them changed. A rename belongs on the timeline,
// which is per workspace, so it is published once per workspace; a color
// or picture change under ServerScope.
const TypeMemberChanged Type = "member.changed"

type MemberChangedPayload struct {
	MemberID    domain.MemberID `json:"member_id"`
	DisplayName string          `json:"display_name"`
	Color       string          `json:"color,omitempty"`
	ColorDark   string          `json:"color_dark,omitempty"`
	ColorChosen bool            `json:"color_chosen,omitempty"`
	Picture     string          `json:"picture,omitempty"`
}

// MemberChanged is the payload reporting m as it is now.
func MemberChanged(m *domain.Member) MemberChangedPayload {
	return MemberChangedPayload{MemberID: m.ID, DisplayName: m.DisplayName, Color: m.Color, ColorDark: m.ColorDark,
		ColorChosen: m.ColorChosen, Picture: m.Picture}
}

func (MemberChangedPayload) EventType() Type { return TypeMemberChanged }

func (p MemberChangedPayload) NamedMembers() []domain.MemberID { return []domain.MemberID{p.MemberID} }

func init() { registerPayload[MemberChangedPayload](TypeMemberChanged) }

// TypeMemberMerged reports that a merge absorbed AbsorbedID into
// SurvivorID; MergeID names its audit record. It is published under
// ServerScope.
const TypeMemberMerged Type = "member.merged"

type MemberMergedPayload struct {
	MergeID    string          `json:"merge_id"`
	SurvivorID domain.MemberID `json:"survivor_id"`
	AbsorbedID domain.MemberID `json:"absorbed_id"`
}

func (MemberMergedPayload) EventType() Type { return TypeMemberMerged }

func (p MemberMergedPayload) NamedMembers() []domain.MemberID {
	return []domain.MemberID{p.SurvivorID, p.AbsorbedID}
}

func init() { registerPayload[MemberMergedPayload](TypeMemberMerged) }
