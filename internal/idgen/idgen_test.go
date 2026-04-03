package idgen

import "testing"

func TestMACTimestampGeneratorMonotonic(t *testing.T) {
	gen, err := NewMACTimestampGenerator(0x001122334455)
	if err != nil {
		t.Fatalf("new generator: %v", err)
	}

	prev, err := gen.Next()
	if err != nil {
		t.Fatalf("first id: %v", err)
	}

	for i := 0; i < 1000; i++ {
		next, err := gen.Next()
		if err != nil {
			t.Fatalf("next id %d: %v", i, err)
		}
		if prev.String() >= next.String() {
			t.Fatalf("ids are not strictly increasing: prev=%s next=%s", prev, next)
		}
		prev = next
	}
}

func TestMACTimestampGeneratorRejectsLargeNodeID(t *testing.T) {
	if _, err := NewMACTimestampGenerator(0x1_0000_0000_0000); err == nil {
		t.Fatal("expected error for node id larger than 48 bits")
	}
}
