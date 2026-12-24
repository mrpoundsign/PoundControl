// Package screenlock detects whether the host operating system's user session screen is locked.
package screenlock

import "errors"

// ErrUnsupported is returned when the host platform or desktop session cannot report lock state.
var ErrUnsupported = errors.New("screen lock detection unsupported on this platform")

// IsLocked reports whether the current OS user session screen is locked.
// Callers should fail open when an error (including ErrUnsupported) is returned.
func IsLocked() (bool, error) {
	return isLocked()
}
