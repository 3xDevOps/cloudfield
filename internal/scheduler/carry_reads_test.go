package scheduler

import (
	"context"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// carryCounted is the store with every method named for carrying counted.
type carryCounted struct {
	storetest.Unscoped
	mu    sync.Mutex
	calls []string
}

func (c *carryCounted) count(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, name)
}

func (c *carryCounted) called() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...)
}

func (c *carryCounted) CarryTreeOwner(ctx context.Context, run domain.RunID) (domain.RunID, domain.MemberID, error) {
	c.count("CarryTreeOwner")
	return c.Unscoped.CarryTreeOwner(ctx, run)
}

func (c *carryCounted) CarryTree(ctx context.Context, root domain.RunID) ([]domain.RunID, error) {
	c.count("CarryTree")
	return c.Unscoped.CarryTree(ctx, root)
}

func (c *carryCounted) RecordCarrySandbox(ctx context.Context, s store.CarrySandbox) error {
	c.count("RecordCarrySandbox")
	return c.Unscoped.RecordCarrySandbox(ctx, s)
}

func (c *carryCounted) MarkedCarryRuns(ctx context.Context) (map[domain.RunID]bool, error) {
	c.count("MarkedCarryRuns")
	return c.Unscoped.MarkedCarryRuns(ctx)
}

func (c *carryCounted) NewestCarrySandbox(ctx context.Context, run domain.RunID) (store.CarrySandbox, error) {
	c.count("NewestCarrySandbox")
	return c.Unscoped.NewestCarrySandbox(ctx, run)
}

func (c *carryCounted) LiftCarry(ctx context.Context, l store.CarryLift) error {
	c.count("LiftCarry")
	return c.Unscoped.LiftCarry(ctx, l)
}

func (c *carryCounted) UndoCarryLift(ctx context.Context, member domain.MemberID, root domain.RunID, by domain.MemberID, device string, at time.Time, seen *int) error {
	c.count("UndoCarryLift")
	return c.Unscoped.UndoCarryLift(ctx, member, root, by, device, at, seen)
}

func (c *carryCounted) CarryLifted(ctx context.Context, member domain.MemberID, root domain.RunID) (store.CarryLift, bool, error) {
	c.count("CarryLifted")
	return c.Unscoped.CarryLifted(ctx, member, root)
}

func (c *carryCounted) PutCarryForward(ctx context.Context, f store.CarryForward) error {
	c.count("PutCarryForward")
	return c.Unscoped.PutCarryForward(ctx, f)
}

func (c *carryCounted) GetCarryForward(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, branch string) (store.CarryForward, error) {
	c.count("GetCarryForward")
	return c.Unscoped.GetCarryForward(ctx, run, ws, branch)
}

func (c *carryCounted) InsertCarryRefusal(ctx context.Context, r *store.CarryRefusal) error {
	c.count("InsertCarryRefusal")
	return c.Unscoped.InsertCarryRefusal(ctx, r)
}

func (c *carryCounted) CreateCarryRequest(ctx context.Context, r *store.CarryRequest) error {
	c.count("CreateCarryRequest")
	return c.Unscoped.CreateCarryRequest(ctx, r)
}

func (c *carryCounted) ReplaceCarryRequest(ctx context.Context, old string, r *store.CarryRequest, at time.Time) error {
	c.count("ReplaceCarryRequest")
	return c.Unscoped.ReplaceCarryRequest(ctx, old, r, at)
}

func (c *carryCounted) GetCarryRequest(ctx context.Context, id string) (*store.CarryRequest, error) {
	c.count("GetCarryRequest")
	return c.Unscoped.GetCarryRequest(ctx, id)
}

func (c *carryCounted) WaitingCarryRequest(ctx context.Context, key store.CarryRequest) (*store.CarryRequest, error) {
	c.count("WaitingCarryRequest")
	return c.Unscoped.WaitingCarryRequest(ctx, key)
}

func (c *carryCounted) DecideCarryRequest(ctx context.Context, id, state string, by domain.MemberID, device string, at time.Time) error {
	c.count("DecideCarryRequest")
	return c.Unscoped.DecideCarryRequest(ctx, id, state, by, device, at)
}

func (c *carryCounted) FinishCarryRequest(ctx context.Context, id, from, to, result string) error {
	c.count("FinishCarryRequest")
	return c.Unscoped.FinishCarryRequest(ctx, id, from, to, result)
}

func (c *carryCounted) AllowedCarryRewrite(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repository, ref, old, new string, notBefore time.Time) (string, error) {
	c.count("AllowedCarryRewrite")
	return c.Unscoped.AllowedCarryRewrite(ctx, run, ws, repository, ref, old, new, notBefore)
}

func (c *carryCounted) ConsumeCarryRewrite(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repository, ref, old, new string, notBefore time.Time) (string, error) {
	c.count("ConsumeCarryRewrite")
	return c.Unscoped.ConsumeCarryRewrite(ctx, run, ws, repository, ref, old, new, notBefore)
}

func (c *carryCounted) ConsumeCarryStart(ctx context.Context, run domain.RunID, notBefore time.Time) (string, error) {
	c.count("ConsumeCarryStart")
	return c.Unscoped.ConsumeCarryStart(ctx, run, notBefore)
}

func (c *carryCounted) SetCarryRequestPushes(ctx context.Context, id string, pushes int, first time.Time) error {
	c.count("SetCarryRequestPushes")
	return c.Unscoped.SetCarryRequestPushes(ctx, id, pushes, first)
}

func (c *carryCounted) StaleCarryForcePushes(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, ref string, at time.Time) ([]store.CarryRequest, error) {
	c.count("StaleCarryForcePushes")
	return c.Unscoped.StaleCarryForcePushes(ctx, run, ws, ref, at)
}

func (c *carryCounted) WithdrawCarryRequests(ctx context.Context, run domain.RunID, at time.Time) ([]store.CarryRequest, error) {
	c.count("WithdrawCarryRequests")
	return c.Unscoped.WithdrawCarryRequests(ctx, run, at)
}

func (c *carryCounted) WithdrawCarryStarts(ctx context.Context, run domain.RunID, at time.Time) ([]store.CarryRequest, error) {
	c.count("WithdrawCarryStarts")
	return c.Unscoped.WithdrawCarryStarts(ctx, run, at)
}

func (c *carryCounted) WithdrawCarryMerges(ctx context.Context, run domain.RunID, repository string, number int, keep, result string, at time.Time) ([]store.CarryRequest, error) {
	c.count("WithdrawCarryMerges")
	return c.Unscoped.WithdrawCarryMerges(ctx, run, repository, number, keep, result, at)
}

func (c *carryCounted) CloseCarryLoginRequests(ctx context.Context, member domain.MemberID, at time.Time) ([]store.CarryRequest, error) {
	c.count("CloseCarryLoginRequests")
	return c.Unscoped.CloseCarryLoginRequests(ctx, member, at)
}

func (c *carryCounted) WaitingCarryRequestsOf(ctx context.Context, run domain.RunID) ([]store.CarryRequest, error) {
	c.count("WaitingCarryRequestsOf")
	return c.Unscoped.WaitingCarryRequestsOf(ctx, run)
}

func (c *carryCounted) SetCarryLaunch(f store.CarryLaunch) {
	c.count("SetCarryLaunch")
	c.Unscoped.SetCarryLaunch(f)
}

func (c *carryCounted) CarriedAtLaunch(ctx context.Context, r *domain.Run) (bool, error) {
	c.count("CarriedAtLaunch")
	return c.Unscoped.CarriedAtLaunch(ctx, r)
}

func (c *carryCounted) WroteCarried(ctx context.Context, run domain.RunID) (domain.MemberID, error) {
	c.count("WroteCarried")
	return c.Unscoped.WroteCarried(ctx, run)
}

func (c *carryCounted) CarriedTreeOf(ctx context.Context, member domain.MemberID, run domain.RunID) (*store.CarriedTree, error) {
	c.count("CarriedTreeOf")
	return c.Unscoped.CarriedTreeOf(ctx, member, run)
}

func (c *carryCounted) SetCarriedTree(ctx context.Context, w store.CarryWrite) (*store.CarriedTree, error) {
	c.count("SetCarriedTree")
	return c.Unscoped.SetCarriedTree(ctx, w)
}

func (c *carryCounted) AdoptCarriedTrees(ctx context.Context, member domain.MemberID, roots []domain.RunID, device string, at time.Time) ([]store.CarriedTree, error) {
	c.count("AdoptCarriedTrees")
	return c.Unscoped.AdoptCarriedTrees(ctx, member, roots, device, at)
}

func (c *carryCounted) CarryRepoCI(ctx context.Context, repository string) (*store.CarryRepoCI, error) {
	c.count("CarryRepoCI")
	return c.Unscoped.CarryRepoCI(ctx, repository)
}

func (c *carryCounted) RecordCarryRepoScan(ctx context.Context, repository, baseCommit string, explicitWrite, unparsed bool) error {
	c.count("RecordCarryRepoScan")
	return c.Unscoped.RecordCarryRepoScan(ctx, repository, baseCommit, explicitWrite, unparsed)
}

func (c *carryCounted) RecordCarryRepoRead(ctx context.Context, repository, workflowDefault string, by domain.MemberID, at time.Time, readErr string) error {
	c.count("RecordCarryRepoRead")
	return c.Unscoped.RecordCarryRepoRead(ctx, repository, workflowDefault, by, at, readErr)
}

func (c *carryCounted) StateCarryRepoCI(ctx context.Context, repository, stated string, by domain.MemberID, at time.Time) error {
	c.count("StateCarryRepoCI")
	return c.Unscoped.StateCarryRepoCI(ctx, repository, stated, by, at)
}

func (c *carryCounted) InsertCarryHold(ctx context.Context, h *store.CarryHold) error {
	c.count("InsertCarryHold")
	return c.Unscoped.InsertCarryHold(ctx, h)
}

func (c *carryCounted) GetCarryHold(ctx context.Context, member domain.MemberID, needKey string) (*store.CarryHold, error) {
	c.count("GetCarryHold")
	return c.Unscoped.GetCarryHold(ctx, member, needKey)
}

func (c *carryCounted) HoldCarryToCap(ctx context.Context, member domain.MemberID, needKey string) (bool, error) {
	c.count("HoldCarryToCap")
	return c.Unscoped.HoldCarryToCap(ctx, member, needKey)
}

func (c *carryCounted) ReleaseCarryHolds(ctx context.Context, r store.CarryHoldRelease) ([]*store.CarryHold, error) {
	c.count("ReleaseCarryHolds")
	return c.Unscoped.ReleaseCarryHolds(ctx, r)
}

func (c *carryCounted) MarkCarryHoldPushed(ctx context.Context, member domain.MemberID, needKey string, at time.Time) error {
	c.count("MarkCarryHoldPushed")
	return c.Unscoped.MarkCarryHoldPushed(ctx, member, needKey, at)
}

func (c *carryCounted) CarryHoldOwed(ctx context.Context, member domain.MemberID, needKey string) (bool, error) {
	c.count("CarryHoldOwed")
	return c.Unscoped.CarryHoldOwed(ctx, member, needKey)
}

func (c *carryCounted) OwedCarryHoldRuns(ctx context.Context, since time.Time) ([]domain.RunID, error) {
	c.count("OwedCarryHoldRuns")
	return c.Unscoped.OwedCarryHoldRuns(ctx, since)
}

func (c *carryCounted) DueCarryHolds(ctx context.Context, now time.Time, limit int) ([]*store.CarryHold, error) {
	c.count("DueCarryHolds")
	return c.Unscoped.DueCarryHolds(ctx, now, limit)
}

func (c *carryCounted) InsertCarryProposal(ctx context.Context, p *store.CarryProposal, b store.CarryProposalBounds) (bool, error) {
	c.count("InsertCarryProposal")
	return c.Unscoped.InsertCarryProposal(ctx, p, b)
}

func (c *carryCounted) OpenCarryProposal(ctx context.Context, member domain.MemberID, key string) (*store.CarryProposal, error) {
	c.count("OpenCarryProposal")
	return c.Unscoped.OpenCarryProposal(ctx, member, key)
}

func (c *carryCounted) AnswerCarryProposal(ctx context.Context, a store.CarryProposalAnswer) (*store.CarryProposal, error) {
	c.count("AnswerCarryProposal")
	return c.Unscoped.AnswerCarryProposal(ctx, a)
}
