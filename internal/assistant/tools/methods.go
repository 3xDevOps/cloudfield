package tools

// WriteMethods are the methods the Assistant may call that change state,
// with or without a card.
func WriteMethods() []string {
	all := &Server{Access: true, Actions: true}
	var writes []string
	for _, name := range all.allowedMethods() {
		if tier, _ := all.tier(name); tier != tierRead {
			writes = append(writes, name)
		}
	}
	return writes
}
