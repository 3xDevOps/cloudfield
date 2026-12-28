package sshd

import (
	"context"
	"encoding/json"
	"io"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunParks, permissions.View, runTarget, (*Server).runParks)
	registerGuarded(protocol.MethodRunParksDiscard, permissions.View, runTarget, (*Server).runParksDiscard)
	registerGuarded(protocol.MethodRunParksRetry, permissions.View, runTarget, (*Server).runParksRetry)
}

// parkController is the scheduler's side of the parked checkout controls.
type parkController interface {
	ParksOn() bool
	ParkStatus(ctx context.Context, run domain.RunID) (protocol.RunParksResult, error)
	DiscardParks(ctx context.Context, run domain.RunID, shown []protocol.ParkRef, actor domain.MemberID) error
	RetryPark(run domain.RunID) error
	CheckPark(ctx context.Context, run domain.RunID, ref protocol.ParkRef) (protocol.ParkExport, error)
	OpenPark(ctx context.Context, run domain.RunID, ref protocol.ParkRef) (io.ReadCloser, error)
}

// parkControls is the scheduler's parked checkout controls, nil on a
// server that parks nothing.
func (s *Server) parkControls() parkController {
	if parks, ok := s.cfg.Runs.(parkController); ok && parks.ParksOn() {
		return parks
	}
	return nil
}

// parkOwner admits only the member who owns run, in person: no other
// member whatever their role, no connector, no app relaying for them and
// no Assistant. The refusal reads the same whether or not the server
// parked anything for run.
func (s *Server) parkOwner(ctx context.Context, member domain.MemberID, method string, run domain.RunID) (parkController, *protocol.Error) {
	parks := s.parkControls()
	if parks == nil {
		return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: method + ": this server does not park checkouts"}
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, rpcError(err)
	}
	if r.MemberID != member || !signInsInPerson(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": only the member who owns session " + string(run) + " may, from their own cloudfield CLI or dashboard"}
	}
	return parks, nil
}

func (s *Server) runParks(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	run, perr := runIDParams(params)
	if perr != nil {
		return nil, perr
	}
	parks, perr := s.parkOwner(ctx, member, protocol.MethodRunParks, run)
	if perr != nil {
		return nil, perr
	}
	out, err := parks.ParkStatus(ctx, run)
	if err != nil {
		return nil, rpcError(err)
	}
	return out, nil
}

func (s *Server) runParksDiscard(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunParksDiscardParams](params)
	if perr != nil {
		return nil, perr
	}
	parks, perr := s.parkOwner(ctx, member, protocol.MethodRunParksDiscard, domain.RunID(p.RunID))
	if perr != nil {
		return nil, perr
	}
	if err := parks.DiscardParks(ctx, domain.RunID(p.RunID), p.Parked, member); err != nil {
		return nil, rpcError(err)
	}
	return struct{}{}, nil
}

func (s *Server) runParksRetry(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	run, perr := runIDParams(params)
	if perr != nil {
		return nil, perr
	}
	parks, perr := s.parkOwner(ctx, member, protocol.MethodRunParksRetry, run)
	if perr != nil {
		return nil, perr
	}
	if err := parks.RetryPark(run); err != nil {
		return nil, rpcError(err)
	}
	return struct{}{}, nil
}

// serveParkExport streams one parked checkout to its session's member. The
// acknowledgement goes out before the server rebuilds the image, which can
// take minutes, and no byte of the image goes out before the whole of it
// matched its recorded digest. A member removed, or a session handed to
// another member, ends the stream.
func (s *Server) serveParkExport(ctx context.Context, member domain.MemberID, ch subsystemConn) {
	defer func() { _ = ch.Close() }()
	stopContext := context.AfterFunc(ctx, func() { _ = ch.Close() })
	defer stopContext()
	var req protocol.ParkExportRequest
	if err := readDevelopmentHeader(ch, &req); err != nil {
		refuseDevelopmentStream(ch, err)
		return
	}
	if req.RunID == "" {
		refuseDevelopmentStream(ch, invalidParams("run_id is required"))
		return
	}
	run := domain.RunID(req.RunID)
	authorize := func(ctx context.Context) error {
		if err := s.checkMember(ctx, member); err != nil {
			return err
		}
		if err := checkRunView(ctx, s.cfg.Store, member, run); err != nil {
			return err
		}
		if _, perr := s.parkOwner(ctx, member, protocol.SubsystemParkExport, run); perr != nil {
			return perr
		}
		return nil
	}
	if err := authorize(ctx); err != nil {
		refuseDevelopmentStream(ch, err)
		return
	}
	parks := s.parkControls()
	meta, err := parks.CheckPark(ctx, run, req.ParkRef)
	if err != nil {
		refuseDevelopmentStream(ch, err)
		return
	}
	data, err := json.Marshal(meta)
	if err != nil {
		refuseDevelopmentStream(ch, err)
		return
	}
	ctx, finish := developmentStreamLifetime(ctx, ch, authorize)
	defer finish(-1)
	interrupt := func() { finish(1) }
	if err = developmentStreamWrite(interrupt, func() error { return writeJSONLine(ch, protocol.DevStreamResponse{OK: true, Data: data}) }); err != nil {
		return
	}
	source, err := parks.OpenPark(ctx, run, req.ParkRef)
	if err != nil {
		finish(1)
		return
	}
	closeSource := sync.OnceFunc(func() { _ = source.Close() })
	defer closeSource()
	stopSource := context.AfterFunc(ctx, closeSource)
	defer stopSource()
	buf := make([]byte, 256<<10)
	for remaining := meta.Size; remaining > 0; {
		want := int(min(int64(len(buf)), remaining))
		if n, readErr := io.ReadFull(source, buf[:want]); readErr != nil || n != want {
			finish(1)
			return
		}
		if err = developmentStreamWrite(interrupt, func() error { _, werr := ch.Write(buf[:want]); return werr }); err != nil {
			return
		}
		remaining -= int64(want)
	}
	finish(0)
}
