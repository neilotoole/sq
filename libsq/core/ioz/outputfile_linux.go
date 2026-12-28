package ioz

import "golang.org/x/sys/unix"

// xattrACL is the extended attribute that holds a file's POSIX ACL.
const xattrACL = "system.posix_acl_access"

// getACL returns the ACL of the file at path, or nil if it has none, or if the
// filesystem doesn't support ACLs.
func getACL(path string) []byte {
	size, err := unix.Getxattr(path, xattrACL, nil)
	if err != nil || size == 0 {
		return nil
	}
	acl := make([]byte, size)
	if size, err = unix.Getxattr(path, xattrACL, acl); err != nil {
		return nil
	}
	return acl[:size]
}

// setACL sets the ACL of the file at path. If acl is nil, it removes any ACL that
// the file inherited from its dir. It returns false if that fails.
func setACL(path string, acl []byte) bool {
	if acl != nil {
		return unix.Setxattr(path, xattrACL, acl, 0) == nil
	}
	return getACL(path) == nil || unix.Removexattr(path, xattrACL) == nil
}
