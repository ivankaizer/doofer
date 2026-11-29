package action

import "testing"

func TestKeyedHash(t *testing.T) {
	d := Definition{Name: "Sleep", Kind: KindPower, Mode: PowerSleep, TimeoutSeconds: 10}
	h := KeyedHash("sleep", d)
	if len(h) != 64 {
		t.Fatalf("hash %q", h)
	}
	if KeyedHash("sleep", d) != h {
		t.Fatal("not stable")
	}
	if KeyedHash("sleep2", d) == h {
		t.Fatal("the key is not in the hash")
	}
	e := d
	e.TimeoutSeconds = 11
	if KeyedHash("sleep", e) == h {
		t.Fatal("an edit kept the hash")
	}
	// The old server's id and version are not part of it.
	f := d
	f.ActionID, f.Version = 9, 3
	if KeyedHash("sleep", f) != h {
		t.Fatal("server id or version changed the keyed hash")
	}
}

func TestValidKeyAndRunID(t *testing.T) {
	for _, k := range []string{"sleep", "open_youtube", "a", "x9"} {
		if !ValidKey(k) {
			t.Errorf("ValidKey(%q) = false", k)
		}
	}
	for _, k := range []string{"", "Sleep", "a-b", "a/b", "a+", "#", string(make([]byte, 65))} {
		if ValidKey(k) {
			t.Errorf("ValidKey(%q) = true", k)
		}
	}
	for _, id := range []string{"01JD8M3Q9X", "a_b-c"} {
		if !ValidRunID(id) {
			t.Errorf("ValidRunID(%q) = false", id)
		}
	}
	for _, id := range []string{"", "a/b", "a b", "+"} {
		if ValidRunID(id) {
			t.Errorf("ValidRunID(%q) = true", id)
		}
	}
}
