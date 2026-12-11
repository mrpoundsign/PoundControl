//go:build !windows

package ui

import "fyne.io/fyne/v2"

func restoreWindowIfMinimized(fyne.Window) {}
