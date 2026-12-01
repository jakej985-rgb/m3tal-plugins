package core

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// ApplyProcessTitle sets /proc/self/comm to "m3tal-ops-console" (truncated to Linux 15-char comm limit).
func ApplyProcessTitle() {
	var comm [16]byte
	copy(comm[:], "m3tal-ops-console")
	comm[15] = 0
	_, _, _ = unix.Syscall(unix.SYS_PRCTL, unix.PR_SET_NAME, uintptr(unsafe.Pointer(&comm[0])), 0)
}
