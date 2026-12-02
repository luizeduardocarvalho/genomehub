package sign

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolvePublicKeysAndVerifyAny(t *testing.T) {
	s1, err := Generate()
	if err != nil {
		t.Fatalf("Generate s1: %v", err)
	}
	s2, err := Generate()
	if err != nil {
		t.Fatalf("Generate s2: %v", err)
	}
	s3, err := Generate()
	if err != nil {
		t.Fatalf("Generate s3: %v", err)
	}

	// 1. Comma-separated hex keys (with duplicate deduplication).
	keys, err := ResolvePublicKeys(s1.PublicHex() + ", " + s2.PublicHex() + ", " + s1.PublicHex())
	if err != nil {
		t.Fatalf("ResolvePublicKeys comma: %v", err)
	}
	if len(keys) != 2 || keys[0] != s1.PublicHex() || keys[1] != s2.PublicHex() {
		t.Fatalf("keys = %v, want [%s, %s]", keys, s1.PublicHex(), s2.PublicHex())
	}

	// 2. Multi-line trust bundle file with comments and optional labels.
	bundlePath := filepath.Join(t.TempDir(), "trusted.keys")
	bundle := "# GenomeHub trusted publishers\n\n" +
		s1.PublicHex() + "  # Primary origin 2026\n" +
		s2.PublicHex() + " partner-lab-label\n"
	if err := os.WriteFile(bundlePath, []byte(bundle), 0o644); err != nil {
		t.Fatalf("write bundle: %v", err)
	}
	fromFile, err := ResolvePublicKeys(bundlePath)
	if err != nil || len(fromFile) != 2 {
		t.Fatalf("ResolvePublicKeys(file) = %v, %v", fromFile, err)
	}

	// 3. VerifyAny matches either trusted signer and rejects untrusted s3.
	msg := []byte("manifest-bytes")
	matched, ok, err := VerifyAny(fromFile, msg, s2.Sign(msg))
	if err != nil || !ok || matched != s2.PublicHex() {
		t.Fatalf("VerifyAny(s2) = (%q, %v, %v), want (%s, true, nil)", matched, ok, err, s2.PublicHex())
	}
	if _, ok, err := VerifyAny(fromFile, msg, s3.Sign(msg)); err != nil || ok {
		t.Fatalf("VerifyAny(untrusted s3) = (%v, %v), want (false, nil)", ok, err)
	}

	// 4. Error cases: empty, invalid hex, wrong length, empty file.
	if _, err := ResolvePublicKeys(""); err == nil {
		t.Fatal("expected error for empty spec")
	}
	if _, err := ResolvePublicKeys("not-hex"); err == nil {
		t.Fatal("expected error for invalid hex")
	}
	if _, err := ResolvePublicKeys("deadbeef"); err == nil {
		t.Fatal("expected error for short key")
	}
	emptyFile := filepath.Join(t.TempDir(), "empty.keys")
	_ = os.WriteFile(emptyFile, []byte("# comments only\n"), 0o644)
	if _, err := ResolvePublicKeys(emptyFile); err == nil {
		t.Fatal("expected error for comment-only trust file")
	}
}
