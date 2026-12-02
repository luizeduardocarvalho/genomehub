package cmd

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/dustin/go-humanize"
)

// parseBandwidth parses human-readable upload bandwidth limits such as
// "10MB/s", "500KB/s", "25MiB/s", or "0" (unlimited) into bytes per second.
func parseBandwidth(spec string) (int64, error) {
	s := strings.TrimSpace(spec)
	if s == "" || s == "0" {
		return 0, nil
	}
	low := strings.ToLower(s)
	low = strings.TrimSuffix(low, "/s")
	low = strings.TrimSuffix(low, "ps")
	low = strings.TrimSpace(low)
	if low == "" || low == "0" {
		return 0, nil
	}
	n, err := humanize.ParseBytes(low)
	if err != nil {
		return 0, fmt.Errorf("parse --max-bandwidth %q (e.g. 10MB/s, 500KB/s): %w", spec, err)
	}
	if n > math.MaxInt64 {
		return 0, fmt.Errorf("--max-bandwidth %q overflows int64", spec)
	}
	return int64(n), nil
}

// parseCPULimit parses a CPU budget given as a percentage of host CPUs
// (e.g. "50%") or an explicit core count (e.g. "2"). Empty or "0" returns 0
// (unbounded).
func parseCPULimit(spec string, numCPU int) (int, error) {
	s := strings.TrimSpace(spec)
	if s == "" || s == "0" {
		return 0, nil
	}
	if numCPU < 1 {
		numCPU = 1
	}
	if strings.HasSuffix(s, "%") {
		pctStr := strings.TrimSpace(strings.TrimSuffix(s, "%"))
		pct, err := strconv.ParseFloat(pctStr, 64)
		if err != nil || pct <= 0 || pct > 100 {
			return 0, fmt.Errorf("invalid --max-cpu %q (expected 1%%..100%% or positive core count)", spec)
		}
		n := int(math.Floor(float64(numCPU) * pct / 100.0))
		if n < 1 {
			n = 1
		}
		return n, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid --max-cpu %q (expected 1%%..100%% or positive core count)", spec)
	}
	if n > numCPU {
		n = numCPU
	}
	return n, nil
}

// applyCPULimit parses spec and applies runtime.GOMAXPROCS when > 0.
func applyCPULimit(spec string) (int, error) {
	n, err := parseCPULimit(spec, runtime.NumCPU())
	if err != nil {
		return 0, err
	}
	if n > 0 {
		runtime.GOMAXPROCS(n)
		fmt.Fprintf(os.Stderr, "  cpu:     capped to %d/%d cores\n", n, runtime.NumCPU())
	}
	return n, nil
}
