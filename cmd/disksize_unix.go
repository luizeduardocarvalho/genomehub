//go:build unix

package cmd

import (
	"io/fs"
	"syscall"
)

// allocatedBytes is the space a file actually occupies on disk, like du. The
// segment store's value log is a large sparse, preallocated file, so its
// apparent size (2 GB) says nothing about how much disk the store uses.
func allocatedBytes(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks) * 512 // st_blocks is in 512-byte units on every unix
	}
	return fi.Size()
}
