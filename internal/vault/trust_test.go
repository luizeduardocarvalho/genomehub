package vault

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVerifyAndPinRosterAntiRollbackAndAdminPinning(t *testing.T) {
	dir := t.TempDir()
	trustPath := filepath.Join(dir, "trust.json")

	admin, _ := GenerateIdentity("PI")
	alice, _ := GenerateIdentity("Alice")
	bob, _ := GenerateIdentity("Bob")
	rogue, _ := GenerateIdentity("Rogue")

	r1, k1, err := InitRoster("moss-trust", "MossLab", ModePrivate, admin)
	if err != nil {
		t.Fatal(err)
	}
	if err := r1.AddMember(admin, k1, alice.Public(), RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := r1.AddMember(admin, k1, bob.Public(), RoleReviewer); err != nil {
		t.Fatal(err)
	}
	// Snapshot epoch 1 roster before rotation.
	snap1 := *r1
	snap1.Members = append([]Member(nil), r1.Members...)

	// Explicit wrong --admin-key must be rejected even on first connect.
	if _, err := VerifyAndPinRoster(trustPath, r1, rogue.Public().SignPub); err == nil {
		t.Fatalf("expected wrong explicit --admin-key to fail")
	}

	// First connect with valid admin key pins trust (TOFU).
	firstPin, err := VerifyAndPinRoster(trustPath, r1, admin.Public().SignPub)
	if err != nil || !firstPin {
		t.Fatalf("first VerifyAndPinRoster: firstPin=%v err=%v", firstPin, err)
	}

	// Rotate to epoch 2 by removing Bob -> forward progress succeeds.
	if _, err := r1.RemoveMemberAndRotate(admin, bob.Public().SignPub); err != nil {
		t.Fatal(err)
	}
	firstPin, err = VerifyAndPinRoster(trustPath, r1, "")
	if err != nil || firstPin {
		t.Fatalf("epoch-2 VerifyAndPinRoster: firstPin=%v err=%v", firstPin, err)
	}

	// Replaying the validly signed epoch-1 roster MUST fail closed as a rollback!
	if _, err := VerifyAndPinRoster(trustPath, &snap1, ""); err == nil || !strings.Contains(err.Error(), "rollback") {
		t.Fatalf("expected rollback error on epoch-1 replay, got %v", err)
	}

	// A forged roster with the same vault ID signed by a rogue self-proclaimed admin MUST fail!
	forged, _, err := InitRoster("moss-trust", "EvilLab", ModePrivate, rogue)
	if err != nil {
		t.Fatal(err)
	}
	forged.KeyEpoch = 99
	forged.UpdatedAt = time.Now().UTC().Add(time.Hour)
	if err := forged.sign(rogue); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyAndPinRoster(trustPath, forged, ""); err == nil || !strings.Contains(err.Error(), "unpinned admin") {
		t.Fatalf("expected unpinned admin rejection on forged roster, got %v", err)
	}
}
