package vault

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

var sealMagic = [8]byte{'G', 'H', 'S', 'E', 'A', 'L', '0', '1'}

const sealChunkPlainSize = 64 * 1024

// SealHeader is the authenticated metadata header of a write-only vendor
// drop-box archive (.ghseal) created with only the lab's X25519 public key.
type SealHeader struct {
	Version    int        `json:"version"`
	Format     string     `json:"format"` // "fasta" | "fastq" | "blob"
	FileName   string     `json:"file_name,omitempty"`
	Notes      string     `json:"notes,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	WrappedKey WrappedKey `json:"wrapped_key"`
}

// SealFile encrypts srcPath into a self-contained .ghseal archive at dstPath
// using ONLY recipientBoxPubHex (write-only sequencing vendor drop-box, ADR 0005 §6).
// Chunks are 4 KB-padded and authenticated with their chunk index and final flag
// so an attacker cannot reorder, drop, or truncate the stream.
func SealFile(recipientBoxPubHex, srcPath, dstPath, format, notes string) error {
	if format == "" {
		format = FormatBlob
	}
	var pkgKey [32]byte
	if _, err := rand.Read(pkgKey[:]); err != nil {
		return err
	}
	wrapped, err := WrapKey(recipientBoxPubHex, pkgKey[:])
	if err != nil {
		return err
	}

	hdr := SealHeader{
		Version:    1,
		Format:     format,
		FileName:   filepath.Base(srcPath),
		Notes:      notes,
		CreatedAt:  time.Now().UTC().Truncate(time.Second),
		WrappedKey: wrapped,
	}
	hdrBytes, err := json.Marshal(hdr)
	if err != nil {
		return err
	}

	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer out.Close()

	bw := bufio.NewWriterSize(out, 256*1024)
	if _, err := bw.Write(sealMagic[:]); err != nil {
		return err
	}
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(hdrBytes)))
	if _, err := bw.Write(lenBuf[:]); err != nil {
		return err
	}
	if _, err := bw.Write(hdrBytes); err != nil {
		return err
	}

	blk, err := aes.NewCipher(pkgKey[:])
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return err
	}

	buf := make([]byte, sealChunkPlainSize)
	var seq uint64
	for {
		n, rerr := io.ReadFull(in, buf)
		if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			return rerr
		}
		final := rerr == io.EOF || rerr == io.ErrUnexpectedEOF
		if n > 0 || final {
			padded := Pad4K(buf[:n])
			var nonce [12]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return err
			}
			aad := sealChunkAAD(seq, final)
			ct := gcm.Seal(nil, nonce[:], padded, aad)

			var frameLen [4]byte
			binary.LittleEndian.PutUint32(frameLen[:], uint32(1+12+len(ct)))
			if _, err := bw.Write(frameLen[:]); err != nil {
				return err
			}
			finalByte := byte(0)
			if final {
				finalByte = 1
			}
			if err := bw.WriteByte(finalByte); err != nil {
				return err
			}
			if _, err := bw.Write(nonce[:]); err != nil {
				return err
			}
			if _, err := bw.Write(ct); err != nil {
				return err
			}
			seq++
		}
		if final {
			break
		}
	}

	if err := bw.Flush(); err != nil {
		return err
	}
	return out.Close()
}

// OpenSealedReader authenticates the .ghseal header, unwraps the package key,
// and returns a streaming io.ReadCloser that authenticates and unpads chunks
// on-the-fly without writing any plaintext temporary files to disk.
// Callers must read until io.EOF (or error) and Close() the returned reader;
// truncated archives return an error instead of clean io.EOF.
func OpenSealedReader(id *Identity, sealPath string) (SealHeader, io.ReadCloser, error) {
	in, err := os.Open(sealPath)
	if err != nil {
		return SealHeader{}, nil, err
	}

	br := bufio.NewReaderSize(in, 256*1024)
	var magic [8]byte
	if _, err := io.ReadFull(br, magic[:]); err != nil {
		in.Close()
		return SealHeader{}, nil, fmt.Errorf("read seal magic: %w", err)
	}
	if magic != sealMagic {
		in.Close()
		return SealHeader{}, nil, fmt.Errorf("not a valid .ghseal archive")
	}
	var hdrLenBuf [4]byte
	if _, err := io.ReadFull(br, hdrLenBuf[:]); err != nil {
		in.Close()
		return SealHeader{}, nil, fmt.Errorf("read seal header len: %w", err)
	}
	hdrLen := binary.LittleEndian.Uint32(hdrLenBuf[:])
	if hdrLen == 0 || hdrLen > 1<<20 {
		in.Close()
		return SealHeader{}, nil, fmt.Errorf("invalid seal header length %d", hdrLen)
	}
	hdrBytes := make([]byte, hdrLen)
	if _, err := io.ReadFull(br, hdrBytes); err != nil {
		in.Close()
		return SealHeader{}, nil, fmt.Errorf("read seal header: %w", err)
	}
	var hdr SealHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		in.Close()
		return SealHeader{}, nil, fmt.Errorf("parse seal header: %w", err)
	}
	if hdr.Version != 1 {
		in.Close()
		return SealHeader{}, nil, fmt.Errorf("unsupported seal version %d", hdr.Version)
	}
	pkgKey, err := UnwrapKey(id, hdr.WrappedKey)
	if err != nil {
		in.Close()
		return SealHeader{}, nil, fmt.Errorf("unwrap package key: %w", err)
	}
	if len(pkgKey) != 32 {
		in.Close()
		return SealHeader{}, nil, fmt.Errorf("invalid unwrapped package key length %d", len(pkgKey))
	}

	blk, err := aes.NewCipher(pkgKey)
	if err != nil {
		in.Close()
		return SealHeader{}, nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		in.Close()
		return SealHeader{}, nil, err
	}

	return hdr, &sealedStreamReader{
		f:   in,
		br:  br,
		gcm: gcm,
	}, nil
}

type sealedStreamReader struct {
	f        *os.File
	br       *bufio.Reader
	gcm      cipher.AEAD
	seq      uint64
	sawFinal bool
	eof      bool
	buf      []byte
}

func (r *sealedStreamReader) Read(p []byte) (int, error) {
	for len(r.buf) == 0 {
		if r.eof {
			return 0, io.EOF
		}
		var frameLenBuf [4]byte
		_, err := io.ReadFull(r.br, frameLenBuf[:])
		if err == io.EOF {
			if !r.sawFinal {
				return 0, fmt.Errorf("truncated .ghseal archive (missing authenticated final chunk)")
			}
			r.eof = true
			return 0, io.EOF
		}
		if err != nil {
			return 0, fmt.Errorf("read chunk %d length: %w", r.seq, err)
		}
		if r.sawFinal {
			return 0, fmt.Errorf("unexpected trailing data after final chunk")
		}
		frameLen := binary.LittleEndian.Uint32(frameLenBuf[:])
		if frameLen < 1+12+16 || frameLen > 16<<20 {
			return 0, fmt.Errorf("invalid chunk %d frame length %d", r.seq, frameLen)
		}
		frame := make([]byte, frameLen)
		if _, err := io.ReadFull(r.br, frame); err != nil {
			return 0, fmt.Errorf("read chunk %d frame: %w", r.seq, err)
		}
		final := frame[0] == 1
		if frame[0] != 0 && frame[0] != 1 {
			return 0, fmt.Errorf("invalid final flag in chunk %d", r.seq)
		}
		nonce := frame[1:13]
		ct := frame[13:]

		padded, err := r.gcm.Open(nil, nonce, ct, sealChunkAAD(r.seq, final))
		if err != nil {
			return 0, fmt.Errorf("decrypt chunk %d: authentication failed", r.seq)
		}
		plain, err := Unpad4K(padded)
		if err != nil {
			return 0, fmt.Errorf("unpad chunk %d: %w", r.seq, err)
		}
		r.seq++
		if final {
			r.sawFinal = true
		}
		r.buf = plain
	}

	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

func (r *sealedStreamReader) Close() error {
	return r.f.Close()
}

// OpenSealedFile decrypts and authenticates a .ghseal vendor package using id's
// private X25519 key and writes the recovered plaintext to dstPath (mode 0600).
func OpenSealedFile(id *Identity, sealPath, dstPath string) (SealHeader, error) {
	hdr, rc, err := OpenSealedReader(id, sealPath)
	if err != nil {
		return SealHeader{}, err
	}
	defer rc.Close()

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return SealHeader{}, err
	}
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return SealHeader{}, err
	}
	cleanup := true
	defer func() {
		out.Close()
		if cleanup {
			_ = os.Remove(dstPath)
		}
	}()

	bw := bufio.NewWriterSize(out, 256*1024)
	if _, err := io.Copy(bw, rc); err != nil {
		return SealHeader{}, err
	}
	if err := bw.Flush(); err != nil {
		return SealHeader{}, err
	}
	if err := out.Close(); err != nil {
		return SealHeader{}, err
	}
	cleanup = false
	return hdr, nil
}

func sealChunkAAD(seq uint64, final bool) []byte {
	var aad [24]byte
	copy(aad[0:15], "gh-seal-v1-chk:")
	binary.LittleEndian.PutUint64(aad[15:23], seq)
	if final {
		aad[23] = 1
	}
	return aad[:]
}
