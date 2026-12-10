// Package oslock takes and releases OS file locks, exclusive or shared: flock
// on Unix, LockFileEx on Windows. The kernel releases a lock when its file handle is
// closed, including when the holding process exits, so a lock is never left
// behind by a crashed holder.
//
// A lock belongs to the file handle, not the process: two handles on the
// same file exclude each other even within one process. (On Linux NFS mounts,
// flock is emulated with per-process fcntl locks, so this doesn't hold there.)
package oslock

import "errors"

// ErrBusy is returned by TryLock when another file handle holds the lock.
var ErrBusy = errors.New("file lock held by another file handle")

// ErrLost is matched by the error from Downgrade when the downgrade failed
// and released the lock: the file handle no longer holds it.
var ErrLost = errors.New("file lock lost")
