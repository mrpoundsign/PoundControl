//go:build windows

package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
)

func restoreWindowIfMinimized(win fyne.Window) {
	nw, ok := win.(driver.NativeWindow)
	if !ok {
		return
	}
	var hwnd uintptr
	nw.RunNative(func(raw any) {
		if wc, ok := raw.(driver.WindowsWindowContext); ok {
			hwnd = wc.HWND
		}
	})
	bringWindowToForeground(hwnd)
}
