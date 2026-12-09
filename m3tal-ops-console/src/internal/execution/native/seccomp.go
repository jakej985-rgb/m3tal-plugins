package native

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

const (
	bpfLD  = 0x00
	bpfJMP = 0x05
	bpfRET = 0x06
	bpfW   = 0x00
	bpfABS = 0x20
	bpfJEQ = 0x10
	bpfK   = 0x00

	auditArchX8664  uint32 = 0xc000003e
	auditArchAArch64 uint32 = 0xc00000b7

	seccompRetKillProcess uint32 = 0x80000000
	seccompRetErrnoEPERM  uint32 = 0x00050001 // SECCOMP_RET_ERRNO | EPERM
	seccompRetAllow       uint32 = 0x7fff0000
)

type sockFilter struct {
	Code uint16
	JT   uint8
	JF   uint8
	K    uint32
}

// BuildSeccompBPFFilter compiles a raw Linux cBPF seccomp filter matching config/sandbox/seccomp-default.json
// for the current architecture (amd64 or arm64). Returns nil on unsupported architectures.
func BuildSeccompBPFFilter() ([]byte, error) {
	arch, blocked := archSyscalls()
	if arch == 0 || len(blocked) == 0 {
		return nil, nil
	}

	var insns []sockFilter
	// 0: load seccomp_data.arch (offset 4)
	insns = append(insns, sockFilter{Code: bpfLD | bpfW | bpfABS, K: 4})
	// 1: if arch == expected, skip KILL (jt=1)
	insns = append(insns, sockFilter{Code: bpfJMP | bpfJEQ | bpfK, JT: 1, JF: 0, K: arch})
	// 2: kill mismatched arch
	insns = append(insns, sockFilter{Code: bpfRET | bpfK, K: seccompRetKillProcess})
	// 3: load seccomp_data.nr (offset 0)
	insns = append(insns, sockFilter{Code: bpfLD | bpfW | bpfABS, K: 0})

	// Check each blocked syscall; on match jump to final deny instruction.
	n := len(blocked)
	for i, nr := range blocked {
		// Remaining JEQ instructions after this one + 1 ALLOW instruction
		jumpToDeny := uint8((n - 1 - i) + 1)
		insns = append(insns, sockFilter{Code: bpfJMP | bpfJEQ | bpfK, JT: jumpToDeny, JF: 0, K: nr})
	}
	// Default allow
	insns = append(insns, sockFilter{Code: bpfRET | bpfK, K: seccompRetAllow})
	// Deny target
	insns = append(insns, sockFilter{Code: bpfRET | bpfK, K: seccompRetErrnoEPERM})

	var buf bytes.Buffer
	for _, ins := range insns {
		if err := binary.Write(&buf, binary.LittleEndian, ins); err != nil {
			return nil, fmt.Errorf("encode bpf instruction: %w", err)
		}
	}
	return buf.Bytes(), nil
}

// NewSeccompFilterPipe creates an os.Pipe preloaded with the compiled BPF filter so bwrap
// can consume it via --seccomp 3.
func NewSeccompFilterPipe() (*os.File, error) {
	bpf, err := BuildSeccompBPFFilter()
	if err != nil || len(bpf) == 0 {
		return nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(bpf); err != nil {
		_ = w.Close()
		_ = r.Close()
		return nil, err
	}
	_ = w.Close()
	return r, nil
}

func archSyscalls() (uint32, []uint32) {
	switch runtime.GOARCH {
	case "amd64":
		return auditArchX8664, []uint32{
			unix.SYS_KEXEC_LOAD,
			unix.SYS_KEXEC_FILE_LOAD,
			unix.SYS_REBOOT,
			unix.SYS_SWAPON,
			unix.SYS_SWAPOFF,
			unix.SYS_INIT_MODULE,
			unix.SYS_FINIT_MODULE,
			unix.SYS_DELETE_MODULE,
			unix.SYS_ACCT,
			unix.SYS_SETTIMEOFDAY,
			unix.SYS_CLOCK_SETTIME,
			unix.SYS_MOUNT,
			unix.SYS_UMOUNT2,
			unix.SYS_PIVOT_ROOT,
			unix.SYS_CHROOT,
			unix.SYS_PTRACE,
			unix.SYS_PROCESS_VM_READV,
			unix.SYS_PROCESS_VM_WRITEV,
			unix.SYS_BPF,
			unix.SYS_USERFAULTFD,
			unix.SYS_OPEN_BY_HANDLE_AT,
			unix.SYS_PERF_EVENT_OPEN,
			unix.SYS_KEYCTL,
			unix.SYS_ADD_KEY,
			unix.SYS_REQUEST_KEY,
		}
	case "arm64":
		return auditArchAArch64, []uint32{
			unix.SYS_KEXEC_LOAD,
			unix.SYS_KEXEC_FILE_LOAD,
			unix.SYS_REBOOT,
			unix.SYS_SWAPON,
			unix.SYS_SWAPOFF,
			unix.SYS_INIT_MODULE,
			unix.SYS_FINIT_MODULE,
			unix.SYS_DELETE_MODULE,
			unix.SYS_ACCT,
			unix.SYS_SETTIMEOFDAY,
			unix.SYS_CLOCK_SETTIME,
			unix.SYS_MOUNT,
			unix.SYS_UMOUNT2,
			unix.SYS_PIVOT_ROOT,
			unix.SYS_CHROOT,
			unix.SYS_PTRACE,
			unix.SYS_PROCESS_VM_READV,
			unix.SYS_PROCESS_VM_WRITEV,
			unix.SYS_BPF,
			unix.SYS_USERFAULTFD,
			unix.SYS_OPEN_BY_HANDLE_AT,
			unix.SYS_PERF_EVENT_OPEN,
			unix.SYS_KEYCTL,
			unix.SYS_ADD_KEY,
			unix.SYS_REQUEST_KEY,
		}
	default:
		return 0, nil
	}
}
