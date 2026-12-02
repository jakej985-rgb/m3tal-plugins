package core

import "os"

// ApplyProcessTitle sets /proc/self/comm to "m3tal-ops-conso" (Linux 15-char comm limit).
func ApplyProcessTitle() {
	_ = os.WriteFile("/proc/self/comm", []byte("m3tal-ops-conso"), 0o644)
}
