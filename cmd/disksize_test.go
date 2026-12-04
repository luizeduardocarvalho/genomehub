package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A sparse file (like Badger's preallocated value log) must count by the
// blocks it occupies, not its apparent size.
func TestDirSizeBytesCountsAllocatedBlocks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("apparent sizes on Windows")
	}
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "000001.vlog"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(2 << 30); err != nil { // 2 GiB apparent, 64 KiB written
		t.Fatal(err)
	}
	f.Close()
	if got := dirSizeBytes(dir); got < 64<<10 || got > 16<<20 {
		t.Fatalf("dirSizeBytes = %d, want about 64 KiB (the written part), not the 2 GiB apparent size", got)
	}
}
