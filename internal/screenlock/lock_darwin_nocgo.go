//go:build darwin && !cgo

package screenlock

func isLocked() (bool, error) {
	return false, ErrUnsupported
}
