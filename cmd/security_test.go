package cmd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBearerTransportScopedToAllowedOrigins(t *testing.T) {
	var allowedAuth, otherAuth string
	allowedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowedAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer allowedSrv.Close()

	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer otherSrv.Close()

	bt := &bearerTransport{rt: http.DefaultTransport, token: "super-secret-token"}
	bt.allow(allowedSrv.URL)
	client := &http.Client{Transport: bt}

	resp1, err := client.Get(allowedSrv.URL + "/actions/download")
	if err != nil {
		t.Fatal(err)
	}
	resp1.Body.Close()

	resp2, err := client.Get(otherSrv.URL + "/nodes")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()

	if allowedAuth != "Bearer super-secret-token" {
		t.Fatalf("allowed origin got auth=%q, want Bearer token", allowedAuth)
	}
	if otherAuth != "" {
		t.Fatalf("third-party origin leaked auth header: %q", otherAuth)
	}
}

func TestUpdateChecksumAndExtractRegularFileOnly(t *testing.T) {
	// Build a tar.gz containing a directory named "genomehub/" followed by a real file.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "genomehub/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	payload := []byte("#!/bin/sh\necho ok\n")
	if err := tw.WriteHeader(&tar.Header{Name: "bin/genomehub", Typeflag: tar.TypeReg, Size: int64(len(payload)), Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	tw.Close()
	gz.Close()

	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	sumHex := hex.EncodeToString(sum[:])

	checksums := []byte("0000000000000000000000000000000000000000000000000000000000000000  other.tar.gz\n" +
		sumHex + "  genomehub_0.1.6_linux_amd64.tar.gz\n")

	want, err := lookupChecksum(checksums, "genomehub_0.1.6_linux_amd64.tar.gz")
	if err != nil || want != sumHex {
		t.Fatalf("lookupChecksum = (%q, %v), want %q", want, err, sumHex)
	}
	if err := verifySHA256(archive, want); err != nil {
		t.Fatalf("verifySHA256 failed on valid archive: %v", err)
	}
	tampered := append([]byte(nil), archive...)
	tampered[0] ^= 0xff
	if err := verifySHA256(tampered, want); err == nil {
		t.Fatal("verifySHA256 accepted tampered archive")
	}

	got, err := extractBinary(archive, "tar.gz", "linux")
	if err != nil {
		t.Fatalf("extractBinary: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("extractBinary returned %q, want %q (must skip directory entry)", got, payload)
	}
}

func TestWriteMirrorRejectsPathTraversal(t *testing.T) {
	dir := t.TempDir()
	for _, bad := range []string{"../escape", "genomes/../../escape/manifest", "/etc/passwd"} {
		if err := writeMirror(dir, bad, []byte("x")); err == nil {
			t.Fatalf("writeMirror accepted traversal key %q", bad)
		}
	}
	if err := writeMirror(dir, "genomes/TAIR10/manifest", []byte("{}")); err != nil {
		t.Fatalf("writeMirror rejected valid key: %v", err)
	}
}
