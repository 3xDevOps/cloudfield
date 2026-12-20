package connection

// StdioError separates member-facing actions from operator diagnostics.
// Dispatched means the tools/call request may have reached the process.
type StdioError struct {
	Code       string
	Action     string
	Dispatched bool
	message    string
	cause      error
}

func (e *StdioError) Error() string { return e.message }
func (e *StdioError) Unwrap() error { return e.cause }
