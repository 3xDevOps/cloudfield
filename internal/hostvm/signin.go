package hostvm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// signInSpec is the engine's spec for the VM of the sign-in called name,
// less its home. A sign-in has an image, a home and nothing else: what a
// session has beside them is refused, a run ID too.
func signInSpec(name string, h *hostpb.HostSpec) (runtime.Spec, error) {
	if h == nil {
		return runtime.Spec{}, errors.New("a create carries the VM's spec")
	}
	for _, k := range []struct {
		what string
		set  bool
	}{
		{"a setup script", h.GetSetupScript() != ""},
		{"nested Docker", h.GetNestedDocker()},
		{"sudo", h.GetSudo()},
		{"an egress list", h.GetEgress() || h.GetEgressList() != nil},
	} {
		if k.set {
			return runtime.Spec{}, fmt.Errorf("a sign-in's VM has no %s", k.what)
		}
	}
	h = proto.CloneOf(h)
	h.Home = nil
	spec, err := plainSpec(name, h)
	if err != nil {
		return runtime.Spec{}, err
	}
	if spec.Env[coordtransport.RunIDEnv] != "" {
		return runtime.Spec{}, errors.New("a sign-in's VM carries no session's ID")
	}
	return spec, spec.Validate()
}

// takesSignIn is Teams.Takes for a sign-in's VM, on a machine that
// carries streams or does not.
func takesSignIn(name string, h *hostpb.HostSpec, streams bool) error {
	if len(h.GetHome()) > 0 && !streams {
		return errors.New("this host does not take a VM with a home yet")
	}
	if _, _, err := streamMounts("/", h); err != nil {
		return err
	}
	_, err := signInSpec(name, h)
	return err
}

// askedSignIn is asked for a sign-in's VM.
func (s *Service) askedSignIn(ctx context.Context, req *hostpb.CallRequest) (runtime.Spec, error) {
	name, h := req.GetRunId(), req.GetSpec()
	if err := takesSignIn(name, h, s.home != nil); err != nil {
		return runtime.Spec{}, err
	}
	spec, err := signInSpec(name, h)
	if err != nil || len(h.GetHome()) == 0 {
		return spec, err
	}
	if spec.Mounts, err = s.home(ctx, name, req.GetGeneration(), h); err != nil {
		return runtime.Spec{}, err
	}
	return spec, spec.Validate()
}

// home is how team's Service gives a sign-in's VM its home, and nil where
// the machine carries no streams. The VM gets the managed settings file
// of this machine beside it, as a session's does.
func (t *Teams) home(team teamkey.Key) func(ctx context.Context, run string, generation int64, h *hostpb.HostSpec) ([]runtime.Mount, error) {
	if t.streams == nil {
		return nil
	}
	streams, own, settings := t.streams, filepath.Join(t.dataDir, "teams", team.String()), filepath.Join(t.dataDir, "session-settings")
	return func(ctx context.Context, run string, generation int64, h *hostpb.HostSpec) ([]runtime.Mount, error) {
		create, _ := ctx.Value(statedKey{}).(string)
		if create == "" {
			return nil, errors.New("this machine makes a sign-in's VM only under a create statement")
		}
		mounts, sockets, err := streamMounts(filepath.Join(own, "streams", run, strconv.FormatInt(generation, 10)), h)
		var file string
		if err == nil {
			file, err = sessionSettings(settings)
		}
		if err == nil {
			err = streams.Listen(ctx, Binding{Team: team, Run: run, Generation: generation, Create: create}, sockets)
		}
		if err != nil {
			// The reason may name this machine's paths: it is not answered.
			slog.Warn("hostvm: a sign-in's home is not carried", "team", team, "sign_in", run, "generation", generation, "error", err)
			return nil, errors.New("this machine does not carry the home of that sign-in")
		}
		return append(mounts, runtime.Mount{HostPath: file, ContainerPath: runtime.SessionSettingsTarget, ReadOnly: true, Kind: runtime.MountRootFile}), nil
	}
}

// RemoveAttempt removes the VM of generation of team's attempt called name
// with its streams, and answers nil only once this machine holds no VM of
// that name. It waits for the calls taken on that VM before, and one that
// failed is tried again by asking again. A VM of another generation, and
// one this machine recorded no generation of, is an error and is kept.
//
// team is the caller's own knowledge: no link is read.
func (t *Teams) RemoveAttempt(ctx context.Context, team teamkey.Key, name string, generation int64) error {
	if !team.Valid() || vmkind.WorkerAttempt(name) == "" || generation < 1 {
		return fmt.Errorf("no attempt %q of generation %d", name, generation)
	}
	s, err := t.service(team)
	if err != nil {
		return err
	}
	id := make([]byte, 16)
	if _, err = rand.Read(id); err != nil {
		return err
	}
	reply := s.runner.Call(ctx, &hostpb.CallRequest{
		OpId: hex.EncodeToString(id), RunId: name, Generation: generation, Seq: s.runner.LastOf(name, generation) + 1, Op: "destroy",
	})
	if reply.GetStatus() != hostcall.StatusDone {
		return fmt.Errorf("remove the VM of attempt %s: %s: %s", name, reply.GetStatus(), reply.GetError())
	}
	// A create cut short before it recorded its generation may have left
	// its streams, which the call above then does not end.
	if s.unlisten != nil {
		if err = s.unlisten(ctx, name, generation); err != nil {
			return fmt.Errorf("end the streams of attempt %s: %w", name, err)
		}
	}
	made, err := s.made(ctx, name)
	if err == nil && made != 0 {
		err = fmt.Errorf("this machine holds a VM of attempt %s at generation %d", name, made)
	}
	return err
}
