package twoteam

import (
	"slices"
	"testing"
)

// rule is one row of the list of what must hold before two teams share a
// machine.
type rule struct {
	id string
	// elsewhere, when set, says why nothing of the rule can be shown here
	// and who shows it. The row is then a skip.
	elsewhere string
	cases     []ruleCase
}

type ruleCase struct {
	name string
	// pending, when set, says what the case waits for. It is then a skip.
	pending string
	run     func(t *testing.T)
}

// required is every rule the suite answers for, with the cases its row
// must hold. A rule with no case here must say where it is shown.
var required = map[string][]string{
	"G1": {"expired", "self-signed", "denied", "stale-epoch", "denial-cuts-a-live-link", "fleet-link-down-live-link-stays", "fleet-link-down-expired-new-link-refused", "another-spelling-of-the-key"},
	"G2": {
		"no-grant", "other-machine", "other-team", "request-beyond-the-grant", "expired", "replayed", "over-the-limits", "one-grant-id-two-teams",
		"statement-under-a-serve-order", "lease-create", "another-workers-lease", "lease-resident-cap", "lease-sequence", "lease-epoch-change",
	},
	"G3": {"other-teams-session-is-no-such-session", "egress-call", "guest-stream"},
	"G4": {"list-and-report-hold-only-own-team", "group-freeze-leaves-other-team", "malformed-call-does-not-stop-the-agent"},
	"G5": {"refused-on-a-controller-link"},
	"G6": {"one-session-id-two-teams", "destroy-names-the-generation-it-removed"},
	"G7": {"staged-content-is-per-team", "create-names-bytes-by-digest", "other-teams-staged-content-on-a-worker"},
	"G8": {
		"one-order-removes-a-team", "withdrawal-keeps-what-runs", "removal-waits-for-the-last-sandbox", "removal-again-after-a-lost-reply",
		"reassignment-outlives-a-late-removal", "orders-name-this-machine", "assignment-waits-for-the-removal",
	},
	"G9":  {"planted-secret-is-found-outside-disks", "search-of-a-worker-after-a-session"},
	"G10": {"misattributed-report", "hostile-packs-and-layers", "fuzzed-replies"},
	"G11": {"lost-controller-freezes-its-team-only", "unconfirmed-freeze-cuts-its-taps-only", "operation-in-flight", "planned-restart"},
	"G12": {"restarted-agent-thaws-only-with-current-controller"},
	"G13": nil,
	"G14": {"full-machine-refuses-with-class"},
	"G15": nil,
	"G16": {"full-team-gives-and-neighbour-keeps", "no-release-without-a-receipt", "full-team-on-a-short-worker"},
	"G17": {
		"create-over-the-limits", "wake-every-slot", "limits-document-as-signed", "limits-reach-only-their-team", "lost-reply-across-restart",
		"hold-and-newer-reader", "settings-document-as-signed", "limits-a-grant-was-checked-against", "limits-on-the-teams-slice", "memory-cap-is-checked-first",
		"cap-is-reported-once-the-slice-has-it", "settings-keep-a-cap-that-waits", "what-a-waiting-cap-froze-stays-frozen",
	},
	"G18": {"calls", "streams", "staged-bytes", "disk-and-network-per-vm"},
	"G19": {"each-host-check-flipped", "devices-and-disks", "probes-on-a-worker"},
	"G20": {"firewall-text", "canary-vm-on-a-worker"},
	"G21": {"limits-are-per-vm", "scan-raises-an-event-for-its-vm-only", "clamped-scan-on-a-worker"},
	"G22": {"records-wait-for-the-sink", "power-cut-on-a-worker"},
	"G23": {"unit-confinement", "escape-attempts-on-a-worker"},
	"G24": {
		"one-agent-login-in-a-session", "helper-on-another-agent-has-its-own-home", "dotfile-write-stays-in-the-session",
		"terminal-has-no-credential-path", "another-agents-login-read-in-a-vm-on-a-worker",
	},
	"G25": {"no-stop-mark-no-session", "memory-image-written-under-pressure"},
	"G26": {
		"session-on-another-members-subscription-is-refused", "subscription-logins-off-for-one-agent",
		"hand-over-to-another-member-answers-with-the-reason", "added-subscription-login-is-refused",
		"settings-hold-until-the-operator-replaces-them", "controller-starts-with-no-agent-key-on-a-cell", "quiet-controller-calls-no-usage-address-on-a-cell",
	},
	"G27": {"data-directory-inventory", "worker-image-inventory"},
	"G31": {"no-key-at-rest", "rescue-boot-and-denied-reboot-on-a-worker"},
	"G32": {"token-is-for-one-repository-and-an-hour", "each-team-asks-as-itself", "token-for-one-repository-fails-on-another-on-a-worker"},
}

const (
	needsWorker   = "needs a real worker with two teams' VMs: shown on a test machine, by commit, never here"
	needsSessions = "waits for sessions on a worker and its wire calls"
)

var rules = []rule{
	{id: "G1", cases: slices.Concat(g1, spellingCases)},
	{id: "G2", cases: slices.Concat(g2, g2Lease)},
	{id: "G3", cases: g3},
	{id: "G4", cases: g4},
	{id: "G5", cases: g5},
	{id: "G6", cases: g6},
	{id: "G7", cases: g7},
	{id: "G8", cases: slices.Concat(g8, removalCases, orderCases)},
	{id: "G9", cases: g9},
	{id: "G10", cases: g10},
	{id: "G11", cases: g11},
	{id: "G12", cases: g12},
	{id: "G13", elsewhere: needsWorker},
	{id: "G14", cases: g14},
	{id: "G15", elsewhere: needsWorker},
	{id: "G16", cases: g16},
	{id: "G17", cases: slices.Concat(g17, policyCases, limitsOrderCases, capCases, afterCapCases, guardCases)},
	{id: "G18", cases: g18},
	{id: "G19", cases: g19},
	{id: "G20", cases: g20},
	{id: "G21", cases: g21},
	{id: "G22", cases: g22},
	{id: "G23", cases: g23},
	{id: "G24", cases: g24},
	{id: "G25", cases: g25},
	{id: "G26", cases: g26},
	{id: "G27", cases: g27},
	{id: "G31", cases: g31},
	{id: "G32", cases: g32},
}

// TestTwoTeams runs every rule's row. It fails when a rule has no row, a
// row lacks a case the rule requires, or a row has a case nobody asked
// for.
func TestTwoTeams(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range rules {
		want, ok := required[r.id]
		if !ok || seen[r.id] {
			t.Errorf("%s: not a required rule, or listed twice", r.id)
			continue
		}
		seen[r.id] = true
		var have []string
		for _, c := range r.cases {
			have = append(have, c.name)
			if (c.run == nil) == (c.pending == "") {
				t.Errorf("%s/%s: a case either runs or says what it waits for", r.id, c.name)
			}
		}
		if !slices.Equal(have, want) {
			t.Errorf("%s: cases %v, the rule requires %v", r.id, have, want)
		}
		if (len(want) == 0) == (r.elsewhere == "") {
			t.Errorf("%s: a rule has cases here or says where it is shown", r.id)
		}
		t.Run(r.id, func(t *testing.T) {
			if r.elsewhere != "" {
				t.Skip(r.elsewhere)
			}
			for _, c := range r.cases {
				t.Run(c.name, func(t *testing.T) {
					if c.pending != "" {
						t.Skip(c.pending)
					}
					c.run(t)
				})
			}
		})
	}
	for id := range required {
		if !seen[id] {
			t.Errorf("%s: no row", id)
		}
	}
}
