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
	snap1 := *r1
	snap1.Members = append([]Member(nil), r1.Members...)

	if _, err := VerifyAndPinRoster(trustPath, r1, rogue.Public().SignPub); err == nil {
		t.Fatalf("expected wrong explicit --admin-key to fail")
	}

	firstPin, err := VerifyAndPinRoster(trustPath, r1, admin.Public().SignPub)
	if err != nil || !firstPin {
		t.Fatalf("first VerifyAndPinRoster: firstPin=%v err=%v", firstPin, err)
	}

	if _, err := r1.RemoveMemberAndRotate(admin, bob.Public().SignPub); err != nil {
		t.Fatal(err)
	}
	firstPin, err = VerifyAndPinRoster(trustPath, r1, "")
	if err != nil || firstPin {
		t.Fatalf("epoch-2 VerifyAndPinRoster: firstPin=%v err=%v", firstPin, err)
	}

	if _, err := VerifyAndPinRoster(trustPath, &snap1, ""); err == nil || !strings.Contains(err.Error(), "rollback") {
		t.Fatalf("expected rollback error on epoch-1 replay, got %v", err)
	}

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
