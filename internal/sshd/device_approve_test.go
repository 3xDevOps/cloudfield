package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// An admin approves a device by its id alone, after member.device.list
// or member.device.lookup by id showed whom it admits; a connection that
// signed in with a pending device cannot. Recording and approving the
// device are each published.
func TestApproveDeviceByID(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	ctx := context.Background()
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleAdmin})
	approveAsAdmin(t, e, e.refusedForApproval(t, octo, newSigner(t), "phone"))
	laptop := newSigner(t)
	e.refusedForApproval(t, octo, laptop, "laptop")
	pending, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}

	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeMemberDevice}}})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close() //nolint:errcheck
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: mallory().Login, Role: domain.RoleCollaborator})
	invitee := newSigner(t)
	e.refusedForApproval(t, mallory(), invitee, "mallory-laptop")
	waiting, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(invitee.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(protocol.MemberDeviceApproveParams{DeviceID: string(waiting.ID)})
	if _, perr := e.srv.dispatch(withDevice(pending.Member, pending), pending.Member, protocol.MethodMemberDeviceApprove, raw); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("approve by id from a pending device = %v, want CodeDenied", perr)
	}

	admin := controlClient(t, e)
	var listed protocol.MemberDeviceListResult
	if err = admin.Call(protocol.MethodMemberDeviceList, nil, &listed); err != nil {
		t.Fatal(err)
	}
	admits := map[string]protocol.Device{}
	for _, d := range listed.Devices {
		admits[d.ID] = d
	}
	if d := admits[string(waiting.ID)]; d.DisplayName != "" || d.Role != string(domain.RoleCollaborator) {
		t.Fatalf("listed invitation device = %+v, want a new collaborator", d)
	}
	if d := admits[string(pending.ID)]; d.DisplayName != octo.Name || d.Role != string(domain.RoleAdmin) {
		t.Fatalf("listed member device = %+v, want octo's admin member", d)
	}

	var found protocol.MemberDeviceLookupResult
	if err = admin.Call(protocol.MethodMemberDeviceLookup, protocol.MemberDeviceLookupParams{DeviceID: string(waiting.ID)}, &found); err != nil ||
		found.Device.ID != string(waiting.ID) || found.MemberID != "" || found.Role != string(domain.RoleCollaborator) {
		t.Fatalf("lookup by id = %+v, %v; want the invitation device admitting a new collaborator", found, err)
	}
	if err = admin.Call(protocol.MethodMemberDeviceApprove, protocol.MemberDeviceApproveParams{DeviceID: string(waiting.ID)}, nil); err != nil {
		t.Fatalf("approve by id: %v", err)
	}
	m, err := identities(t, e).GetMemberByIdentity(ctx, mallory().Provider, mallory().Subject)
	if err != nil || m.Role != domain.RoleCollaborator {
		t.Fatalf("mallory after approval = %+v, %v; want a collaborator", m, err)
	}

	for _, want := range []events.MemberDevicePayload{
		{DeviceID: waiting.ID, Status: domain.DevicePending, MemberID: e.member.ID},
		{DeviceID: waiting.ID, Status: domain.DeviceApproved, MemberID: m.ID},
	} {
		select {
		case ev := <-sub.Events():
			if ev.Payload != want || ev.WorkspaceID != events.ServerScope {
				t.Fatalf("member.device = %+v in %s, want %+v in %s", ev.Payload, ev.WorkspaceID, want, events.ServerScope)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no member.device event for %+v", want)
		}
	}
}

// Every device approval is in audit history: one that accepts an
// invitation, one by id, and those refused; only those that approved
// something are security entries. The target is the device the server
// found, never the caller's text: a pasted code, approval command or
// unknown id leaves it empty, as does a device the refusal hides.
func TestDeviceApprovalIsAudited(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	ctx := context.Background()
	device := func(key ssh.Signer) *domain.Device {
		t.Helper()
		dev, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(key.PublicKey()))
		if err != nil {
			t.Fatal(err)
		}
		return dev
	}
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleAdmin})
	phoneKey := newSigner(t)
	code := e.refusedForApproval(t, octo, phoneKey, "phone")
	approveAsAdmin(t, e, code)
	phone := device(phoneKey)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: mallory().Login, Role: domain.RoleCollaborator})
	malloryKey := newSigner(t)
	malloryCode := e.refusedForApproval(t, mallory(), malloryKey, "mallory-phone")
	malloryPhone := device(malloryKey)
	raw, _ := json.Marshal(protocol.MemberDeviceApproveParams{DeviceID: string(malloryPhone.ID)})
	if _, perr := e.srv.dispatch(withDevice(phone.Member, phone), phone.Member, protocol.MethodMemberDeviceApprove, raw); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("admin approving a device on another's invitation = %v, want CodeNotFound", perr)
	}
	approveAsAdmin(t, e, malloryCode)
	malloryPhone = device(malloryKey)
	laptopKey := newSigner(t)
	laptopCode := e.refusedForApproval(t, octo, laptopKey, "laptop")
	laptop := device(laptopKey)
	// The command line a device nobody else can approve is shown, as a
	// person would paste it.
	shown := (&edgeproto.Refused{Kind: edgeproto.RefusedDevicePending, Device: "laptop", ApprovalCode: laptopCode}).Error()
	var pasted string
	for line := range strings.Lines(shown) {
		if strings.Contains(line, "device approve "+laptopCode) {
			pasted = strings.TrimSpace(line)
			break
		}
	}
	if pasted == "" {
		t.Fatalf("refusal %q shows no approval command", shown)
	}

	raw, _ = json.Marshal(protocol.MemberDeviceApproveParams{DeviceID: string(laptop.ID)})
	if _, perr := e.srv.dispatch(withDevice(malloryPhone.Member, malloryPhone), malloryPhone.Member, protocol.MethodMemberDeviceApprove, raw); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("collaborator approving another member's device = %v, want CodeDenied", perr)
	}
	admin := controlClient(t, e)
	if err := admin.Call(protocol.MethodMemberDeviceApprove, map[string]string{"device_id": laptopCode, "id": laptopCode}, nil); err == nil {
		t.Fatal("approving with the approval code as device id succeeded")
	}
	if err := admin.Call(protocol.MethodMemberDeviceApprove, protocol.MemberDeviceApproveParams{DeviceID: pasted}, nil); err == nil {
		t.Fatal("approving with the pasted approval command as device id succeeded")
	}
	if err := admin.Call(protocol.MethodMemberDeviceApprove, protocol.MemberDeviceApproveParams{DeviceID: string(laptop.ID)}, nil); err != nil {
		t.Fatalf("approve by id: %v", err)
	}
	if err := admin.Call(protocol.MethodMemberDeviceApprove, protocol.MemberDeviceApproveParams{DeviceID: "dev-unknown"}, nil); err == nil {
		t.Fatal("approving an unknown device succeeded")
	}

	entries, err := e.db.ListAudit(ctx, store.AuditQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		Member   domain.MemberID
		Via      string
		Target   string
		Code     int
		Security bool
	}
	var got []row
	for _, a := range slices.Backward(entries) {
		if a.Method != protocol.MethodMemberDeviceApprove {
			continue
		}
		for _, c := range []string{code, laptopCode} {
			if strings.Contains(a.Target, c) {
				t.Errorf("audit target %q holds the approval code", a.Target)
			}
		}
		got = append(got, row{a.Member, a.Via, a.Target, a.Code, a.Security})
	}
	want := []row{
		{e.member.ID, ViaCLI, string(phone.ID), 0, true},
		{phone.Member, ViaCLI, "", protocol.CodeNotFound, false},
		{e.member.ID, ViaCLI, string(malloryPhone.ID), 0, true},
		{malloryPhone.Member, ViaCLI, string(laptop.ID), protocol.CodeDenied, false},
		{e.member.ID, ViaCLI, "", protocol.CodeNotFound, false},
		{e.member.ID, ViaCLI, "", protocol.CodeNotFound, false},
		{e.member.ID, ViaCLI, string(laptop.ID), 0, true},
		{e.member.ID, ViaCLI, "", protocol.CodeNotFound, false},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("member.device.approve audit rows =\n%+v\nwant\n%+v", got, want)
	}
}

// readbackFails fails every device read, as a request cancelled right
// after its approval was written would.
type readbackFails struct{ store.IdentityStore }

func (readbackFails) GetDevice(context.Context, domain.DeviceID) (*domain.Device, error) {
	return nil, context.Canceled
}

// An approval that was written is a change even when reading the device
// back fails, for a member's device and for one waiting on an invitation.
func TestDeviceApprovalWrittenIsAChange(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	ctx := context.Background()
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleAdmin})
	invitedKey := newSigner(t)
	e.refusedForApproval(t, octo, invitedKey, "phone")
	invited, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(invitedKey.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"invitation", "member"} {
		note := new(auditNote)
		dev := invited
		if step == "member" {
			key := newSigner(t)
			e.refusedForApproval(t, octo, key, "laptop")
			if dev, err = identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(key.PublicKey())); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ApproveDevice(context.WithValue(ctx, auditNoteKey{}, note), readbackFails{identities(t, e)}, e.db, dev, e.member.ID); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s device: ApproveDevice = %v, want the readback's error", step, err)
		}
		if got, err := identities(t, e).GetDevice(ctx, dev.ID); err != nil || got.Status != domain.DeviceApproved {
			t.Fatalf("%s device after ApproveDevice = %+v, %v; want it approved", step, got, err)
		}
		if !note.changed {
			t.Errorf("%s device: an approval written before its readback failed is not marked as a change", step)
		}
	}
}

func TestMemberApprovesOwnDeviceByID(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	approved := func(account edgeproto.Account, label string) *domain.Device {
		t.Helper()
		inviteAccount(t, e, domain.Invitation{Provider: "github", Login: account.Login, Role: domain.RoleCollaborator})
		key := newSigner(t)
		approveAsAdmin(t, e, e.refusedForApproval(t, account, key, label))
		dev, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(key.PublicKey()))
		if err != nil {
			t.Fatal(err)
		}
		return dev
	}
	phone, malloryPhone := approved(octo, "phone"), approved(mallory(), "mallory-phone")
	laptop := newSigner(t)
	e.refusedForApproval(t, octo, laptop, "laptop")
	pending, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(protocol.MemberDeviceApproveParams{DeviceID: string(pending.ID)})

	if _, perr := e.srv.dispatch(withDevice(malloryPhone.Member, malloryPhone), malloryPhone.Member, protocol.MethodMemberDeviceApprove, raw); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("collaborator approving another member's device by id = %v, want CodeDenied", perr)
	}
	if got := deviceStatus(t, e, laptop); got != domain.DevicePending {
		t.Fatalf("octo's laptop after mallory's attempt = %s, want pending", got)
	}
	if _, perr := e.srv.dispatch(withDevice(phone.Member, phone), phone.Member, protocol.MethodMemberDeviceApprove, raw); perr != nil {
		t.Fatalf("member approving their own device by id: %v", perr)
	}
	if got := deviceStatus(t, e, laptop); got != domain.DeviceApproved {
		t.Fatalf("octo's laptop after octo approved it = %s, want approved", got)
	}
	lookup, _ := json.Marshal(protocol.MemberDeviceLookupParams{DeviceID: string(pending.ID)})
	if _, perr := e.srv.dispatch(withDevice(malloryPhone.Member, malloryPhone), malloryPhone.Member, protocol.MethodMemberDeviceLookup, lookup); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("collaborator looking up another member's approved device by id = %v, want CodeDenied", perr)
	}
}
