//go:build !unix

package cmd

import "io/fs"

func allocatedBytes(fi fs.FileInfo) int64 { return fi.Size() }
