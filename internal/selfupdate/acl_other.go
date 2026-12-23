//go:build !linux && !darwin

package selfupdate

func aclReason(p string) string { return hasACL(p) }
