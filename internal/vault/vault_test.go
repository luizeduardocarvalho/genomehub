package vault

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIdentityPersistenceAndKeyWrap(t *testing.T) {
	dir := t.TempDir()
	alice, err := GenerateIdentity("Alice")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := GenerateIdentity("Bob")
	if err != nil {
		t.Fatal(err)
	}

	privPath := filepath.Join(dir, "alice.key")
	pubPath := filepath.Join(dir, "alice.pub")
	if err := SaveIdentity(privPath, pubPath, alice); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(privPath)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode = %o, want 0600", fi.Mode().Perm())
	}

	loaded, err := LoadIdentity(privPath)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := LoadPublicIdentity(pubPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Public() != pub {
		t.Fatalf("public mismatch: %+v vs %+v", loaded.Public(), pub)
	}

	secret := []byte("super-secret-32-byte-vault-key!!")
	wrapped, err := WrapKey(pub.BoxPub, secret)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnwrapKey(loaded, wrapped)
	if err != nil {
		t.Fatalf("UnwrapKey(alice) failed: %v", err)
	}
	if !bytes.Equal(got, secret) {
		t.Fatalf("unwrapped secret mismatch")
	}
	if _, err := UnwrapKey(bob, wrapped); err == nil {
		t.Fatalf("expected UnwrapKey(bob) to fail")
	}
}

func TestPassphraseEncryptedIdentityAtRest(t *testing.T) {
	dir := t.TempDir()
	alice, err := GenerateIdentity("Alice")
	if err != nil {
		t.Fatal(err)
	}
	privPath := filepath.Join(dir, "alice-enc.key")
	pubPath := filepath.Join(dir, "alice-enc.pub")
	pass := "antarctic-moss-strong-passphrase!"

	if err := SaveIdentityWithPassphrase(privPath, pubPath, alice, pass); err != nil {
		t.Fatal(err)
	}

	// Verify raw private key hex does NOT appear anywhere in the on-disk JSON.
	raw, err := os.ReadFile(privPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), hex.EncodeToString(alice.SignPriv)) ||
		strings.Contains(string(raw), hex.EncodeToString(alice.BoxPriv.Bytes())) {
		t.Fatalf("encrypted identity leaked plaintext key bytes on disk")
	}

	// Loading without passphrase returns ErrPassphraseRequired.
	if _, err := LoadIdentity(privPath); !errors.Is(err, ErrPassphraseRequired) {
		t.Fatalf("LoadIdentity without passphrase = %v, want ErrPassphraseRequired", err)
	}

	// Wrong passphrase fails authentication.
	if _, err := LoadIdentityWithPassphrase(privPath, "wrong-pass"); err == nil {
		t.Fatalf("expected error on wrong passphrase")
	}

	// Correct passphrase restores exact Ed25519 + X25519 keys.
	loaded, err := LoadIdentityWithPassphrase(privPath, pass)
	if err != nil {
		t.Fatalf("LoadIdentityWithPassphrase failed: %v", err)
	}
	if loaded.Public() != alice.Public() {
		t.Fatalf("public key mismatch after decrypt")
	}
}

func TestSegmentKeyedConvergentEncryptionAndPadding(t *testing.T) {
	var k1, k2 [32]byte
	for i := range k1 {
		k1[i] = byte(i + 1)
		k2[i] = byte(i + 100)
	}

	plain := []byte("ACGTACGTACGTACGTACGTACGTACGTACGT")
	blob1, hash1, segKey1, err := SealSegment(k1, plain)
	if err != nil {
		t.Fatal(err)
	}
	// 1-byte version + 12-byte nonce + 4096-byte padded plaintext + 16-byte GCM tag = 4125 bytes.
	if len(blob1) != 1+12+PadBlockSize+16 {
		t.Fatalf("blob1 len = %d, want %d (4KB padded)", len(blob1), 1+12+PadBlockSize+16)
	}

	// Intra-vault deduplication: identical plaintext + same vaultKey -> identical ciphertext & hash.
	blob1b, hash1b, segKey1b, err := SealSegment(k1, plain)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 != hash1b || !bytes.Equal(blob1, blob1b) || segKey1 != segKey1b {
		t.Fatalf("expected deterministic intra-vault deduplication")
	}

	// Cross-vault unlinkability: identical plaintext + different vaultKey -> different ciphertext & hash.
	blob2, hash2, _, err := SealSegment(k2, plain)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 == hash2 || bytes.Equal(blob1, blob2) {
		t.Fatalf("expected cross-vault ciphertexts to be unlinkable")
	}

	// Decryption round-trip.
	got, err := OpenSegment(blob1, segKey1)
	if err != nil {
		t.Fatalf("OpenSegment failed: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted mismatch: got %q, want %q", got, plain)
	}

	// Tampering any ciphertext byte fails authentication.
	tampered := append([]byte(nil), blob1...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := OpenSegment(tampered, segKey1); err == nil {
		t.Fatalf("expected tampered ciphertext to fail authentication")
	}

	// Non-zero padding byte rejected by Unpad4K.
	badPad := Pad4K(plain)
	badPad[len(badPad)-1] = 0x01
	if _, err := Unpad4K(badPad); err == nil {
		t.Fatalf("expected non-zero padding byte to fail Unpad4K")
	}
}

func TestRosterMembershipRotationAndEmbargo(t *testing.T) {
	admin, _ := GenerateIdentity("PI")
	postdoc, _ := GenerateIdentity("Postdoc")
	reviewer, _ := GenerateIdentity("Reviewer")

	r, key1, err := InitRoster("antarctic-moss-2026", "MossLab", "", admin)
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModePrivate {
		t.Fatalf("default mode = %q, want private", r.Mode)
	}
	if err := r.AddMember(admin, key1, postdoc.Public(), RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := r.AddMember(admin, key1, reviewer.Public(), RoleReviewer); err != nil {
		t.Fatal(err)
	}

	// Persistence round-trip + signature verification.
	rosterPath := filepath.Join(t.TempDir(), "vault.json")
	if err := SaveRoster(rosterPath, r); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadRoster(rosterPath)
	if err != nil {
		t.Fatalf("LoadRoster failed: %v", err)
	}

	kPostdoc, err := loaded.UnwrapVaultKey(postdoc)
	if err != nil || kPostdoc != key1 {
		t.Fatalf("postdoc failed to unwrap vault key: %v", err)
	}
	kReviewer, err := loaded.UnwrapVaultKey(reviewer)
	if err != nil || kReviewer != key1 {
		t.Fatalf("reviewer failed to unwrap vault key: %v", err)
	}

	// Non-admin cannot add members.
	if err := loaded.AddMember(postdoc, key1, reviewer.Public(), RoleAdmin); err == nil {
		t.Fatalf("expected non-admin AddMember to fail")
	}

	// Remove reviewer and rotate key -> epoch increments, reviewer can no longer unwrap.
	key2, err := loaded.RemoveMemberAndRotate(admin, reviewer.Public().SignPub)
	if err != nil {
		t.Fatalf("RemoveMemberAndRotate failed: %v", err)
	}
	if loaded.KeyEpoch != 2 || key2 == key1 {
		t.Fatalf("expected KeyEpoch=2 and new rotated key")
	}
	if _, err := loaded.UnwrapVaultKey(reviewer); err == nil {
		t.Fatalf("removed reviewer should not unwrap rotated key")
	}
	if k2, err := loaded.UnwrapVaultKey(postdoc); err != nil || k2 != key2 {
		t.Fatalf("remaining postdoc should unwrap rotated key: %v", err)
	}

	// Encrypted manifest + embargo guardrail.
	embargo := time.Date(2028, 12, 1, 0, 0, 0, 0, time.UTC)
	vm := &VaultManifest{
		Version:      1,
		VaultID:      loaded.VaultID,
		KeyEpoch:     loaded.KeyEpoch,
		Assembly:     "Sanionia_Antarctica_01",
		Format:       FormatFASTQ,
		EmbargoUntil: &embargo,
	}
	sealedM, err := SealManifest(key2, vm)
	if err != nil {
		t.Fatal(err)
	}
	openedM, err := OpenManifest(key2, sealedM)
	if err != nil {
		t.Fatal(err)
	}
	if openedM.Assembly != vm.Assembly || openedM.Format != FormatFASTQ {
		t.Fatalf("opened manifest mismatch: %+v", openedM)
	}
	if err := openedM.CheckEmbargo(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)); err == nil {
		t.Fatalf("expected embargo error before 2028-12-01")
	}
	if err := openedM.CheckEmbargo(time.Date(2029, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("expected embargo cleared after 2028-12-01, got %v", err)
	}
	if OpaqueManifestID(key1, "X") == OpaqueManifestID(key2, "X") {
		t.Fatalf("expected opaque manifest IDs to differ across keys")
	}
}

func TestVendorDropBoxSealAndOpen(t *testing.T) {
	dir := t.TempDir()
	lab, _ := GenerateIdentity("AntarcticLab")
	outsider, _ := GenerateIdentity("Outsider")

	// Multi-chunk (~150 KB) mock Nanopore FASTQ file.
	srcPath := filepath.Join(dir, "run042.fastq")
	srcData := bytes.Repeat([]byte("@read1\nACGTACGTACGTACGTACGT\n+\nIIIIIIIIIIIIIIIIIIII\n"), 3000)
	if err := os.WriteFile(srcPath, srcData, 0o644); err != nil {
		t.Fatal(err)
	}

	sealPath := filepath.Join(dir, "run042.ghseal")
	if err := SealFile(lab.Public().BoxPub, srcPath, sealPath, FormatFASTQ, "Nanopore run 042"); err != nil {
		t.Fatalf("SealFile failed: %v", err)
	}

	outPath := filepath.Join(dir, "unsealed.fastq")
	hdr, err := OpenSealedFile(lab, sealPath, outPath)
	if err != nil {
		t.Fatalf("OpenSealedFile(lab) failed: %v", err)
	}
	if hdr.Format != FormatFASTQ || hdr.FileName != "run042.fastq" {
		t.Fatalf("unexpected seal header: %+v", hdr)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, srcData) {
		t.Fatalf("unsealed FASTQ mismatch (len %d vs %d)", len(got), len(srcData))
	}

	// Outsider cannot decrypt.
	if _, err := OpenSealedFile(outsider, sealPath, filepath.Join(dir, "nope.fastq")); err == nil {
		t.Fatalf("expected outsider decryption to fail")
	}

	// Truncating the archive fails final-chunk authentication.
	rawSeal, err := os.ReadFile(sealPath)
	if err != nil {
		t.Fatal(err)
	}
	truncPath := filepath.Join(dir, "trunc.ghseal")
	if err := os.WriteFile(truncPath, rawSeal[:len(rawSeal)-100], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenSealedFile(lab, truncPath, filepath.Join(dir, "trunc.out")); err == nil {
		t.Fatalf("expected truncated .ghseal archive to fail")
	}
}

func TestRosterMultiEpochKeyHistory(t *testing.T) {
	admin, _ := GenerateIdentity("PI")
	alice, _ := GenerateIdentity("Alice")
	revoked, _ := GenerateIdentity("Revoked")
	newPostdoc, _ := GenerateIdentity("NewPostdoc")

	r, key1, err := InitRoster("moss-epochs", "MossLab", ModePrivate, admin)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddMember(admin, key1, alice.Public(), RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := r.AddMember(admin, key1, revoked.Public(), RoleReviewer); err != nil {
		t.Fatal(err)
	}

	// Seal an epoch-1 manifest before rotation.
	m1Enc, err := SealManifest(key1, &VaultManifest{Version: 1, VaultID: r.VaultID, KeyEpoch: 1, Assembly: "Epoch1_Moss", Format: FormatFASTA})
	if err != nil {
		t.Fatal(err)
	}

	// Revoke reviewer -> rotates to epoch 2, archiving epoch 1 key for remaining members.
	key2, err := r.RemoveMemberAndRotate(admin, revoked.Public().SignPub)
	if err != nil {
		t.Fatalf("RemoveMemberAndRotate: %v", err)
	}
	if r.KeyEpoch != 2 || key2 == key1 {
		t.Fatalf("expected epoch 2 and fresh key")
	}

	// Seal an epoch-2 manifest.
	m2Enc, err := SealManifest(key2, &VaultManifest{Version: 1, VaultID: r.VaultID, KeyEpoch: 2, Assembly: "Epoch2_Moss", Format: FormatFASTQ})
	if err != nil {
		t.Fatal(err)
	}

	// Add a brand-new postdoc at epoch 2 -> receives epoch 2 + historical epoch 1 key.
	if err := r.AddMember(admin, key2, newPostdoc.Public(), RoleMember); err != nil {
		t.Fatalf("AddMember(newPostdoc): %v", err)
	}

	// Persist and reload roster to verify canonical signing with PriorKeys.
	rosterPath := filepath.Join(t.TempDir(), "vault.json")
	if err := SaveRoster(rosterPath, r); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadRoster(rosterPath)
	if err != nil {
		t.Fatalf("LoadRoster after rotation: %v", err)
	}

	// Removed reviewer has zero access to either epoch.
	if _, err := loaded.UnwrapAllVaultKeys(revoked); err == nil {
		t.Fatalf("revoked member must not unwrap any epoch keys")
	}

	// Both Alice (continuing) and NewPostdoc (joined at epoch 2) can decrypt BOTH epoch 1 and epoch 2 manifests.
	for _, tc := range []struct {
		name string
		id   *Identity
	}{{"alice", alice}, {"newPostdoc", newPostdoc}} {
		keys, err := loaded.UnwrapVaultKeysOrdered(tc.id)
		if err != nil {
			t.Fatalf("%s UnwrapVaultKeysOrdered: %v", tc.name, err)
		}
		if len(keys) != 2 || keys[0] != key2 || keys[1] != key1 {
			t.Fatalf("%s keys mismatch: got %d keys", tc.name, len(keys))
		}
		vm1, _, err := OpenManifestAnyKey(keys, m1Enc)
		if err != nil || vm1.Assembly != "Epoch1_Moss" {
			t.Fatalf("%s failed to open epoch-1 manifest: %v", tc.name, err)
		}
		vm2, _, err := OpenManifestAnyKey(keys, m2Enc)
		if err != nil || vm2.Assembly != "Epoch2_Moss" {
			t.Fatalf("%s failed to open epoch-2 manifest: %v", tc.name, err)
		}
	}
}
