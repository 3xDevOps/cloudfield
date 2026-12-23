//go:build !linux && !darwin

package selfupdate

func carriesACL(p string) bool { return hasACL(p) }

func aclReason(string) string { return "" }
