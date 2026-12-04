package edgetest

import (
	"context"
	"fmt"
	"testing"
	"time"

	edgeagent "github.com/3xDevOps/cloudfield/internal/edge/agent"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/edge/relay"
)

// enrollHold tells read the claim an enrollment read and holds it there
// until proceed closes.
type enrollHold struct {
	read    chan<- bool
	proceed <-chan struct{}
}

// holdNextEnroll is the relay's view of the edge's account service,
// holding the next enrollment after a hold is put on next.
type holdNextEnroll struct {
	relay.Directory
	next chan enrollHold
}

func (d holdNextEnroll) Enroll(ctx context.Context, serverID, name string, policy edgeproto.AccessPolicy, origin, agentVersion string) (bool, error) {
	claimed, err := d.Directory.Enroll(ctx, serverID, name, policy, origin, agentVersion)
	select {
	case hold := <-d.next:
		hold.read <- claimed
		<-hold.proceed
	default:
	}
	return claimed, err
}

// TestClaimReportedAcrossAMoveProbe claims an unclaimed server while the
// probe of `cloudfield-server edge move`, which enrolls with the server's
// host key and so replaces the running server's control connection,
// holds the server's turn at the edge after it read the server
// unclaimed. The server's report of the claim waits for that enrollment.
// The edge records the claim once the probe's enrollment ends, and the
// server comes back claimed, with the claimant as its owner at the edge
// and on the server: nobody claims it twice.
func TestClaimReportedAcrossAMoveProbe(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	next := make(chan enrollHold, 1)
	waiting := make(chan string, 8)
	h.directory = func(d relay.Directory) relay.Directory { return holdNextEnroll{d, next} }
	h.turnWait = func(serverID string) {
		select {
		case waiting <- serverID:
		default:
		}
	}
	h.stopEdge()
	h.startEdge()
	s := h.newServer(edgeproto.PolicyAccount)
	al := h.login(alice)[0]

	read, proceed := make(chan bool, 1), make(chan struct{})
	next <- enrollHold{read, proceed}
	held, err := edgeagent.OpenState(s.dir).HoldPin()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	probe := moveAgent(t, s, h.relayURL)
	moved := make(chan error, 1)
	go func() {
		_, moveErr := probe.Move(t.Context(), "http://127.0.0.3:9", held, moveCommands)
		moved <- moveErr
	}()
	select {
	case claimed := <-read:
		if claimed {
			t.Fatal("the move's probe read the server claimed before the claim")
		}
	case <-time.After(waitTimeout):
		t.Fatal("the move's probe did not enroll")
	}

	res, err := h.claim(al, s.claimCode(t, time.Now()))
	if err != nil || res.Config.ServerID != s.id {
		t.Fatalf("claim while the probe enrolls: %+v, %v", res.Config, err)
	}
	select {
	case id := <-waiting:
		if id != s.id {
			t.Fatalf("%s waited for its turn, want the claim report of %s", id, s.id)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the server's claim report did not wait for the probe's enrollment")
	}
	close(proceed)
	select {
	case err := <-moved:
		if err == nil {
			t.Fatal("move to an address the edge does not announce succeeded")
		}
	case <-time.After(waitTimeout):
		t.Fatal("the move did not end")
	}

	st := h.edgeStore()
	eventually(t, "the edge records the claim", func() error {
		srv, err := st.Server(context.Background(), s.id)
		if err != nil || srv.Owner == nil || srv.Owner.Subject != fmt.Sprint(alice.ID) {
			return fmt.Errorf("owner %+v, %v", srv.Owner, err)
		}
		if servers, err := al.edge.Servers(context.Background()); err != nil || len(servers) != 1 || servers[0].ID != s.id || !servers[0].Online {
			return fmt.Errorf("alice's servers %+v, %v", servers, err)
		}
		return nil
	})
	backOnline(t, h, s)
	if owner, err := s.state().Owner(); err != nil || owner == nil || owner.Login != alice.Login {
		t.Fatalf("the server's owner %+v, %v; want alice", owner, err)
	}
	if srv, err := st.Server(context.Background(), s.id); err != nil || srv.Owner == nil || srv.Owner.Login != alice.Login {
		t.Fatalf("the edge's owner %+v, %v once the server is back; want alice", srv.Owner, err)
	}
}
