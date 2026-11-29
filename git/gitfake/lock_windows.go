//go:build windows

package gitfake

import (
	"os"

	"golang.org/x/sys/windows"
)

// lock holds f's lock for every process that locks the same file, as SE's
// tests/waiting.py exclusive does on Windows (LockFileEx over the file's
// first byte); closing f lets go.
func lock(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, new(windows.Overlapped))
}
