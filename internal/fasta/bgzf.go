package fasta

import (
	"bufio"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"strings"
)

const (
	bgzfMaxUncompressed = 65280
	bgzfMaxBlockSize    = 65536
)

var bgzfEOFBlock = [28]byte{
	0x1f, 0x8b, 0x08, 0x04, 0x00, 0x00, 0x00, 0x00,
	0x00, 0xff, 0x06, 0x00, 0x42, 0x43, 0x02, 0x00,
	0x1b, 0x00, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00,
}

type GZIEntry struct {
	CompressedOffset   uint64
	UncompressedOffset uint64
}

type BGZFWriter struct {
	dst     io.Writer
	buf     []byte
	compBuf bytes.Buffer
	flw     *flate.Writer

	compOffset   uint64
	uncompOffset uint64
	blocks       int
	entries      []GZIEntry
	closed       bool
}

func NewBGZFWriter(dst io.Writer) *BGZFWriter {
	return &BGZFWriter{
		dst: dst,
		buf: make([]byte, 0, bgzfMaxUncompressed),
	}
}

func (w *BGZFWriter) Write(p []byte) (int, error) {
	if w.closed {
		return 0, fmt.Errorf("bgzf: write after close")
	}
	written := 0
	for len(p) > 0 {
		space := bgzfMaxUncompressed - len(w.buf)
		n := min(len(p), space)
		w.buf = append(w.buf, p[:n]...)
		p = p[n:]
		written += n
		if len(w.buf) == bgzfMaxUncompressed {
			if err := w.flushBlock(); err != nil {
				return written, err
			}
		}
	}
	return written, nil
}

func (w *BGZFWriter) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	if len(w.buf) > 0 {
		if err := w.flushBlock(); err != nil {
			return err
		}
	}
	if _, err := w.dst.Write(bgzfEOFBlock[:]); err != nil {
		return err
	}
	w.compOffset += uint64(len(bgzfEOFBlock))
	return nil
}

func (w *BGZFWriter) Entries() []GZIEntry {
	out := make([]GZIEntry, len(w.entries))
	copy(out, w.entries)
	return out
}

func (w *BGZFWriter) flushBlock() error {
	if len(w.buf) == 0 {
		return nil
	}
	if err := w.writeChunk(w.buf); err != nil {
		return err
	}
	w.buf = w.buf[:0]
	return nil
}

func (w *BGZFWriter) writeChunk(chunk []byte) error {
	w.compBuf.Reset()
	if w.flw == nil {
		var err error
		w.flw, err = flate.NewWriter(&w.compBuf, flate.DefaultCompression)
		if err != nil {
			return fmt.Errorf("bgzf deflate init: %w", err)
		}
	} else {
		w.flw.Reset(&w.compBuf)
	}
	if _, err := w.flw.Write(chunk); err != nil {
		return fmt.Errorf("bgzf deflate write: %w", err)
	}
	if err := w.flw.Close(); err != nil {
		return fmt.Errorf("bgzf deflate close: %w", err)
	}

	cdata := w.compBuf.Bytes()
	totalSize := 18 + len(cdata) + 8
	if totalSize > bgzfMaxBlockSize {
		mid := len(chunk) / 2
		if mid == 0 {
			return fmt.Errorf("bgzf: single byte exceeded block size")
		}
		if err := w.writeChunk(chunk[:mid]); err != nil {
			return err
		}
		return w.writeChunk(chunk[mid:])
	}

	if w.blocks > 0 {
		w.entries = append(w.entries, GZIEntry{
			CompressedOffset:   w.compOffset,
			UncompressedOffset: w.uncompOffset,
		})
	}
	w.blocks++

	var hdr [18]byte
	hdr[0] = 0x1f
	hdr[1] = 0x8b
	hdr[2] = 0x08
	hdr[3] = 0x04
	hdr[9] = 0xff
	binary.LittleEndian.PutUint16(hdr[10:12], 6)
	hdr[12] = 'B'
	hdr[13] = 'C'
	binary.LittleEndian.PutUint16(hdr[14:16], 2)
	binary.LittleEndian.PutUint16(hdr[16:18], uint16(totalSize-1))

	var trl [8]byte
	binary.LittleEndian.PutUint32(trl[0:4], crc32.ChecksumIEEE(chunk))
	binary.LittleEndian.PutUint32(trl[4:8], uint32(len(chunk)))

	if _, err := w.dst.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := w.dst.Write(cdata); err != nil {
		return err
	}
	if _, err := w.dst.Write(trl[:]); err != nil {
		return err
	}

	w.compOffset += uint64(totalSize)
	w.uncompOffset += uint64(len(chunk))
	return nil
}

func WriteGZI(path string, entries []GZIEntry) error {
	buf := make([]byte, 8+len(entries)*16)
	binary.LittleEndian.PutUint64(buf[0:8], uint64(len(entries)))
	off := 8
	for _, e := range entries {
		binary.LittleEndian.PutUint64(buf[off:off+8], e.CompressedOffset)
		binary.LittleEndian.PutUint64(buf[off+8:off+16], e.UncompressedOffset)
		off += 16
	}
	return os.WriteFile(path, buf, 0o644)
}

func ReadGZI(path string) ([]GZIEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 8 {
		return nil, fmt.Errorf("gzi file %q too short (%d bytes)", path, len(data))
	}
	n := binary.LittleEndian.Uint64(data[0:8])
	want := 8 + n*16
	if uint64(len(data)) != want {
		return nil, fmt.Errorf("gzi file %q size mismatch: got %d bytes, want %d for %d entries", path, len(data), want, n)
	}
	entries := make([]GZIEntry, n)
	off := 8
	for i := range entries {
		entries[i] = GZIEntry{
			CompressedOffset:   binary.LittleEndian.Uint64(data[off : off+8]),
			UncompressedOffset: binary.LittleEndian.Uint64(data[off+8 : off+16]),
		}
		off += 16
	}
	return entries, nil
}

func isBGZFPath(path string) bool {
	return strings.HasSuffix(strings.ToLower(path), ".bgz")
}

func WriteBGZFWithFAI(path string, chroms []Chromosome) (faiPath, gziPath string, retErr error) {
	f, err := os.Create(path)
	if err != nil {
		return "", "", err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
	}()

	fileBuf := bufio.NewWriterSize(f, 4*1024*1024)
	bgz := NewBGZFWriter(fileBuf)
	w := bufio.NewWriterSize(bgz, 256*1024)

	entries, err := writeFASTAWithOffsets(w, chroms)
	if err != nil {
		return "", "", err
	}
	if err := w.Flush(); err != nil {
		return "", "", err
	}
	if err := bgz.Close(); err != nil {
		return "", "", err
	}
	if err := fileBuf.Flush(); err != nil {
		return "", "", err
	}

	gziPath = path + ".gzi"
	if err := WriteGZI(gziPath, bgz.Entries()); err != nil {
		return "", "", fmt.Errorf("write gzi index: %w", err)
	}
	faiPath = path + ".fai"
	if err := writeFAIFile(faiPath, entries); err != nil {
		return "", "", fmt.Errorf("write fai index: %w", err)
	}
	return faiPath, gziPath, nil
}
