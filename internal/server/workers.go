package server

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"io"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	releasev1 "github.com/cloudfield-ai/cloudfield/wire/release/v1"
)

// WorkerEnvironment is one pinned pair of raw disks. The caller closes
// both streams. Check revalidates the pin and its grant for this worker.
type WorkerEnvironment struct {
	Member                     string
	Generation                 uint64
	ImageDigest, ProgramDigest string
	ImageSize, ProgramSize     int64
	Image, Program             io.ReadCloser
	Check                      func(context.Context) error
}

// WorkerSessions is what a controller creates its team's sessions on
// workers with. Nothing sets one yet: a server made without it runs every
// session as it always has, and opens nothing to a worker.
type WorkerSessions struct {
	// Anchor is the operator's root key, pinned apart from anything a
	// connection brings.
	Anchor ed25519.PublicKey
	// Operator, Cell, Team and Epoch are the scope of this controller's
	// team certificate. Its key is the server's SSH host key.
	Operator, Cell, Team string
	Epoch                int64
	// Reader is the service that reads this controller's snapshot of its
	// workers, and the key it is pinned by.
	Reader fleetlink.Endpoint
	// Source overrides the client of Reader, primarily for tests.
	Source func(workeradmission.Reports) (workeradmission.Source, error)
	// Service and Path are the selection service, as
	// workerplacement.Parts has them. Certificate is what this controller
	// shows both services.
	Service     fleetlink.Endpoint
	Path        string
	Certificate tls.Certificate
	// Environment is the SHA-256 the machines name the disk of the saved
	// environment image by, and empty for any other image; nil has none.
	Environment func(ctx context.Context, run, image string) (string, error)
	// LaunchEnvironment opens the selected image and its program at
	// offset zero. CheckEnvironment revalidates the same selection at
	// create and first boot, including retries without a new transfer.
	LaunchEnvironment func(ctx context.Context, selected workerplacement.Reservation, image, digest string) (WorkerEnvironment, error)
	CheckEnvironment  func(ctx context.Context, selected workerplacement.Reservation) error
	// GetClientCertificate overrides Certificate for both services.
	// Each connection must request a certificate. Calls may overlap.
	GetClientCertificate func(*tls.CertificateRequestInfo) (*tls.Certificate, error)
	// Set both paths to hold a worker while staging and open its
	// create window only when the controller is ready to send.
	HoldPath, FinalizePath string
	// ReleaseHoldPath optionally confirms the return of unopened editor holds
	// on the same selection service.
	ReleaseHoldPath string
	// Selector and Holder take the place of Service: see
	// workerplacement.Parts.
	Selector workerplacement.Selector
	Holder   workerplacement.Holder
	// EnvironmentDefaults returns the verified image defaults for the
	// exact publication before selection. Missing evidence is an error
	// even when the image has no defaults.
	EnvironmentDefaults func(ctx context.Context, run, image, digest string) (env []string, workingDir string, err error)
	// Limits refuses a VM the team may not have. Nil reads the team's
	// signed limits, without which nothing is created.
	Limits func(context.Context, workerplacement.Scope, workerplacement.Request) error
	// AdmitWait is how long a worker's connection waits for the first read
	// of the team's view before it is refused. Zero refuses it at once.
	AdmitWait time.Duration
	// MachineCertificate is the certificate issued to worker last, put on
	// each link that opens in place of the one it brought. Nil keeps that.
	MachineCertificate func(worker string) string
	// SignIns has the workers also run the sign-ins of members' default
	// Claude Code logins, each in a VM of its own. It needs HoldPath and
	// FinalizePath. Off, they run where they did.
	SignIns bool
	// SandboxImage opts into the worker's standard image for private
	// editors and isolated Assistants. Empty leaves the paths disabled.
	SandboxImage string
	// TimedRelease allows the scheduler to release a sleeping session
	// through its worker. Joined machines never take this path.
	TimedRelease bool
	// CaptureGitOnly stages a worker's frozen Git work and state at end.
	// It keeps the sandbox placed and never authorizes its removal.
	CaptureGitOnly bool
	// ConfirmRelease checks the required copies after local approval and
	// before every release send, including an ordinary end. TimedRelease
	// requires this trusted callback in addition to Mark.
	ConfirmRelease releasev1.Confirm
	// Mark says when what the controller stored of a session is on every
	// copy this deployment requires before a worker removes it. There is
	// no default: workerrelease.LocalDisk is for a controller whose one
	// required copy is its own disk.
	Mark workerrelease.Mark
	// StateDir is the one directory a session's state disk holds, a
	// relative path, and StateTarget where a worker mounts it in the
	// sandbox: what this server's own configuration gives every create.
	StateDir, StateTarget string
	// Class is the class every sandbox is asked for in, and Lifetime how
	// long after its create is first asked a sandbox may exist on its
	// worker. Neither has a default.
	Class    string
	Lifetime time.Duration
	// CPUs is how many CPUs every worker of Class is verified to have: the
	// smallest one's count, from the deployment's own configuration and
	// never from a worker's report. Only a ControllerOnly server reads it,
	// and it does not start without it.
	CPUs int
	// Build is what shows that the workers run this server's own binary.
	// Nil, no session that has the server's binary is made on a worker.
	Build *WorkerBuild
	// Joined says the workers are the machines joined to this server. A
	// session is then on workers only where its launch gave it to one
	// (domain.Run.ChosenMachine), and every other stays on this server.
	Joined bool
	// Fleet assigns the joined machines their sessions, and is set with
	// Joined: *localfleet.Issuer.
	Fleet MachineAssignments
	// Replace is what a session whose worker is lost is replaced on. Nil,
	// no session is replaced.
	Replace *WorkerReplace
}

// MachineAssignments is what gives a joined machine this server's sessions
// and takes them away.
type MachineAssignments interface {
	// Withdraw takes machine's assignment away for good. It is durable once
	// it returns, may be repeated, and keeps the first at.
	Withdraw(ctx context.Context, machine string, at time.Time, sessionsStopped bool) error
	// Withdrawn reports the first withdrawal and whether all sessions
	// were confirmed stopped when the assignment was withdrawn.
	Withdrawn(machine string) (at time.Time, sessionsStopped, ok bool, err error)
}

// WorkerCreate is one create as this controller stored it: the worker it
// was selected for, under which order, and the session, generation and
// create ID its statement names.
type WorkerCreate struct {
	Worker, OrderRef string
	Session          string
	Generation       int64
	CreateID         string
}

// WorkerReplace is the proof and the inputs a replacement goes on. Every
// field is set, and none of it is read from a worker's link.
type WorkerReplace struct {
	// Loss answers when the worker of src, a create this controller
	// stored as made, was first confirmed lost: the same time at every
	// call, and an error unless that worker is confirmed lost and fenced
	// from the team now.
	Loss func(ctx context.Context, src WorkerCreate) (time.Time, error)
	// Confirm is nil only while dst is the create that replaces src under
	// the loss at lostAt. It is asked before anything is sent and again
	// before the session is handed over.
	Confirm func(ctx context.Context, src, dst WorkerCreate, lostAt time.Time) error
	// Prepared prepares, within ctx's time, what the create of
	// generation of run would send and serve in place of its sandbox of
	// the generation source, and answers it with the layout its caller
	// holds of that sandbox. It keeps nothing: each replacement prepares
	// its own.
	Prepared func(ctx context.Context, run string, source, generation int64) (prepared vm.Prepared, layout string, err error)
}

// WorkerBuild is the evidence a controller holds of the one build its
// deployment runs and of the workers that run it. Every field is set, and
// nothing here is read from a worker's link.
type WorkerBuild struct {
	// Artifact is the SHA-256, in hex, of the server artifact, recorded
	// apart from the binary itself.
	Artifact string
	// Fleet answers the build the fleet's settings have every worker run
	// now.
	Fleet func(ctx context.Context) (string, error)
	// Eligible is every worker a create of this team may be staged on.
	// It is fixed when the server starts: a worker outside it takes no
	// create, whatever selects it.
	Eligible []string
	// Current, when set, is asked for that set each time instead, for
	// workers that join while the server runs.
	Current func() []string
	// Worker answers what worker, one of Eligible, was last shown to
	// run. An error is a worker nothing is shown of.
	Worker func(ctx context.Context, worker string) (WorkerEvidence, error)
}

func (b *WorkerBuild) workers() []string {
	if b.Current != nil {
		return b.Current()
	}
	return b.Eligible
}

// WorkerEvidence is what one worker was shown to run: its binary's
// SHA-256 in hex, and the directory its state disks hold with where it
// mounts one in a sandbox.
type WorkerEvidence struct {
	Build                 string
	StateDir, StateTarget string
}

// workerLinks is a server's running WorkerSessions: admit is
// sshd.Config.WorkerAdmit and streamsOf sshd.Config.WorkerStreams, run
// keeps the team's view current until ctx ends, hosts is the VM runtime's
// vm.Config.Hosts, and its Session the scheduler's.
type workerLinks interface {
	scheduler.WorkerSessions
	admit(ctx context.Context, conn *sshd.HostConn, p workeradmission.Presented) (teamCertificate string, ended func(), err error)
	streamsOf(ctx context.Context, conn *sshd.HostConn, nc ssh.NewChannel)
	hosts() vm.Hosts
	run(ctx context.Context)
	lastSave(ctx context.Context, run *domain.Run) (at *time.Time, failed string)
	machineGone(ctx context.Context, by domain.MemberID, p protocol.HostRemoveParams) error
	// reached is whether the link of host its sessions are served on is open.
	reached(ctx context.Context, host domain.HostID) bool
	// linked is nil while worker's admitted link takes a new create, and
	// renew puts a renewed certificate on it.
	linked(worker string) error
	renew(worker, certificate string) error
}
