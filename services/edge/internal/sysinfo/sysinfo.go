// Package sysinfo reads the receiver box's health figures for the health frame.
package sysinfo

import (
	"context"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// CPUTempC is the SoC temperature (Linux thermal zone 0), or 0 when unavailable.
func CPUTempC() float64 {
	b, err := os.ReadFile("/sys/class/thermal/thermal_zone0/temp")
	if err != nil {
		return 0
	}
	milli, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil {
		return 0
	}
	return math.Round(milli/100) / 10
}

// DiskFreeMB is the space available to the daemon on the filesystem holding dir.
func DiskFreeMB(dir string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize) / (1 << 20)
}

// ChronyOffsetMs is chrony's last measured offset of the system clock (positive = the receiver
// clock is ahead of its reference), from `chronyc -c tracking`. ok is false without chrony.
func ChronyOffsetMs(ctx context.Context) (ms int64, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "chronyc", "-c", "tracking").Output()
	if err != nil {
		return 0, false
	}
	return parseChrony(string(out))
}

// parseChrony reads the "Last offset" field (index 5, seconds) of chronyc's CSV tracking line.
func parseChrony(line string) (int64, bool) {
	f := strings.Split(strings.TrimSpace(line), ",")
	if len(f) < 6 {
		return 0, false
	}
	s, err := strconv.ParseFloat(f[5], 64)
	if err != nil {
		return 0, false
	}
	return int64(math.Round(s * 1000)), true
}
