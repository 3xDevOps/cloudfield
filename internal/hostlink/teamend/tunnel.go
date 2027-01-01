//go:build linux

package teamend

import (
	"context"
	"encoding/json"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hosttunnel"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// Streams is what the streams of a team's controller end in on this
// machine. Every field is set.
type Streams struct {
	copies    copyDial
	Residents *fleetsession.Residents
	// ReleaseLookup enables read-only queries for earlier epochs.
	ReleaseLookup bool
	Stage         *Stage
	Export        *Export
	// Admitted is what this machine answered the first create of run's
	// generation with, for the controller of ctx's link alone:
	// Residents.Admitted.
	Admitted func(ctx context.Context, run string, generation int64) (workercheck.Admission, error)
	// Made is Residents.Made.
	Made func(ctx context.Context, run string, generation int64) (workercheck.Admission, error)
	// Vsock is the vsock device of the VM the machine's engine holds
	// under key: vm.Host.VsockPath.
	Vsock func(key string) (string, error)
}

// tunnel is hostlink.Tunnel for the one connection its link was opened
// on.
type tunnel struct {
	streams Streams
	link    *workercheck.Link
	guests  hosttunnel.VMs
	plain   *hosttunnel.Host
}

// Tunnel is the tunnel's end for the one connection that link was opened
// on: hostlink.ServeOptions.Tunnel of that connection alone. A stream
// reaches a VM only where the worker's checks record its session as the
// link's controller's.
func (s Streams) Tunnel(link *workercheck.Link) hostlink.Tunnel {
	guests := s.Residents.Guests(link, s.Vsock)
	return &tunnel{streams: s, link: link, guests: guests, plain: hosttunnel.NewHost(guests)}
}

// Guest takes a stream the controller opened: one that stages a
// session's disks, one that asks for an export of them or carries a
// release, one to the git service of the controller's own VM, which is
// answered through a relay, or one to another of that VM's ports.
func (t *tunnel) Guest(ctx context.Context, nc ssh.NewChannel) {
	if string(nc.ExtraData()) == linkwire.StageStream {
		t.streams.Stage.serve(ctx, t.link, nc, t.streams.copies)
		return
	}
	switch string(nc.ExtraData()) {
	case linkwire.ReleaseStream:
		t.release(ctx, nc, t.streams.Residents.Release)
		return
	case linkwire.LookupReleaseStream:
		if !t.streams.ReleaseLookup {
			_ = nc.Reject(ssh.Prohibited, "release lookup unavailable")
			return
		}
		t.release(ctx, nc, t.streams.Residents.LookupRelease)
		return
	}
	var admission linkwire.AdmissionAsk
	if json.Unmarshal(nc.ExtraData(), &admission) == nil && (admission.Admission == linkwire.AskAdmitted || admission.Admission == linkwire.AskMade) {
		t.admitted(fleetsession.WithLink(ctx, t.link), admission, nc)
		return
	}
	if ask, ok := exportAsk(nc.ExtraData()); ok {
		t.streams.Export.serve(fleetsession.WithLink(ctx, t.link), ask, nc, t.streams.copies)
		return
	}
	var target hosttunnel.Target
	if err := json.Unmarshal(nc.ExtraData(), &target); err == nil && target.Port == guest.GitPort {
		t.git(ctx, nc, target)
		return
	}
	t.plain.Guest(ctx, nc)
}

func (t *tunnel) Linked(ctx context.Context, open func(extra []byte) (ssh.Channel, error)) {
	t.streams.Residents.Linked(ctx, t.link, open)
}

// streamAddr names a stream's ends for gRPC, which asks.
type streamAddr struct{}

func (streamAddr) Network() string { return "ssh" }
func (streamAddr) String() string  { return "guest-stream" }

// admitted answers one ask for an admission from the session path. A
// session ctx's link does not hold at that generation gets no answer:
// the stream is refused.
func (t *tunnel) admitted(ctx context.Context, ask linkwire.AdmissionAsk, nc ssh.NewChannel) {
	read := t.streams.Admitted
	if ask.Admission == linkwire.AskMade {
		read = t.streams.Made
	}
	admission, err := read(ctx, ask.Run, ask.Generation)
	if err != nil {
		_ = nc.Reject(ssh.Prohibited, "no such session")
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	_ = linkwire.WriteFrame(ch, admission)
	_ = ch.Close()
}
