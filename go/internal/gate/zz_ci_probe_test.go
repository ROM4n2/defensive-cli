package gate

import "testing"

func TestCIProbeFailure(t *testing.T) {
	t.Fatal("intentional probe failure")
}
