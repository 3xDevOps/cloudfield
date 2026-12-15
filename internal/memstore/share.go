package memstore

// ShareRefusal is why an entry cannot be made shareable.
type ShareRefusal struct{ Reason string }

func (e *ShareRefusal) Error() string { return e.Reason }

var (
	errPrivateFolder    = &ShareRefusal{"private notes are never shared"}
	errTouchedPrivate   = &ShareRefusal{"this entry was written after reading a private note, so it is never shared"}
	errQuarantined      = &ShareRefusal{"quarantined entries cannot be shared"}
	errPersonOnlySource = &ShareRefusal{"this entry comes from a question only you may answer, so it cannot be shared"}
	errAllWorkspaces    = &ShareRefusal{"this entry applies to all your workspaces, so it cannot be shared"}
	errNotActive        = &ShareRefusal{"only an active entry can be shared"}
)

// NeverShareable returns why e may never be made shareable, or nil when the
// person may share it. The table's CHECKs hold the same list.
func NeverShareable(e Entry) error {
	switch {
	case e.Kind == KindPrivate:
		return errPrivateFolder
	case e.TouchedPrivate:
		return errTouchedPrivate
	case e.State == StateQuarantined:
		return errQuarantined
	case e.PersonOnly:
		return errPersonOnlySource
	case e.WorkspaceID == "":
		return errAllWorkspaces
	case e.State != StateActive:
		return errNotActive
	}
	return nil
}

// StateOnWrite is the state of an entry written from a context at level:
// quarantined from team or outside, and from a level it does not know.
func StateOnWrite(level Level) State {
	switch level {
	case LevelPerson, LevelServer, LevelOwn:
		return StateActive
	}
	return StateQuarantined
}

// Confirmed reports whether text written by writtenBy counts as confirmed.
func Confirmed(writtenBy string) bool { return writtenBy == ByPerson || writtenBy == ByServer }
