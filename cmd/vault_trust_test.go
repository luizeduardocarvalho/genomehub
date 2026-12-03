package cmd

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
)

func TestVaultPullBlocksRosterRollback(t *testing.T) {
	srvRoot := t.TempDir()
	origStore := storeDir
	storeDir = filepath.Join(srvRoot, "segments")
	defer func() { storeDir = origStore }()

	origID, origAK := vaultIdentityPath, vaultPullAdminKey
	defer func() {
		vaultIdentityPath = origID
		vaultPullAdminKey = origAK
	}()

	adminKey := filepath.Join(srvRoot, "admin.key")
	adminPub := filepath.Join(srvRoot, "admin.pub")
	memberKey := filepath.Join(srvRoot, "member.key")
	memberPub := filepath.Join(srvRoot, "member.pub")
	revokedKey := filepath.Join(srvRoot, "revoked.key")
	revokedPub := filepath.Join(srvRoot, "revoked.pub")
	for _, tc := range []struct{ name, out string }{
		{"PI", adminKey},
		{"Member", memberKey},
		{"Revoked", revokedKey},
	} {
		vaultKeygenName = tc.name
		vaultKeygenOut = tc.out
		if err := runVaultKeygen(nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	vaultIdentityPath = adminKey
	vaultInitLab = "TrustLab"
	vaultInitMode = vault.ModePrivate
	if err := runVaultInit(nil, []string{"pin-vault"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ pub, role string }{
		{memberPub, vault.RoleMember},
		{revokedPub, vault.RoleReviewer},
	} {
		vaultMemberVault = "pin-vault"
		vaultMemberPubFile = tc.pub
		vaultMemberRole = tc.role
		if err := runVaultAddMember(nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	fq := filepath.Join(srvRoot, "run1.fastq")
	if err := os.WriteFile(fq, []byte("@r1\nACGTACGT\n+\nIIIIIIII\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	vaultImportVault = "pin-vault"
	vaultImportInput = fq
	vaultImportFormat = "fastq"
	vaultImportAssembly = "Run1"
	if err := runVaultImport(nil, nil); err != nil {
		t.Fatal(err)
	}

	// Snapshot epoch-1 vault.json before rotation.
	vDir, err := vaultDir("pin-vault")
	if err != nil {
		t.Fatal(err)
	}
	rosterPath := filepath.Join(vDir, "vault.json")
	epoch1RosterBytes, err := os.ReadFile(rosterPath)
	if err != nil {
		t.Fatal(err)
	}

	// Rotate to epoch 2 by removing reviewer.
	vaultMemberVault = "pin-vault"
	vaultMemberSignPub = ""
	vaultMemberPubFile = revokedPub
	if err := runVaultRemoveMember(nil, nil); err != nil {
		t.Fatal(err)
	}

	// Serve vault on HTTP.
	vs, err := store.Open(filepath.Join(vDir, "segments"))
	if err != nil {
		t.Fatal(err)
	}
	defer vs.Close()
	vsrv, err := vault.NewServer(vDir, vs)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(vsrv.Handler())
	defer srv.Close()

	// Client pulls at epoch 2 with explicit --admin-key pointing to admin.pub.
	clientDir := t.TempDir()
	storeDir = filepath.Join(clientDir, "segments")
	vaultIdentityPath = memberKey
	origOut := fastaStdout
	defer func() { fastaStdout = origOut }()

	var buf bytes.Buffer
	fastaStdout = &buf
	vaultPullServer = srv.URL
	vaultPullAssembly = "Run1"
	vaultPullOutput = "-"
	vaultPullCacheMax = ""
	vaultPullAdminKey = adminPub
	if err := runVaultPull(nil, nil); err != nil {
		t.Fatalf("epoch-2 pull with valid --admin-key failed: %v", err)
	}

	// Now simulate compromised server rolling back vault.json to epoch 1!
	if err := os.WriteFile(rosterPath, epoch1RosterBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	vaultPullAdminKey = ""
	err = runVaultPull(nil, nil)
	if err == nil || !strings.Contains(err.Error(), "rollback") {
		t.Fatalf("expected rollback rejection after server reverted to epoch 1, got %v", err)
	}
}
