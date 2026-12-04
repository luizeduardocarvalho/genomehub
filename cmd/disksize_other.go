//go:build !unix

package cmd

import "io/fs"

// allocatedBytes falls back to the apparent size where block counts are not
// exposed through os.FileInfo (Windows).
func allocatedBytes(fi fs.FileInfo) int64 { return fi.Size() }
