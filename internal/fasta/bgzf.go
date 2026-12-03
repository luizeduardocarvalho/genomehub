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
	// bgzfMaxUncompressed is the maximum uncompressed payload per BGZF block.
	// Using 65280 bytes guarantees the compressed block (even incompressible
	// stored deflate + 26-byte BGZF header/trailer) fits within the 65536-byte
	// BSIZE limit of SAMv1 §4.1.
	bgzfMaxUncompressed = 65280
	bgzfMaxBlockSize    = 65536
)

// bgzfEOFBlock is the standard 28-byte empty BGZF block marking stream end.
var bgzfEOFBlock = [28]byte{
	0x1f, 0x8b, 0x08, 0x04, 0x00, 0x00, 0x00, 0x00,
	0x00, 0xff, 0x06, 0x00, 0x42, 0x43, 0x02, 0x00,
	0x1b, 0x00, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00,
}

// GZIEntry is one (compressed_offset, uncompressed_offset) block boundary in a
// SAMtools / htslib .gzi index.
type GZIEntry struct {
	CompressedOffset   uint64
	UncompressedOffset uint64
}

// BGZFWriter streams uncompressed data into RFC 1952 / SAMtools-compatible BGZF
// blocks (each carrying the 'BC' extra subfield and BSIZE) and tracks block
// boundaries for writing a .gzi index in a single pass.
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

// NewBGZFWriter returns a BGZFWriter targeting dst.
func NewBGZFWriter(dst io.Writer) *BGZFWriter {
	return &BGZFWriter{
		dst: dst,
		buf: make([]byte, 0, bgzfMaxUncompressed),
	}
}

// Write buffers p and emits BGZF blocks whenever the buffer reaches the block
// size limit.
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

// Close flushes any remaining uncompressed bytes and writes the 28-byte BGZF
// EOF marker block. It does not close the underlying writer.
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

// Entries returns the .gzi index entries (block boundaries after the implicit
// first block at offset 0, 0).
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
		// Defensive split if a highly incompressible chunk ever exceeded 65536.
		mid := len(chunk) / 2
		if mid == 0 {
			return fmt.Errorf("bgzf: single byte exceeded block size")
		}
		if err := w.writeChunk(chunk[:mid]); err != nil {
			return err
		}
		return w.writeChunk(chunk[mid:])
	}

	// Record the start offset of every data block after block 0 per htslib .gzi spec.
	if w.blocks > 0 {
		w.entries = append(w.entries, GZIEntry{
			CompressedOffset:   w.compOffset,
			UncompressedOffset: w.uncompOffset,
		})
	}
	w.blocks++

	var hdr [18]byte
	hdr[0] = 0x1f // ID1
	hdr[1] = 0x8b // ID2
	hdr[2] = 0x08 // CM = deflate
	hdr[3] = 0x04 // FLG = FEXTRA
	// MTIME[4..7] = 0, XFL[8] = 0
	hdr[9] = 0xff                                // OS = unknown
	binary.LittleEndian.PutUint16(hdr[10:12], 6) // XLEN = 6
	hdr[12] = 'B'                                // SI1
	hdr[13] = 'C'                                // SI2
	binary.LittleEndian.PutUint16(hdr[14:16], 2) // SLEN = 2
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

// WriteGZI writes a binary little-endian SAMtools .gzi index file.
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

// ReadGZI parses a binary little-endian SAMtools .gzi index file.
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

// WriteBGZFWithFAI writes chromosomes as a BGZF-compressed 60-column FASTA file
// at path and emits both path+".gzi" (BGZF block index) and path+".fai"
// (uncompressed FASTA index) in a single pass for samtools faidx random access.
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
