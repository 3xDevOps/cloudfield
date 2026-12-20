package protocol

import "time"

const (
	FeatureSubscriptionSwitch    = "subscription-switch"
	RunSubscriptionSwitchTimeout = 5 * time.Minute
	MethodRunSubscriptionList    = "run.subscription.list"
	MethodRunSubscriptionSwitch  = "run.subscription.switch"
)

type RunSubscription struct {
	AccountMemberID string `json:"account_member_id"`
	Login           string `json:"login"`
	Label           string `json:"label"`
	Refusal         string `json:"refusal,omitempty"`
}

type RunSubscriptionListResult struct {
	Subscriptions []RunSubscription `json:"subscriptions"`
}

type RunSubscriptionSwitchParams struct {
	RunID           string `json:"run_id"`
	AccountMemberID string `json:"account_member_id"`
	Login           string `json:"login"`
	ACPLease
}
