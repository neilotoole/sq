//go:build !linux

package ioz

// getACL returns nil: ACLs are supported only on Linux.
func getACL(string) []byte { return nil }

// setACL does nothing.
func setACL(string, []byte) bool { return true }
