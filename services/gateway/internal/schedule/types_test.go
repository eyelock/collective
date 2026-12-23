package schedule

import "testing"

// nullableUUID/truncatePreview are tiny SQL/notification helpers duplicated
// from package main's own copies (see their doc comments) — direct unit
// coverage rather than only exercising them incidentally through a handler.

func TestNullableUUID(t *testing.T) {
	if got := nullableUUID(""); got != nil {
		t.Errorf("nullableUUID(\"\") = %v, want nil", got)
	}
	if got := nullableUUID(vUUID); got != vUUID {
		t.Errorf("nullableUUID(%q) = %v, want the string itself", vUUID, got)
	}
}

func TestTruncatePreview(t *testing.T) {
	short := "just a short purpose"
	if got := truncatePreview(short); got != short {
		t.Errorf("truncatePreview(short) = %q, want unchanged", got)
	}
	long := make([]byte, previewLimit+50)
	for i := range long {
		long[i] = 'x'
	}
	got := truncatePreview(string(long))
	if len(got) != previewLimit {
		t.Fatalf("truncatePreview(long) len = %d, want %d", len(got), previewLimit)
	}
	if got != string(long[:previewLimit]) {
		t.Errorf("truncatePreview(long) did not keep the prefix")
	}
}
