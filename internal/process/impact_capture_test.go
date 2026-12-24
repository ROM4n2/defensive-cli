package process

import "testing"

func TestBoundedProbeBufferDrainsButMarksTruncation(t *testing.T) {
	b := &lockedBuffer{limit: 4}
	for _, part := range []string{"abc", "def", "ghi"} {
		n, err := b.Write([]byte(part))
		if err != nil || n != len(part) {
			t.Fatalf("write: %d %v", n, err)
		}
	}
	if b.String() != "abcd" || !b.Truncated() {
		t.Fatalf("capture: %q truncated=%t", b.String(), b.Truncated())
	}
}
