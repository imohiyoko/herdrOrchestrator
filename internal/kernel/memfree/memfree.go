// Package memfree はこのマシンの空きメモリ率(%)を読む。
package memfree

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// Percent は空きメモリ率(0〜100)。読めなければ ok=false。
// macOS は sysctl kern.memorystatus_level(memory_pressure が出す free percentage と同じ値)、
// Linux は /proc/meminfo の MemAvailable / MemTotal。
// テストでは差し替える。
var Percent = read

func read() (int, bool) {
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.Command("sysctl", "-n", "kern.memorystatus_level").Output()
		if err != nil {
			return 0, false
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(out)))
		return n, err == nil && n >= 0 && n <= 100
	case "linux":
		b, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0, false
		}
		return parseMeminfo(string(b))
	}
	return 0, false
}

func parseMeminfo(s string) (int, bool) {
	var total, avail int64
	seen := false
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			continue
		}
		n, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil {
			continue
		}
		switch k {
		case "MemTotal":
			total = n
		case "MemAvailable":
			avail, seen = n, true
		}
	}
	if !seen || total <= 0 || avail < 0 || avail > total {
		return 0, false
	}
	return int(avail * 100 / total), true
}
