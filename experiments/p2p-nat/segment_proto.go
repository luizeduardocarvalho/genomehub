package p2pnat

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/zeebo/blake3"
)

const ProtocolID = "/genomehub/segments/1.0.0"

func HashBytes(data []byte) string {
	sum := blake3.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func WriteSegmentRequest(w io.Writer, hash string) error {
	_, err := io.WriteString(w, strings.TrimPrefix(hash, "blake3:")+"\n")
	return err
}

func ServeSegmentStream(rw io.ReadWriter, store map[string][]byte) error {
	br := bufio.NewReaderSize(rw, 256)
	line, err := br.ReadString('\n')
	if err != nil {
		return err
	}
	hash := strings.TrimSpace(line)
	data, ok := store[hash]
	var hdr [5]byte
	if !ok {
		hdr[0] = 1
		_, err = rw.Write(hdr[:])
		return err
	}
	hdr[0] = 0
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(data)))
	if _, err := rw.Write(hdr[:]); err != nil {
		return err
	}
	_, err = rw.Write(data)
	return err
}

func ReadSegmentResponse(r io.Reader, wantHash string) ([]byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	if hdr[0] != 0 {
		return nil, fmt.Errorf("segment %s not found (status %d)", wantHash, hdr[0])
	}
	n := binary.BigEndian.Uint32(hdr[1:5])
	if n > 64<<20 {
		return nil, fmt.Errorf("segment %s too large (%d bytes)", wantHash, n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	want := strings.TrimPrefix(wantHash, "blake3:")
	if got := HashBytes(buf); got != want {
		return nil, fmt.Errorf("BLAKE3 mismatch for %s: got %s", want, got)
	}
	return buf, nil
}
