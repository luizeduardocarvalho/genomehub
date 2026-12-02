package cmd

import (
	"runtime"
	"testing"
)

func TestParseBandwidth(t *testing.T) {
	cases := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"", 0, false},
		{"0", 0, false},
		{"10MB/s", 10_000_000, false},
		{"500KB/s", 500_000, false},
		{"2MiB/s", 2 * 1024 * 1024, false},
		{"10MB", 10_000_000, false},
		{"not-a-rate", 0, true},
	}
	for _, tc := range cases {
		got, err := parseBandwidth(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("parseBandwidth(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("parseBandwidth(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestParseAndApplyCPULimit(t *testing.T) {
	cases := []struct {
		spec    string
		numCPU  int
		want    int
		wantErr bool
	}{
		{"", 8, 0, false},
		{"0", 8, 0, false},
		{"50%", 8, 4, false},
		{"10%", 4, 1, false}, // floors to at least 1
		{"100%", 8, 8, false},
		{"2", 8, 2, false},
		{"16", 8, 8, false}, // clamped to host numCPU
		{"0%", 8, 0, true},
		{"150%", 8, 0, true},
		{"-2", 8, 0, true},
		{"abc", 8, 0, true},
	}
	for _, tc := range cases {
		got, err := parseCPULimit(tc.spec, tc.numCPU)
		if (err != nil) != tc.wantErr {
			t.Errorf("parseCPULimit(%q, %d) err=%v, wantErr=%v", tc.spec, tc.numCPU, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("parseCPULimit(%q, %d) = %d, want %d", tc.spec, tc.numCPU, got, tc.want)
		}
	}

	prev := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(prev) })
	n, err := applyCPULimit("1")
	if err != nil || n != 1 || runtime.GOMAXPROCS(0) != 1 {
		t.Fatalf("applyCPULimit(1) = %d, err=%v, GOMAXPROCS=%d", n, err, runtime.GOMAXPROCS(0))
	}
}
