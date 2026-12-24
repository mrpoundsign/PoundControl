//go:build !windows && !linux && !darwin

package screenlock

func isLocked() (bool, error) {
	return false, ErrUnsupported
}
