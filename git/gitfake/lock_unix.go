//go:build !windows

package gitfake

import (
	"os"
	"syscall"
)

// lock holds f's lock for every process that locks the same file, as SE's
// tests/waiting.py exclusive does off Windows (flock); closing f lets go.
func lock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }
