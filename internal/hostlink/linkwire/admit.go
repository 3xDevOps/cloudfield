package linkwire

// A certified worker has no record on the controller it dials. It
// connects as UserWorker with the key its machine certificate names, and
// the first channel it opens is one ChannelAdmit, whose payload is a
// Claim of at most AdmitMax bytes. Until the controller took the claim
// the connection carries nothing else. The controller rejects the channel
// and ends the connection, or accepts it and answers one Admitted as a
// frame (WriteFrame). The worker checks that certificate against the host
// key the connection proved before it opens any other channel, and ends
// the connection if it does not hold.
const (
	UserWorker   = "cloudfield-worker"
	ChannelAdmit = "cloudfield-worker-admit@1"
	AdmitMax     = 16 << 10
)

// Claim is what a worker's connection brings: its machine certificate and
// the serve order it dialed under, by reference. The key is the
// connection's own.
type Claim struct {
	Certificate string `json:"certificate"`
	// Withdrawn says the order is a withdrawal, dialed for the residents
	// the worker still holds.
	Withdrawn bool   `json:"withdrawn,omitempty"`
	Ref       string `json:"ref"`
	Epoch     uint64 `json:"epoch"`
	Seq       uint64 `json:"seq"`
}

// What an AdmissionAsk asks for: the admission the worker stored, or
// that admission only where the worker would first start the VM the
// create made.
const (
	AskAdmitted = 1
	AskMade     = 2
)

// Admitted is the controller's answer to a claim it took: its own team
// certificate.
type Admitted struct {
	Certificate string `json:"certificate"`
}

// AdmissionAsk is the payload of a guest stream that asks a worker what
// it answered the first create of one generation of a session with.
// Admission is AskAdmitted or AskMade. The worker answers the admission
// as one frame (WriteFrame), or ends the stream for a session the link
// does not hold at that generation. A worker that knows no AskMade
// refuses it.
type AdmissionAsk struct {
	Admission  int    `json:"admission"`
	Run        string `json:"run"`
	Generation int64  `json:"generation"`
}
