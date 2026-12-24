package ui

import (
	"slices"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/mrpoundsign/PoundControl/assets"
	"github.com/mrpoundsign/PoundControl/internal/app"
	"github.com/mrpoundsign/PoundControl/internal/version"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/apps"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/core"
	"github.com/mrpoundsign/PoundControl/pkg/deck"
	"github.com/mrpoundsign/PoundControl/pkg/plugin"
)

type fakeInterceptWindow struct {
	fyne.Window
	closeIntercept  func()
	showCount       int
	showAndRunCount int
	hideCount       int
	closeCount      int
	focusCount      int
}

func (w *fakeInterceptWindow) SetCloseIntercept(cb func()) {
	w.closeIntercept = cb
	w.Window.SetCloseIntercept(cb)
}

func (w *fakeInterceptWindow) Show() {
	w.showCount++
	w.Window.Show()
}

func (w *fakeInterceptWindow) ShowAndRun() {
	w.showAndRunCount++
	w.Window.ShowAndRun()
}

func (w *fakeInterceptWindow) Hide() {
	w.hideCount++
	w.Window.Hide()
}

func (w *fakeInterceptWindow) Close() {
	w.closeCount++
	w.Window.Close()
}

func (w *fakeInterceptWindow) RequestFocus() {
	w.focusCount++
	w.Window.RequestFocus()
}

type fakeDesktopApp struct {
	fyne.App
	windows     []*fakeInterceptWindow
	trayIcon    fyne.Resource
	trayWindow  fyne.Window
	trayMenu    *fyne.Menu
	trayTooltip string
	trayTapped  func()
	runCount    int
	quitCount   int
}

func (a *fakeDesktopApp) NewWindow(title string) fyne.Window {
	w := &fakeInterceptWindow{Window: a.App.NewWindow(title)}
	a.windows = append(a.windows, w)
	return w
}

func (a *fakeDesktopApp) Run() {
	a.runCount++
}

func (a *fakeDesktopApp) Quit() {
	a.quitCount++
	a.App.Quit()
}

func (a *fakeDesktopApp) SetSystemTrayMenu(menu *fyne.Menu) {
	a.trayMenu = menu
}

func (a *fakeDesktopApp) SetSystemTrayIcon(icon fyne.Resource) {
	a.trayIcon = icon
}

func (a *fakeDesktopApp) SetSystemTrayWindow(w fyne.Window) {
	a.trayWindow = w
	// Mirror Fyne's desktop driver, which overwrites close intercept with w.Hide.
	w.SetCloseIntercept(w.Hide)
}

func newTestDesktopStudio(t *testing.T) (*fakeDesktopApp, *fakeInterceptWindow, *app.Engine, *MainWindow) {
	deskApp, win, eng, _, mw := newTestDesktopStudioWithApps(t)
	return deskApp, win, eng, mw
}

func newTestDesktopStudioWithApps(t *testing.T) (*fakeDesktopApp, *fakeInterceptWindow, *app.Engine, *fakeAppsDriver, *MainWindow) {
	t.Helper()
	drainUI()
	baseApp := test.NewApp()
	deskApp := &fakeDesktopApp{App: baseApp}
	prevSetOnTapped := setSystemTrayOnTappedFunc
	prevSetTooltip := setSystemTrayTooltipFunc
	setSystemTrayOnTappedFunc = func(fn func()) {
		deskApp.trayTapped = fn
	}
	setSystemTrayTooltipFunc = func(tip string) {
		deskApp.trayTooltip = tip
	}
	t.Cleanup(func() {
		setSystemTrayOnTappedFunc = prevSetOnTapped
		setSystemTrayTooltipFunc = prevSetTooltip
		drainUI()
		baseApp.Quit()
	})
	deskApp.Settings().SetTheme(&StudioTheme{})

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core) error = %v", err)
	}
	appsDrv := &fakeAppsDriver{}
	if err := reg.RegisterProvider(apps.New(appsDrv)); err != nil {
		t.Fatalf("RegisterProvider(apps) error = %v", err)
	}
	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	t.Cleanup(func() {
		_ = eng.Close()
		drainUI()
	})

	mw := NewMainWindow(deskApp, eng)
	mw.trayAvailable = func() bool { return true }
	t.Cleanup(func() {
		mw.cleanup()
		drainUI()
	})
	if len(deskApp.windows) == 0 {
		t.Fatal("expected NewMainWindow to create a window")
	}
	return deskApp, deskApp.windows[0], eng, appsDrv, mw
}

func findTrayMenuItem(menu *fyne.Menu, label string) *fyne.MenuItem {
	if menu == nil {
		return nil
	}
	for _, item := range menu.Items {
		if item.Label == label {
			return item
		}
	}
	return nil
}

func TestTrayPreferenceDefaults(t *testing.T) {
	_, _, mw := newTestStudio(t)

	if !mw.KeepInTrayOnClose() {
		t.Fatal("expected KeepInTrayOnClose to default to true")
	}
	if mw.StartMinimizedToTray() {
		t.Fatal("expected StartMinimizedToTray to default to false")
	}

	mw.SetKeepInTrayOnClose(false)
	mw.SetStartMinimizedToTray(true)
	if mw.KeepInTrayOnClose() {
		t.Fatal("expected KeepInTrayOnClose to persist false")
	}
	if !mw.StartMinimizedToTray() {
		t.Fatal("expected StartMinimizedToTray to persist true")
	}
}

func TestSetupSystemTrayRegistersMenuAndRestoresCloseIntercept(t *testing.T) {
	deskApp, win, eng, mw := newTestDesktopStudio(t)

	if !mw.SetupSystemTray(assets.AppIcon) {
		t.Fatal("expected SetupSystemTray to return true for desktop.App")
	}
	if !mw.trayRegistered {
		t.Fatal("expected trayRegistered to be true")
	}
	if deskApp.trayIcon == nil {
		t.Fatal("expected SetSystemTrayIcon to be called")
	}
	if deskApp.trayWindow != win {
		t.Fatal("expected SetSystemTrayWindow to receive main window")
	}
	if deskApp.trayMenu == nil {
		t.Fatal("expected SetSystemTrayMenu to be called")
	}
	if deskApp.trayTooltip != version.AppName {
		t.Fatalf("expected tray tooltip %q, got %q", version.AppName, deskApp.trayTooltip)
	}
	if deskApp.trayTapped == nil {
		t.Fatal("expected tray left-click tap handler to be registered")
	}

	showItem := findTrayMenuItem(deskApp.trayMenu, "Show PoundControl")
	if showItem == nil || showItem.Action == nil {
		t.Fatalf("expected Show PoundControl menu item, got %+v", deskApp.trayMenu.Items)
	}
	popOutItem := findTrayMenuItem(deskApp.trayMenu, "Open Pop-Out Pad")
	if popOutItem == nil || popOutItem.Action == nil {
		t.Fatalf("expected Open Pop-Out Pad menu item, got %+v", deskApp.trayMenu.Items)
	}
	quitItem := findTrayMenuItem(deskApp.trayMenu, "Quit")
	if quitItem == nil || !quitItem.IsQuit || quitItem.Action == nil {
		t.Fatalf("expected Quit menu item with IsQuit=true and Action, got %+v", quitItem)
	}

	// Verify close intercept was re-bound after SetSystemTrayWindow, and honors toggling KeepInTrayOnClose.
	mw.SetKeepInTrayOnClose(false)
	if win.closeIntercept == nil {
		t.Fatal("expected close intercept to be set")
	}
	win.closeIntercept()
	drainUI()
	if deskApp.quitCount != 1 {
		t.Fatalf("expected re-bound close intercept to quit when KeepInTrayOnClose=false, got quitCount=%d", deskApp.quitCount)
	}
	_ = eng
}

func TestCloseHidesToTrayWhenKeepInTrayEnabled(t *testing.T) {
	deskApp, win, eng, mw := newTestDesktopStudio(t)
	mw.SetupSystemTray(assets.AppIcon)

	c00 := deck.Coordinates{Row: 0, Col: 0}
	if _, err := eng.AssignKeypadAction(c00, core.ActionPageNext); err != nil {
		t.Fatalf("AssignKeypadAction error = %v", err)
	}
	drainUI()
	mw.SelectSlot(c00)
	drainUI()

	// Make inspector dirty: closing to tray should hide without prompting or quitting.
	mw.inspector.titleEntry.SetText("Unsaved Draft")
	if !mw.inspector.HasUnsavedSlotChanges() {
		t.Fatal("expected inspector to be dirty before close intercept test")
	}

	win.closeIntercept()
	drainUI()

	if win.hideCount != 1 {
		t.Fatalf("expected Hide() to be called once, got %d", win.hideCount)
	}
	if win.closeCount != 0 || deskApp.quitCount != 0 || mw.cleanedUp {
		t.Fatalf("expected app to stay alive in tray (close=%d quit=%d cleanedUp=%v)", win.closeCount, deskApp.quitCount, mw.cleanedUp)
	}
	if mw.unsavedDlg != nil {
		t.Fatal("expected no unsaved changes dialog when hiding to tray")
	}

	showItem := findTrayMenuItem(deskApp.trayMenu, "Show PoundControl")
	showItem.Action()
	if win.showCount != 1 || win.focusCount != 1 {
		t.Fatalf("expected Show PoundControl to show and focus window, got show=%d focus=%d", win.showCount, win.focusCount)
	}

	popOutItem := findTrayMenuItem(deskApp.trayMenu, "Open Pop-Out Pad")
	popOutItem.Action()
	if mw.popOut == nil {
		t.Fatal("expected Open Pop-Out Pad tray item to open PopOutPad")
	}
}

func TestCloseQuitsAndGuardsUnsavedWhenKeepInTrayDisabled(t *testing.T) {
	deskApp, win, eng, mw := newTestDesktopStudio(t)
	mw.SetupSystemTray(assets.AppIcon)
	mw.SetKeepInTrayOnClose(false)

	c00 := deck.Coordinates{Row: 0, Col: 0}
	if _, err := eng.AssignKeypadAction(c00, core.ActionPageNext); err != nil {
		t.Fatalf("AssignKeypadAction error = %v", err)
	}
	drainUI()
	mw.SelectSlot(c00)
	drainUI()
	mw.inspector.titleEntry.SetText("Saved On Exit")

	win.closeIntercept()
	drainUI()
	if mw.unsavedDlg == nil {
		t.Fatal("expected Unsaved Changes dialog when closing with KeepInTrayOnClose=false")
	}
	if deskApp.quitCount != 0 {
		t.Fatalf("expected quit to wait for unsaved dialog, got quitCount=%d", deskApp.quitCount)
	}

	test.Tap(mw.unsavedCancelBtn)
	drainUI()
	if deskApp.quitCount != 0 || mw.cleanedUp {
		t.Fatal("expected Cancel to keep app open")
	}

	win.closeIntercept()
	drainUI()
	test.Tap(mw.unsavedSaveBtn)
	drainUI()

	if got := eng.Snapshot().Slots[c00.SlotKey()].Config.Title; got != "Saved On Exit" {
		t.Fatalf("expected Save on close to persist title, got %q", got)
	}
	if win.closeCount != 1 || deskApp.quitCount != 1 || !mw.cleanedUp {
		t.Fatalf("expected clean shutdown after Save (close=%d quit=%d cleanedUp=%v)", win.closeCount, deskApp.quitCount, mw.cleanedUp)
	}
}

func TestTrayQuitGuardsUnsavedAndCleansUpEvenWhenMinimized(t *testing.T) {
	deskApp, win, eng, mw := newTestDesktopStudio(t)
	mw.SetupSystemTray(assets.AppIcon)

	c00 := deck.Coordinates{Row: 0, Col: 0}
	if _, err := eng.AssignKeypadAction(c00, core.ActionPageNext); err != nil {
		t.Fatalf("AssignKeypadAction error = %v", err)
	}
	drainUI()
	mw.SelectSlot(c00)
	drainUI()

	mw.RunMinimized()
	if deskApp.runCount != 1 || win.showCount != 0 {
		t.Fatalf("expected RunMinimized to run app without showing window (run=%d show=%d)", deskApp.runCount, win.showCount)
	}

	// Dirty inspector: tray Quit should reveal the window and prompt before quitting.
	mw.inspector.titleEntry.SetText("Dirty Minimized")
	if !mw.inspector.HasUnsavedSlotChanges() {
		t.Fatal("expected inspector to be dirty before tray Quit test")
	}
	quitItem := findTrayMenuItem(deskApp.trayMenu, "Quit")
	quitItem.Action()
	drainUI()

	if win.showCount != 1 || win.focusCount != 1 {
		t.Fatalf("expected tray Quit with unsaved edits to reveal window (show=%d focus=%d)", win.showCount, win.focusCount)
	}
	if mw.unsavedDlg == nil || deskApp.quitCount != 0 {
		t.Fatalf("expected Unsaved Changes dialog without quitting yet (dlg=%v quit=%d)", mw.unsavedDlg != nil, deskApp.quitCount)
	}

	test.Tap(mw.unsavedDiscardBtn)
	drainUI()
	if win.closeCount != 1 || deskApp.quitCount != 1 || !mw.cleanedUp {
		t.Fatalf("expected Discard on tray Quit to clean up and quit (close=%d quit=%d cleanedUp=%v)", win.closeCount, deskApp.quitCount, mw.cleanedUp)
	}
}

func TestSettingsGeneralTrayCheckboxesPersistPreferences(t *testing.T) {
	_, _, _, mw := newTestDesktopStudio(t)

	mw.ShowSettingsTab(settingsTabGeneral)
	drainUI()

	keepChk := findUICheck(mw.settingsTabs, "Keep in system tray on close")
	if keepChk == nil {
		t.Fatal("expected Keep in system tray on close checkbox in Settings -> General")
	}
	if !keepChk.Checked {
		t.Fatal("expected Keep in system tray on close checkbox to default to checked")
	}

	startMinChk := findUICheck(mw.settingsTabs, "Start minimized to system tray")
	if startMinChk == nil {
		t.Fatal("expected Start minimized to system tray checkbox in Settings -> General")
	}
	if startMinChk.Checked {
		t.Fatal("expected Start minimized to system tray checkbox to default to unchecked")
	}

	test.Tap(keepChk)
	test.Tap(startMinChk)
	drainUI()

	if mw.KeepInTrayOnClose() {
		t.Fatal("expected unchecking Keep in system tray on close to update preference")
	}
	if !mw.StartMinimizedToTray() {
		t.Fatal("expected checking Start minimized to system tray to update preference")
	}

	allowLockedChk := findUICheck(mw.settingsTabs, "Allow actions while OS screen is locked")
	if allowLockedChk == nil {
		t.Fatal("expected Allow actions while OS screen is locked checkbox in Settings -> General")
	}
	if allowLockedChk.Checked {
		t.Fatal("expected Allow actions while OS screen is locked checkbox to default to unchecked")
	}
	test.Tap(allowLockedChk)
	drainUI()
	if !mw.engine.AllowActionsWhileLocked() {
		t.Fatal("expected checking Allow actions while OS screen is locked to update engine config")
	}
	test.Tap(allowLockedChk)
	drainUI()
	if mw.engine.AllowActionsWhileLocked() {
		t.Fatal("expected unchecking Allow actions while OS screen is locked to update engine config")
	}
}

func TestNonDesktopAppDoesNotHideToNonExistentTray(t *testing.T) {
	_, _, mw := newTestStudio(t)

	if mw.SetupSystemTray(assets.AppIcon) {
		t.Fatal("expected SetupSystemTray to return false on non-desktop test.App")
	}
	if mw.trayRegistered {
		t.Fatal("expected trayRegistered to remain false")
	}
	mw.handleCloseRequest()
	drainUI()
	if !mw.cleanedUp {
		t.Fatal("expected handleCloseRequest to close and clean up when tray is unsupported")
	}
}

func TestCloseToTrayDismissesActiveHotkeyCaptureAndResumesHotkeys(t *testing.T) {
	deskApp, win, _, _, mw := newTestDesktopStudioWithApps(t)
	mw.SetupSystemTray(assets.AppIcon)

	var suspendEvents []bool
	mw.SetHotkeySuspender(func(paused bool) {
		suspendEvents = append(suspendEvents, paused)
	})

	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 0})
	expandAllCatalogCategories(mw)
	test.Tap(mw.catalogButtons[apps.ActionHotkey])
	drainUI()
	if mw.inspector.hotkeyCaptureBtn == nil {
		t.Fatal("expected Global Hotkey Capture button in Keypad inspector")
	}

	test.Tap(mw.inspector.hotkeyCaptureBtn)
	if !slices.Equal(suspendEvents, []bool{true}) {
		t.Fatalf("expected global hotkeys suspended while capture dialog is open, got %v", suspendEvents)
	}

	win.closeIntercept()
	drainUI()

	if win.hideCount != 1 || deskApp.quitCount != 0 || mw.cleanedUp {
		t.Fatalf("expected hide to tray without quitting (hide=%d quit=%d cleanedUp=%v)", win.hideCount, deskApp.quitCount, mw.cleanedUp)
	}
	if !slices.Equal(suspendEvents, []bool{true, false}) {
		t.Fatalf("expected hiding to tray to dismiss capture dialog and resume global hotkeys, got %v", suspendEvents)
	}
}

func TestCloseToTrayStopsActiveMultiActionTestRun(t *testing.T) {
	deskApp, win, _, appsDrv, mw := newTestDesktopStudioWithApps(t)
	mw.SetupSystemTray(assets.AppIcon)

	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 0})
	expandAllCatalogCategories(mw)
	test.Tap(mw.catalogButtons[core.ActionMultiAction])
	drainUI()
	mw.openSelectedMultiActionEditor()
	drainUI()

	mw.multiEditor.AppendWait(5000)
	drainUI()
	test.Tap(mw.catalogButtons[apps.ActionHotkey])
	drainUI()
	mw.inspector.fields["chord"].widget.(*widget.Entry).SetText("Ctrl+Alt+T")
	test.Tap(mw.inspector.saveBtn)
	drainUI()

	mw.multiEditor.StartTestRun()
	time.Sleep(25 * time.Millisecond)
	if !mw.multiEditor.IsRunning() {
		t.Fatal("expected Multi-Action Test Run to be active before closing to tray")
	}

	win.closeIntercept()
	drainUI()

	if win.hideCount != 1 || deskApp.quitCount != 0 || mw.cleanedUp {
		t.Fatalf("expected hide to tray without quitting (hide=%d quit=%d cleanedUp=%v)", win.hideCount, deskApp.quitCount, mw.cleanedUp)
	}
	if mw.multiEditor.IsRunning() {
		t.Fatal("expected hiding to tray to cancel active Multi-Action Test Run")
	}

	time.Sleep(30 * time.Millisecond)
	drainUI()
	appsDrv.mu.Lock()
	firedChords := len(appsDrv.chords)
	appsDrv.mu.Unlock()
	if firedChords != 0 {
		t.Fatalf("expected subsequent hotkey step not to fire after hiding to tray, got %d", firedChords)
	}
}

func TestUnavailableSystemTrayFallsBackToVisibleStartupAndNormalClose(t *testing.T) {
	deskApp, win, _, mw := newTestDesktopStudio(t)
	trayReady := false
	mw.trayAvailable = func() bool { return trayReady }

	if mw.SetupSystemTray(assets.AppIcon) {
		t.Fatal("expected SetupSystemTray to report false when tray watcher is unavailable")
	}
	if !mw.trayRegistered {
		t.Fatal("expected trayRegistered to be true when desktop.App menu/monitor were initialized")
	}

	mw.RunMinimized()
	if win.showAndRunCount != 1 || deskApp.runCount != 0 {
		t.Fatalf("expected RunMinimized to fall back to ShowAndRun when tray is unavailable (showAndRun=%d run=%d)", win.showAndRunCount, deskApp.runCount)
	}

	// If the tray becomes available later (e.g. panel finishes starting), close hides to tray.
	trayReady = true
	win.closeIntercept()
	drainUI()
	if win.hideCount != 1 || win.closeCount != 0 || deskApp.quitCount != 0 {
		t.Fatalf("expected close to hide once tray is available (hide=%d close=%d quit=%d)", win.hideCount, win.closeCount, deskApp.quitCount)
	}

	// If the tray is unavailable when closing, Studio performs a normal close + quit instead of stranding hidden.
	trayReady = false
	win.closeIntercept()
	drainUI()
	if win.hideCount != 1 || win.closeCount != 1 || deskApp.quitCount != 1 || !mw.cleanedUp {
		t.Fatalf("expected normal close + quit when tray is unavailable (hide=%d close=%d quit=%d cleanedUp=%v)", win.hideCount, win.closeCount, deskApp.quitCount, mw.cleanedUp)
	}
}

func TestTrayHideAndRunMinimizedPauseShimmer(t *testing.T) {
	deskApp, win, eng, mw := newTestDesktopStudio(t)
	mw.SetupSystemTray(assets.AppIcon)

	// Force an active tile on the surface to start shimmer.
	activeSnap := eng.Snapshot()
	activeKey := (deck.Coordinates{Row: 0, Col: 0}).SlotKey()
	activeSnap.Slots[activeKey] = app.RenderedSlot{
		Config: &deck.SlotConfig{ActionUUID: core.ActionPageNext},
		Visual: app.SlotVisual{
			Title: "LIVE",
			Color: "#22C55E",
			State: 1,
		},
	}
	mw.surface.ApplySnapshot(activeSnap, false, deck.ControllerKeypad, deck.Coordinates{}, 0)
	if !mw.surface.shimmerRunning || mw.surface.paused {
		t.Fatalf("expected shimmer running and unpaused while visible (running=%v paused=%v)", mw.surface.shimmerRunning, mw.surface.paused)
	}

	// Closing to tray pauses shimmer.
	win.closeIntercept()
	drainUI()
	if !mw.surface.paused || mw.surface.shimmerRunning {
		t.Fatalf("expected shimmer paused after hideToTray (running=%v paused=%v)", mw.surface.shimmerRunning, mw.surface.paused)
	}

	// Background snapshot updates while hidden must not restart shimmer.
	mw.surface.ApplySnapshot(activeSnap, false, deck.ControllerKeypad, deck.Coordinates{}, 0)
	if !mw.surface.paused || mw.surface.shimmerRunning {
		t.Fatalf("expected shimmer to stay paused on ApplySnapshot while hidden (running=%v paused=%v)", mw.surface.shimmerRunning, mw.surface.paused)
	}

	// ShowAndFocus via tray left-click resumes shimmer, shows, and focuses window.
	if deskApp.trayTapped == nil {
		t.Fatal("expected tray left-click handler")
	}
	deskApp.trayTapped()
	drainUI()
	if mw.surface.paused || !mw.surface.shimmerRunning {
		t.Fatalf("expected shimmer resumed after tray left-click (running=%v paused=%v)", mw.surface.shimmerRunning, mw.surface.paused)
	}
	if win.showCount != 1 || win.focusCount != 1 {
		t.Fatalf("expected tray left-click to show and focus window (show=%d focus=%d)", win.showCount, win.focusCount)
	}

	// RunMinimized pauses shimmer before running the event loop.
	mw.RunMinimized()
	if !mw.surface.paused || mw.surface.shimmerRunning {
		t.Fatalf("expected shimmer paused on RunMinimized (running=%v paused=%v)", mw.surface.shimmerRunning, mw.surface.paused)
	}
}
