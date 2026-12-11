//go:build !linux && !freebsd && !openbsd && !netbsd

package ui

func isSystemTrayAvailable() bool {
	return true
}
