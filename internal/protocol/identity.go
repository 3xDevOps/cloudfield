package protocol

// Edge access methods: the devices members reach the server through an
// edge with, and invitations naming edge accounts.
const (
	// MethodMemberDeviceList lists the caller's devices; an admin sees
	// every member's.
	MethodMemberDeviceList = "member.device.list"
	// MethodMemberDeviceRevoke revokes a device and closes its
	// connections: its own member or an admin.
	MethodMemberDeviceRevoke = "member.device.revoke"
	// MethodMemberInvitationCreate invites an edge account as a new member
	// (admin only).
	MethodMemberInvitationCreate = "member.invitation.create"
	// MethodMemberInvitationList lists open invitations: an admin sees
	// every one, anyone else those they created.
	MethodMemberInvitationList = "member.invitation.list"
	// MethodMemberInvitationRevoke revokes an open invitation: its
	// creator or an admin.
	MethodMemberInvitationRevoke = "member.invitation.revoke"
	// MethodMemberIdentityLink names an edge account to sign in with, as an
	// invitation bound to a member, which signing in with it accepts: any
	// approved member for themself, a super admin for any approved member.
	MethodMemberIdentityLink = "member.identity.link"
	// MethodMemberIdentityList lists a member's edge identities and the
	// devices that signed in with each: the member or an admin.
	MethodMemberIdentityList = "member.identity.list"
	// MethodMemberIdentityRemove unbinds one edge identity from a member,
	// revokes the devices that signed in with it and closes their
	// connections: the member or an admin.
	MethodMemberIdentityRemove = "member.identity.remove"
	// MethodMemberReviewerLink binds the edge's reviewer account to a
	// member who is no admin, while edge-reviewer is on: admin only, and
	// not from a connector authorized by signing in at the edge.
	// member.identity.remove unbinds it.
	MethodMemberReviewerLink = "member.reviewer.link"
	// MethodServerOwnerTransfer makes another admin, through one of their
	// edge identities, the server's owner at its edge: admin only.
	MethodServerOwnerTransfer = "server.owner.transfer"
)

// Device is the wire form of a member's device. Status is one of the edge
// protocol's device statuses: registered, approved or revoked, and pending
// on a server older than this one. Provider and Account name the edge
// account the device signed in as: its login, else its email, else its
// subject. Fingerprint is the SHA256 fingerprint of its device key.
type Device struct {
	ID          string `json:"id"`
	MemberID    string `json:"member_id"`
	Provider    string `json:"provider"`
	Account     string `json:"account"`
	Label       string `json:"label"`
	Status      string `json:"status"`
	Fingerprint string `json:"fingerprint"`
	CreatedAt   string `json:"created_at"`
	LastSeenAt  string `json:"last_seen_at,omitempty"`
	ApprovedBy  string `json:"approved_by,omitempty"`
}

// MemberDeviceListResult is the result of member.device.list.
type MemberDeviceListResult struct {
	Devices []Device `json:"devices"`
}

// MemberDeviceRevokeParams are the params of member.device.revoke.
type MemberDeviceRevokeParams struct {
	DeviceID string `json:"device_id"`
}

// MemberDeviceResult is the result of member.device.revoke: the device as
// it now stands.
type MemberDeviceResult struct {
	Device Device `json:"device"`
	// SlackMessageError is why the last message of the Slack link a
	// revoked device ended did not reach Slack.
	SlackMessageError string `json:"slack_message_error,omitempty"`
}

// Invitation is the wire form of an invitation. MemberID is set on a link
// created by member.identity.link, which binds the account to that member
// and carries no role of its own.
type Invitation struct {
	ID       string `json:"id"`
	Provider string `json:"provider,omitempty"`
	Login    string `json:"login,omitempty"`
	Email    string `json:"email,omitempty"`
	Role     string `json:"role,omitempty"`
	MemberID string `json:"member_id,omitempty"`
	// WorkspaceIDs are granted to the member the invitation admits.
	WorkspaceIDs []string `json:"workspace_ids,omitempty"`
	CreatedBy    string   `json:"created_by"`
	CreatedAt    string   `json:"created_at"`
	ExpiresAt    string   `json:"expires_at"`
}

// MemberInvitationCreateParams are the params of member.invitation.create.
// Exactly one of Login, a GitHub login, and Email, a verified primary
// email of a GitHub account, is set.
type MemberInvitationCreateParams struct {
	Login string `json:"login,omitempty"`
	Email string `json:"email,omitempty"`
	Role  string `json:"role"`
	// WorkspaceIDs are granted to the member on joining. An admin names at
	// least one, and only workspaces they own.
	WorkspaceIDs []string `json:"workspace_ids,omitempty"`
}

// MemberIdentityLinkParams are the params of member.identity.link, shaped
// like an invitation without a role. MemberID is the member to link, empty
// for the caller's own; only a super admin names another.
type MemberIdentityLinkParams struct {
	Login    string `json:"login,omitempty"`
	Email    string `json:"email,omitempty"`
	MemberID string `json:"member_id,omitempty"`
}

// FeatureLinkMember marks a server whose member.identity.link takes
// member_id. An older server drops it and links the caller's own member.
const FeatureLinkMember = "link-member"

// MemberInvitationResult is the result of member.invitation.create and
// member.identity.link. Link is the join link, the only copy of its
// secret; ServerID is the server's edge id.
type MemberInvitationResult struct {
	Invitation Invitation `json:"invitation"`
	Link       string     `json:"link"`
	ServerID   string     `json:"server_id"`
}

// MemberInvitationListResult is the result of member.invitation.list.
type MemberInvitationListResult struct {
	Invitations []Invitation `json:"invitations"`
}

// MemberInvitationRevokeParams are the params of member.invitation.revoke.
type MemberInvitationRevokeParams struct {
	InvitationID string `json:"invitation_id"`
}

// Identity is the wire form of an edge account bound to a member, as the
// provider reported it when it was bound.
type Identity struct {
	Provider  string `json:"provider"`
	Subject   string `json:"subject"`
	Login     string `json:"login,omitempty"`
	Email     string `json:"email,omitempty"`
	CreatedAt string `json:"created_at"`
}

// MemberIdentityListParams are the params of member.identity.list.
type MemberIdentityListParams struct {
	MemberID string `json:"member_id"`
}

// MemberIdentityListResult is the result of member.identity.list: the
// member's tailnet login when it has one, its identities, and every device
// of the member with the account it signed in as, revoked ones and those
// of removed identities included.
type MemberIdentityListResult struct {
	TailnetLogin string     `json:"tailnet_login,omitempty"`
	Identities   []Identity `json:"identities"`
	Devices      []Device   `json:"devices"`
}

// ProviderTailnet names a member's tailnet login to member.identity.remove,
// with the login as the subject.
const ProviderTailnet = "tailnet"

// DeviceUser is the SSH user name a signed-in device dials a server's
// address with. The server signs it in by the device key alone, never by
// the tailnet login of the node it comes from, which may be bound to
// another member.
const DeviceUser = "device"

// MemberIdentityRemoveParams are the params of member.identity.remove.
type MemberIdentityRemoveParams struct {
	MemberID string `json:"member_id"`
	Provider string `json:"provider"`
	Subject  string `json:"subject"`
}

// MemberIdentityRemoveResult is the result of member.identity.remove: the
// devices that signed in with the removed identity, now revoked.
type MemberIdentityRemoveResult struct {
	Revoked []Device `json:"revoked"`
	// SlackMessageError is why the last message of the Slack link a
	// revoked device ended did not reach Slack.
	SlackMessageError string `json:"slack_message_error,omitempty"`
}

// MemberReviewerLinkParams are the params of member.reviewer.link: the
// member and the login in the edge's reviewer account file. The result
// is the Identity bound.
type MemberReviewerLinkParams struct {
	MemberID string `json:"member_id"`
	Login    string `json:"login"`
}

// ServerOwnerTransferParams are the params of server.owner.transfer. The
// member must have exactly one GitHub identity.
type ServerOwnerTransferParams struct {
	MemberID string `json:"member_id"`
}

// ServerOwnerTransferResult is the new owner: the member and the edge
// identity the edge now records as the server's owner.
type ServerOwnerTransferResult struct {
	MemberID string `json:"member_id"`
	Provider string `json:"provider"`
	Subject  string `json:"subject"`
	Login    string `json:"login,omitempty"`
	Email    string `json:"email,omitempty"`
}
