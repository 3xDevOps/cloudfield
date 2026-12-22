//go:build linux

package server

import (
	"errors"
	"fmt"
	"maps"
	"reflect"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/workerplacement"
)

// replacedSandbox is what this controller holds of the sandbox a session
// leaves: the reservation of its generation, the layout of the spec its
// create sent, and the home and sockets its streams were served.
type replacedSandbox struct {
	Worker      string
	Generation  int64
	Reservation workerplacement.Reservation
	// Stored reports whether Reservation was read from this controller's
	// own store for exactly Generation.
	Stored bool
	Layout string
	Files  *home.Config
	Ports  map[uint32]string
}

// checkReplacement is nil only where prepared, what a create of run at
// the generation of dst would send and serve, may take the place of src
// on the worker dst selected: src's create is stored as made on its
// worker under this controller's own statement, dst is the open, unsent
// reservation of a later generation on another worker for exactly
// prepared's spec, and prepared has src's layout, home and sockets. It
// reads nothing and sends nothing: every input is the caller's own
// record, and none comes from a worker.
func checkReplacement(scope workerplacement.Scope, run domain.RunID, src replacedSandbox, dst workerplacement.Reservation, prepared vm.Prepared) error {
	if _, err := madeCreate(src.Reservation, src.Stored, scope, run, src.Generation, src.Worker); err != nil {
		return fmt.Errorf("server: the sandbox to replace: %w", err)
	}
	statement, selected := dst.Statement()
	switch {
	case !selected || dst.Closed || dst.Create.State != "" || statement.CreateID == "":
		return fmt.Errorf("server: no open, unsent create is reserved to replace generation %d of session %s", src.Generation, run)
	case dst.Operator != scope.Operator || statement.Cell != scope.Cell || statement.Team != scope.Team || statement.Controller != scope.Controller:
		return fmt.Errorf("server: the create reserved to replace generation %d of session %s is not this controller's", src.Generation, run)
	case statement.Session != string(run) || statement.Generation <= src.Generation || statement.Worker == src.Worker:
		return fmt.Errorf("server: the create reserved for session %s is no later generation on another worker than %s", run, src.Worker)
	case statement.CreateID == src.Reservation.Request.CreateID:
		return fmt.Errorf("server: the create reserved to replace generation %d of session %s is that generation's own", src.Generation, run)
	}
	if prepared.Spec == nil {
		return errors.New("server: nothing was prepared for the replacement's create")
	}
	sum, err := workerplacement.SpecSum(prepared.Spec)
	if err != nil {
		return err
	}
	layout, err := vm.Layout(prepared.Spec)
	switch {
	case err != nil:
		return err
	case sum != dst.Spec:
		return fmt.Errorf("server: the replacement of session %s is not prepared with the spec its create is reserved for", run)
	case src.Layout == "" || layout != src.Layout || prepared.Layout != layout:
		return fmt.Errorf("server: the replacement of session %s would not be laid out as generation %d was", run, src.Generation)
	case !reflect.DeepEqual(prepared.Files, src.Files):
		return fmt.Errorf("server: the replacement of session %s would not be served the home generation %d was", run, src.Generation)
	case !maps.Equal(prepared.Ports, src.Ports):
		return fmt.Errorf("server: the replacement of session %s would not be served the sockets generation %d was", run, src.Generation)
	}
	return nil
}
