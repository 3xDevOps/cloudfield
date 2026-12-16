package protocol

// DrawScreen is the name a client declares in kinds for a screen kind it
// draws, such as "screen:rule". Names a server does not know are ignored.
func DrawScreen(kind string) string { return "screen:" + kind }
