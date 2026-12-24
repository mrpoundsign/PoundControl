package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/systray"

	"github.com/mrpoundsign/PoundControl/internal/version"
)

const (
	prefKeepInTrayOnClose    = "KeepInTrayOnClose"
	prefStartMinimizedToTray = "StartMinimizedToTray"
)

var (
	setSystemTrayOnTappedFunc = systray.SetOnTapped
	setSystemTrayTooltipFunc  = systray.SetTooltip
)

// SetSystemTrayOnTapped registers the desktop tray icon left-click callback.
func SetSystemTrayOnTapped(fn func()) {
	if setSystemTrayOnTappedFunc != nil {
		setSystemTrayOnTappedFunc(fn)
	}
}

// SetSystemTrayTooltip sets the hover tooltip text shown on the desktop system tray icon.
func SetSystemTrayTooltip(tooltip string) {
	if setSystemTrayTooltipFunc != nil {
		setSystemTrayTooltipFunc(tooltip)
	}
}

// KeepInTrayOnClose reports whether closing the main window hides it to the system tray instead of quitting.
func (mw *MainWindow) KeepInTrayOnClose() bool {
	if mw.app == nil {
		return true
	}
	return mw.app.Preferences().BoolWithFallback(prefKeepInTrayOnClose, true)
}

// SetKeepInTrayOnClose persists whether closing the main window keeps PoundControl running in the system tray.
func (mw *MainWindow) SetKeepInTrayOnClose(enabled bool) {
	if mw.app == nil {
		return
	}
	mw.app.Preferences().SetBool(prefKeepInTrayOnClose, enabled)
}

// StartMinimizedToTray reports whether PoundControl launches hidden in the system tray without showing the Studio window.
func (mw *MainWindow) StartMinimizedToTray() bool {
	if mw.app == nil {
		return false
	}
	return mw.app.Preferences().BoolWithFallback(prefStartMinimizedToTray, false)
}

// SetStartMinimizedToTray persists whether PoundControl starts minimized to the system tray.
func (mw *MainWindow) SetStartMinimizedToTray(enabled bool) {
	if mw.app == nil {
		return
	}
	mw.app.Preferences().SetBool(prefStartMinimizedToTray, enabled)
}

// ShowAndFocus presents the main Studio window, restores it if minimized, and requests OS focus.
func (mw *MainWindow) ShowAndFocus() {
	if mw.win == nil {
		return
	}
	if mw.surface != nil {
		mw.surface.SetPaused(false)
	}
	mw.win.Show()
	restoreWindowIfMinimized(mw.win)
	mw.win.RequestFocus()
}

// SetupSystemTray registers the desktop system tray icon, menu, and window-restore handler.
// It must be called before ShowAndRun or RunMinimized so the Fyne driver starts the tray loop.
func (mw *MainWindow) SetupSystemTray(icon fyne.Resource) bool {
	desk, ok := mw.app.(desktop.App)
	if !ok {
		return false
	}

	quitItem := fyne.NewMenuItem("Quit", mw.RequestQuit)
	quitItem.IsQuit = true

	menu := fyne.NewMenu(
		version.AppName,
		fyne.NewMenuItem("Show PoundControl", mw.ShowAndFocus),
		fyne.NewMenuItem("Open Pop-Out Pad", func() {
			mw.OpenPopOutPad()
		}),
		fyne.NewMenuItemSeparator(),
		quitItem,
	)

	if icon != nil {
		desk.SetSystemTrayIcon(icon)
	}
	desk.SetSystemTrayWindow(mw.win)
	desk.SetSystemTrayMenu(menu)
	SetSystemTrayTooltip(version.AppName)
	SetSystemTrayOnTapped(func() {
		dispatchUI(mw.ShowAndFocus)
	})

	// Re-bind close intercept after SetSystemTrayWindow, which overwrites it with win.Hide.
	mw.win.SetCloseIntercept(mw.handleCloseRequest)
	mw.trayRegistered = true
	return mw.canHideToTray()
}

func (mw *MainWindow) canHideToTray() bool {
	if !mw.trayRegistered {
		return false
	}
	check := mw.trayAvailable
	if check == nil {
		check = isSystemTrayAvailable
	}
	return check()
}

// RunMinimized starts the Fyne event loop without showing the main Studio window when the tray is active.
func (mw *MainWindow) RunMinimized() {
	if !mw.canHideToTray() || mw.app == nil {
		mw.ShowAndRun()
		return
	}
	if mw.surface != nil {
		mw.surface.SetPaused(true)
	}
	mw.app.Run()
}

// RequestQuit exits PoundControl cleanly after guarding any unsaved inspector changes.
func (mw *MainWindow) RequestQuit() {
	mw.confirmAndQuit(true)
}
