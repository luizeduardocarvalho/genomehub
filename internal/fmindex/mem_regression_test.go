package fmindex

import "testing"

func TestFindMEMsRetainsShorterRightMaximalMEM(t *testing.T) {
	target := []byte("XAAAAAGGGG_YAAAAACCCC")
	query := []byte("XAAAAAGGGG")
	mems := New(target, query).FindMEMs(5)

	found := false
	for _, m := range mems {
		if m.TargetStart == 12 && m.TargetEnd == 17 && m.QueryStart == 1 && m.QueryEnd == 6 {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing true shorter MEM T[12:17]==Q[1:6]; got %+v", mems)
	}
}
