package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/zeebo/blake3"
)

const (
	PadBlockSize = 4096

	BlobVersion byte = 0x01

	segDomain      = "genomehub-vault-seg-v1"
	manifestDomain = "genomehub-vault-manifest-v1"
)

func Pad4K(plaintext []byte) []byte {
	rawLen := 4 + len(plaintext)
	paddedLen := ((rawLen + PadBlockSize - 1) / PadBlockSize) * PadBlockSize
	if paddedLen == 0 {
		paddedLen = PadBlockSize
	}
	out := make([]byte, paddedLen)
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(plaintext)))
	copy(out[4:], plaintext)
	return out
}

func Unpad4K(padded []byte) ([]byte, error) {
	if len(padded) < 4 || len(padded)%PadBlockSize != 0 {
		return nil, fmt.Errorf("invalid padded segment length %d", len(padded))
	}
	origLen := int(binary.LittleEndian.Uint32(padded[0:4]))
	if origLen < 0 || 4+origLen > len(padded) {
		return nil, fmt.Errorf("invalid embedded segment length %d in %d-byte block", origLen, len(padded))
	}
	for i := 4 + origLen; i < len(padded); i++ {
		if padded[i] != 0 {
			return nil, fmt.Errorf("non-zero padding byte at offset %d", i)
		}
	}
	out := make([]byte, origLen)
	copy(out, padded[4:4+origLen])
	return out, nil
}

func SealSegment(vaultKey [32]byte, plaintext []byte) (blob []byte, cipherHash string, segKey [32]byte, err error) {
	padded := Pad4K(plaintext)

	kh, err := blake3.NewKeyed(vaultKey[:])
	if err != nil {
		return nil, "", segKey, err
	}
	_, _ = kh.Write([]byte(segDomain + "\x00"))
	_, _ = kh.Write(padded)

	var material [44]byte
	kh.Digest().Read(material[:])
	copy(segKey[:], material[0:32])
	nonce := material[32:44]

	blk, err := aes.NewCipher(segKey[:])
	if err != nil {
		return nil, "", segKey, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, "", segKey, err
	}

	ct := gcm.Seal(nil, nonce, padded, []byte(segDomain))
	blob = make([]byte, 1+12+len(ct))
	blob[0] = BlobVersion
	copy(blob[1:13], nonce)
	copy(blob[13:], ct)

	sum := blake3.Sum256(blob)
	return blob, hex.EncodeToString(sum[:]), segKey, nil
}

func OpenSegment(blob []byte, segKey [32]byte) ([]byte, error) {
	if len(blob) < 1+12+16 {
		return nil, fmt.Errorf("encrypted segment blob too short (%d bytes)", len(blob))
	}
	if blob[0] != BlobVersion {
		return nil, fmt.Errorf("unsupported encrypted segment version 0x%02x", blob[0])
	}
	nonce := blob[1:13]
	ct := blob[13:]

	blk, err := aes.NewCipher(segKey[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	padded, err := gcm.Open(nil, nonce, ct, []byte(segDomain))
	if err != nil {
		return nil, fmt.Errorf("decrypt segment: authentication failed")
	}
	return Unpad4K(padded)
}

func OpaqueManifestID(vaultKey [32]byte, assembly string) string {
	kh, _ := blake3.NewKeyed(vaultKey[:])
	_, _ = kh.Write([]byte("genomehub-vault-manifest-id-v1\x00"))
	_, _ = kh.Write([]byte(assembly))
	var out [16]byte
	kh.Digest().Read(out[:])
	return hex.EncodeToString(out[:])
}

func SealManifest(vaultKey [32]byte, m *VaultManifest) ([]byte, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(vaultKey[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce[:], raw, []byte(manifestDomain))
	blob := make([]byte, 1+12+len(ct))
	blob[0] = BlobVersion
	copy(blob[1:13], nonce[:])
	copy(blob[13:], ct)
	return blob, nil
}

func OpenManifest(vaultKey [32]byte, blob []byte) (*VaultManifest, error) {
	if len(blob) < 1+12+16 {
		return nil, fmt.Errorf("encrypted manifest too short (%d bytes)", len(blob))
	}
	if blob[0] != BlobVersion {
		return nil, fmt.Errorf("unsupported encrypted manifest version 0x%02x", blob[0])
	}
	blk, err := aes.NewCipher(vaultKey[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	raw, err := gcm.Open(nil, blob[1:13], blob[13:], []byte(manifestDomain))
	if err != nil {
		return nil, fmt.Errorf("decrypt manifest: authentication failed")
	}
	var m VaultManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse decrypted manifest: %w", err)
	}
	return &m, nil
}
