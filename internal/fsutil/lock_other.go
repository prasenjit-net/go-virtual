//go:build !unix

package fsutil

import "os"

// Folder locking is only implemented on Unix. Elsewhere the lock is
// advisory-free: running two writers on one folder is not detected.
func lockFile(f *os.File) error   { return nil }
func unlockFile(f *os.File) error { return nil }

func isUnsupportedSync(err error) bool { return true }
