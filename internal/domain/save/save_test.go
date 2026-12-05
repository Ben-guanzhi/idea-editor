package save

import "testing"

func TestDecide(t *testing.T) {
	cases := []struct {
		name     string
		exists   bool
		disk     []byte
		expected string
		want     Decision
	}{
		{"unchanged disk is writable", true, []byte("loaded"), "loaded", Write},
		{"externally changed disk is refused", true, []byte("formatted"), "loaded", Refuse},
		{"vanished file with empty expectation is writable", false, nil, "", Write},
		{"vanished file with loaded content is refused", false, nil, "loaded", Refuse},
		{"existing file with empty expectation follows disk compare", true, []byte(""), "", Write},
	}
	for _, c := range cases {
		if got := Decide(c.exists, c.disk, c.expected); got != c.want {
			t.Errorf("%s: Decide = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestExcessIDs(t *testing.T) {
	if got := ExcessIDs([]string{"a", "b"}, 40); got != nil {
		t.Errorf("below quota: ExcessIDs = %v, want nil", got)
	}
	ids := make([]string, 41)
	for i := range ids {
		ids[i] = SnapshotName(int64(1000 + i))
	}
	got := ExcessIDs(ids, 40)
	if len(got) != 1 || got[0] != ids[40] {
		t.Errorf("over quota: ExcessIDs = %v, want exactly the oldest id %q", got, ids[40])
	}
}

func TestValidID(t *testing.T) {
	accepted := []string{"0000000000042.snap"}
	for _, id := range accepted {
		if !ValidID(id) {
			t.Errorf("ValidID(%q) = false, want true", id)
		}
	}
	rejected := []string{"", "42.txt", "a/b.snap", `a\b.snap`, "..", ".snap/..", "0000000000042.snap/extra"}
	for _, id := range rejected {
		if ValidID(id) {
			t.Errorf("ValidID(%q) = true, want false (traversal guard)", id)
		}
	}
}

func TestMillisFromID(t *testing.T) {
	if millis, ok := MillisFromID("0000000000042.snap"); !ok || millis != 42 {
		t.Errorf("MillisFromID = %d,%v, want 42,true", millis, ok)
	}
	if _, ok := MillisFromID("abc.snap"); ok {
		t.Error("MillisFromID(non-numeric) = ok, want false")
	}
}

func TestSnapshotName(t *testing.T) {
	if got := SnapshotName(42); got != "0000000000042.snap" {
		t.Errorf("SnapshotName(42) = %q, want zero-padded 13 digits", got)
	}
	if got := SnapshotName(1700000000000); got != "1700000000000.snap" {
		t.Errorf("SnapshotName(13-digit) = %q", got)
	}
}
