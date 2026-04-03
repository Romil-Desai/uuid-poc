package benchmark

import "testing"

func TestSamplePositionsDeterministic(t *testing.T) {
	first := samplePositions(1000, 10, 42)
	second := samplePositions(1000, 10, 42)

	if len(first) != len(second) {
		t.Fatalf("length mismatch: %d vs %d", len(first), len(second))
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("positions differ at %d: %d vs %d", i, first[i], second[i])
		}
	}
}

func TestDeterministicPayloadStable(t *testing.T) {
	a := deterministicPayload(32, 123)
	b := deterministicPayload(32, 123)
	c := deterministicPayload(32, 124)

	if string(a) != string(b) {
		t.Fatal("same ordinal should produce identical payload")
	}
	if string(a) == string(c) {
		t.Fatal("different ordinals should produce different payload")
	}
}
