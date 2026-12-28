package protocol

// FeatureParkedCheckouts marks a server that parks a checkout it could not
// verify and serves the run.parks methods and the park export stream. A
// server that parks nothing answers them as not available.
const FeatureParkedCheckouts = "parked-checkouts"

const (
	// MethodRunParks answers RunParksResult for RunIDParams, to the
	// session's own member only, in person.
	MethodRunParks = "run.parks"
	// MethodRunParksDiscard forgets the parked checkouts RunParksDiscardParams
	// names, only when they are exactly the ones the server holds for the
	// session now and it has no sandbox, and none starting or ending.
	MethodRunParksDiscard = "run.parks.discard"
	// MethodRunParksRetry runs again now, for RunIDParams, a release whose
	// park did not finish. It removes nothing the release would not.
	MethodRunParksRetry = "run.parks.retry"

	// SubsystemParkExport streams one parked checkout as a raw disk image:
	// a ParkExportRequest line, a DevStreamResponse line whose Data is a
	// ParkExport, then exactly that many bytes.
	SubsystemParkExport = "cloudfield-park-export"
)

// ParkedCheckout is one checkout the server keeps whole. Manifest names
// the exact image: an action sends it back, so one made from an old view
// never touches a later park.
type ParkedCheckout struct {
	Checkout string `json:"checkout"`
	// Repo is the extra repository's name, empty for the session's own.
	Repo     string `json:"repo,omitempty"`
	Manifest string `json:"manifest"`
	Size     int64  `json:"size"`
	// SHA256 is of the whole raw image, the file an export saves.
	SHA256 string `json:"sha256"`
	At     string `json:"at"`
	Reason string `json:"reason"`
	// Readable is false for an image no reader could open: the next
	// sandbox starts from the last recorded commit.
	Readable bool `json:"readable"`
}

// ParkIncomplete is a release that waits because its park did not finish.
// The sandbox's disks are still on the server.
type ParkIncomplete struct {
	Reason  string `json:"reason,omitempty"`
	RetryAt string `json:"retry_at,omitempty"`
	// Retrying is true while the release runs.
	Retrying bool `json:"retrying,omitempty"`
}

type RunParksResult struct {
	Parked     []ParkedCheckout `json:"parked"`
	Incomplete *ParkIncomplete  `json:"incomplete,omitempty"`
}

// ParkRef names one parked image.
type ParkRef struct {
	Checkout string `json:"checkout"`
	Manifest string `json:"manifest"`
}

type RunParksDiscardParams struct {
	RunID  string    `json:"run_id"`
	Parked []ParkRef `json:"parked"`
}

type ParkExportRequest struct {
	RunID string `json:"run_id"`
	ParkRef
}

// ParkExport is the length of the image that follows it.
type ParkExport struct {
	Size int64 `json:"size"`
}
