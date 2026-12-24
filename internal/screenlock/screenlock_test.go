package screenlock

import "testing"

func TestIsLockedSmoke(t *testing.T) {
	_, err := IsLocked()
	if err != nil && err != ErrUnsupported {
		t.Fatalf("IsLocked() returned unexpected error: %v", err)
	}
}
