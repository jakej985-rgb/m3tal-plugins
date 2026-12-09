package core

import "os"

// ApplyProcessTitle sets /proc/self/comm to "m3tal-ops-conso" (Linux 15-char comm limit).
func ApplyProcessTitle() {
	if err := os.WriteFile("/proc/self/comm", []byte("m3tal-ops-conso"), 0o644); err != nil {
		return
	}
}
