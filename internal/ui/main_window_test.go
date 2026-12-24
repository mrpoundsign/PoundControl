package ui

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"golang.org/x/net/websocket"

	"github.com/mrpoundsign/PoundControl/internal/app"
	"github.com/mrpoundsign/PoundControl/internal/webdeck"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/apps"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/core"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/obs"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/soundboard"
	"github.com/mrpoundsign/PoundControl/pkg/deck"
	"github.com/mrpoundsign/PoundControl/pkg/plugin"
	"github.com/mrpoundsign/PoundControl/pkg/sdplugin"
	"github.com/mrpoundsign/PoundControl/pkg/secrets"
	"github.com/mrpoundsign/PoundControl/pkg/wasmplugin"
)

type fakeAppsDriver struct {
	mu     sync.Mutex
	medias []apps.MediaCommand
	chords []apps.Chord
}

func (f *fakeAppsDriver) Exec(context.Context, apps.ExecRequest) error { return nil }
func (f *fakeAppsDriver) OpenURL(context.Context, string) error        { return nil }
func (f *fakeAppsDriver) TypeText(context.Context, string) error       { return nil }
func (f *fakeAppsDriver) SendHotkey(_ context.Context, ch apps.Chord) error {
	f.mu.Lock()
	f.chords = append(f.chords, ch)
	f.mu.Unlock()
	return nil
}
func (f *fakeAppsDriver) SendMedia(_ context.Context, cmd apps.MediaCommand) error {
	f.mu.Lock()
	f.medias = append(f.medias, cmd)
	f.mu.Unlock()
	return nil
}

var uiQueue = make(chan func(), 4096)

func TestMain(m *testing.M) {
	dispatchUI = func(f func()) { uiQueue <- f }
	os.Exit(m.Run())
}

func drainUI() {
	for {
		select {
		case fn := <-uiQueue:
			fn()
		default:
			return
		}
	}
}

func newTestStudio(t *testing.T) (*app.Engine, *obs.Provider, *MainWindow) {
	eng, obsProv, _, mw := newTestStudioWithApps(t)
	return eng, obsProv, mw
}

func expandAllCatalogCategories(mw *MainWindow) {
	for cat := range mw.catalogGroupHeaders {
		mw.catalogExpanded[cat] = true
	}
	mw.RefreshActionCatalog()
}

func newTestStudioWithApps(t *testing.T) (*app.Engine, *obs.Provider, *fakeAppsDriver, *MainWindow) {
	t.Helper()
	drainUI()
	testApp := test.NewApp()
	t.Cleanup(func() {
		drainUI()
		testApp.Quit()
	})
	testApp.Settings().SetTheme(&StudioTheme{})

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core) error = %v", err)
	}
	obsProv := obs.New(secrets.NewMemoryStore())
	if err := reg.RegisterProvider(obsProv); err != nil {
		t.Fatalf("RegisterProvider(obs) error = %v", err)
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

	mw := NewMainWindow(testApp, eng)
	expandAllCatalogCategories(mw)
	return eng, obsProv, appsDrv, mw
}

func TestMainWindowInitSelectionAndAssignCounter(t *testing.T) {
	_, _, mw := newTestStudio(t)
	if mw.Window() == nil {
		t.Fatal("expected non-nil Fyne window")
	}

	if got := mw.SelectedSlot(); got != (deck.Coordinates{Row: 0, Col: 0}) {
		t.Fatalf("initial SelectedSlot() = %+v, want (0, 0)", got)
	}
	if !strings.Contains(mw.inspector.slotLbl.Text, "Row 0, Col 0") {
		t.Fatalf("initial inspector text = %q, expected Row 0, Col 0", mw.inspector.slotLbl.Text)
	}

	target := deck.Coordinates{Row: 2, Col: 3}
	tile, ok := mw.surface.tiles[target.SlotKey()]
	if !ok {
		t.Fatalf("missing tile for slot %s", target.SlotKey())
	}

	test.Tap(tile)
	drainUI()

	if got := mw.SelectedSlot(); got != target {
		t.Fatalf("after Tap, SelectedSlot() = %+v, want %+v", got, target)
	}
	if !tile.selected {
		t.Error("expected tapped tile to be marked selected")
	}
	if prev := mw.surface.tiles[(deck.Coordinates{Row: 0, Col: 0}).SlotKey()]; prev.selected {
		t.Error("expected previously selected tile (0, 0) to be deselected")
	}

	// Out-of-bounds selection must be ignored.
	mw.SelectSlot(deck.Coordinates{Row: 99, Col: 99})
	drainUI()
	if got := mw.SelectedSlot(); got != target {
		t.Errorf("out-of-bounds SelectSlot changed selection to %+v, want %+v", got, target)
	}

	// Assign Counter from the catalog to (2, 3), edit title in Inspector, save, and trigger in Run Mode.
	counterBtn, ok := mw.catalogButtons[core.ActionCounter]
	if !ok {
		t.Fatal("missing Counter button in action catalog")
	}
	test.Tap(counterBtn)
	drainUI()

	if tile.title != "Count" || tile.subtitle != "0" {
		t.Fatalf("expected assigned Counter tile title=Count subtitle=0, got title=%q subtitle=%q", tile.title, tile.subtitle)
	}

	mw.inspector.titleEntry.SetText("Deaths")
	test.Tap(mw.inspector.saveBtn)
	drainUI()
	if tile.title != "Deaths" {
		t.Fatalf("after Save, tile.title = %q, want Deaths", tile.title)
	}

	// Trigger via Run Mode tap increments Counter subtitle 0 -> 1.
	mw.SetRunMode(true)
	test.Tap(tile)
	drainUI()
	if tile.subtitle != "1" {
		t.Fatalf("after Run Mode Tap, tile.subtitle = %q, want 1", tile.subtitle)
	}
}

func TestMainWindowFolderAutoBackAndPopOutPadSync(t *testing.T) {
	eng, _, mw := newTestStudio(t)

	// Add second page and switch back to Page 1.
	if _, err := eng.AddPage("Page 2"); err != nil {
		t.Fatalf("AddPage() error = %v", err)
	}
	if err := eng.GoToPage(1); err != nil {
		t.Fatalf("GoToPage(1) error = %v", err)
	}
	drainUI()

	// Assign Open Folder at (1, 1) and Counter at Dial 0.
	mw.SelectSlot(deck.Coordinates{Row: 1, Col: 1})
	test.Tap(mw.catalogButtons[core.ActionFolderOpen])
	drainUI()
	mw.SelectDial(0)
	test.Tap(mw.catalogButtons[core.ActionCounter])
	drainUI()

	// Open Pop-Out Pad (starts Independent on Studio's current profile) and verify live dial sync.
	pad := mw.OpenPopOutPad()
	if pad == nil || pad.Window() == nil {
		t.Fatal("expected non-nil PopOutPad")
	}

	// Rotate Dial 0 from PopOutPad (+ button) and verify Studio dial reflects update.
	test.Tap(pad.surface.dials[0].plusBtn)
	drainUI()
	if got := mw.surface.dials[0].face.value; got != "1" {
		t.Errorf("expected Studio Dial 0 value 1 after PopOutPad +, got %q", got)
	}

	// While Independent, tapping Folder Open on PopOutPad enters folder ONLY on PopOutPad (Studio stays on Page 1).
	folderTile := pad.surface.tiles[(deck.Coordinates{Row: 1, Col: 1}).SlotKey()]
	test.Tap(folderTile)
	drainUI()
	if !pad.lastSnap.InFolder || mw.lastSnap.InFolder {
		t.Fatalf("expected PopOutPad inside folder while Studio stays independent, got pad=%v studio=%v",
			pad.lastSnap.InFolder, mw.lastSnap.InFolder)
	}
	if backTile := pad.surface.tiles[(deck.Coordinates{Row: 0, Col: 0}).SlotKey()]; backTile.title != "← Back" {
		t.Errorf("expected AutoBack tile on PopOutPad (0,0), got %q", backTile.title)
	}
	test.Tap(pad.surface.tiles[(deck.Coordinates{Row: 0, Col: 0}).SlotKey()])
	drainUI()
	if pad.lastSnap.InFolder {
		t.Fatal("expected PopOutPad exited folder after independent AutoBack")
	}

	// Switching PopOutPad to "Follow Studio" mirrors folder navigation with Studio.
	pad.profileSelect.SetSelected(followStudioOption)
	drainUI()
	if !pad.lastSnap.FollowHost {
		t.Fatal("expected PopOutPad FollowHost=true after selecting Follow Studio")
	}

	// Tap Folder Open on PopOutPad, verify Studio enters folder with AutoBack at (0, 0).
	folderTile = pad.surface.tiles[(deck.Coordinates{Row: 1, Col: 1}).SlotKey()]
	test.Tap(folderTile)
	drainUI()

	if !mw.lastSnap.InFolder || len(mw.pageStrip.Objects) == 0 {
		t.Fatalf("expected Studio to be inside folder with pageStrip exit control, got InFolder=%v", mw.lastSnap.InFolder)
	}
	if exitBtn, ok := mw.pageStrip.Objects[0].(*widget.Button); !ok || !strings.Contains(exitBtn.Text, "Exit Folder") {
		t.Fatalf("expected Exit Folder button in pageStrip, got %#v", mw.pageStrip.Objects[0])
	}
	if studioBackTile := mw.surface.tiles[(deck.Coordinates{Row: 0, Col: 0}).SlotKey()]; studioBackTile.title != "← Back" {
		t.Errorf("expected AutoBack tile on Studio (0,0), got %q", studioBackTile.title)
	}

	// Tap AutoBack (0, 0) on PopOutPad to exit folder.
	test.Tap(pad.surface.tiles[(deck.Coordinates{Row: 0, Col: 0}).SlotKey()])
	drainUI()
	if mw.lastSnap.InFolder || mw.lastSnap.PageIndex != 0 || mw.lastSnap.PageCount != 2 {
		t.Fatalf("expected Studio returned to Page 1 / 2, got InFolder=%v page=%d/%d",
			mw.lastSnap.InFolder, mw.lastSnap.PageIndex+1, mw.lastSnap.PageCount)
	}

	// Creating and switching profiles in Studio leaves an independent PopOutPad on its pinned profile.
	origProfID := mw.lastSnap.ActiveProfileID
	pad.profileSelect.SetSelectedIndex(1)
	drainUI()
	prof2, err := eng.CreateProfile("Stream", deck.GridSize{Cols: 3, Rows: 2}, 1)
	if err != nil {
		t.Fatalf("CreateProfile() error = %v", err)
	}
	drainUI()
	if mw.lastSnap.ActiveProfileID != prof2.ID {
		t.Fatalf("expected Studio switched to %s, got %s", prof2.ID, mw.lastSnap.ActiveProfileID)
	}
	if pad.lastSnap.ActiveProfileID != origProfID || pad.lastSnap.FollowHost {
		t.Fatalf("expected PopOutPad stayed independent on %s, got profile=%s follow=%v",
			origProfID, pad.lastSnap.ActiveProfileID, pad.lastSnap.FollowHost)
	}

	pad.Close()
	drainUI()
	if mw.popOut != nil {
		t.Error("expected mw.popOut cleared after Close()")
	}
}

func TestMainWindowOBSIntegrationAndConnectionBadge(t *testing.T) {
	var sceneMu sync.Mutex
	programScene := "Main"

	wsSrv := websocket.Server{
		Handshake: func(_ *websocket.Config, _ *http.Request) error { return nil },
		Handler: func(conn *websocket.Conn) {
			defer func() { _ = conn.Close() }()
			_ = websocket.JSON.Send(conn, map[string]any{
				"op": 0,
				"d": map[string]any{
					"obsWebSocketVersion": "5.5.2",
					"rpcVersion":          1,
				},
			})
			var ident map[string]any
			if err := websocket.JSON.Receive(conn, &ident); err != nil {
				return
			}
			_ = websocket.JSON.Send(conn, map[string]any{
				"op": 2,
				"d":  map[string]any{"negotiatedRpcVersion": 1},
			})
			for {
				var req struct {
					Op int `json:"op"`
					D  struct {
						RequestType string         `json:"requestType"`
						RequestID   string         `json:"requestId"`
						RequestData map[string]any `json:"requestData"`
					} `json:"d"`
				}
				if err := websocket.JSON.Receive(conn, &req); err != nil {
					return
				}
				var data map[string]any
				sceneMu.Lock()
				switch req.D.RequestType {
				case "GetVersion":
					data = map[string]any{"obsVersion": "30.2.3", "obsWebSocketVersion": "5.5.2"}
				case "GetSceneList":
					data = map[string]any{
						"currentProgramSceneName": programScene,
						"scenes": []map[string]any{
							{"sceneName": "BRB"},
							{"sceneName": "Main"},
						},
					}
				case "SetCurrentProgramScene":
					if s, ok := req.D.RequestData["sceneName"].(string); ok {
						programScene = s
					}
				case "GetInputList":
					data = map[string]any{"inputs": []map[string]any{{"inputName": "Mic/Aux"}}}
				case "GetStreamStatus", "GetRecordStatus", "GetReplayBufferStatus":
					data = map[string]any{"outputActive": false}
				case "GetStudioModeEnabled":
					data = map[string]any{"studioModeEnabled": false}
				}
				sceneMu.Unlock()

				rawData, _ := json.Marshal(data)
				_ = websocket.JSON.Send(conn, map[string]any{
					"op": 7,
					"d": map[string]any{
						"requestType":   req.D.RequestType,
						"requestId":     req.D.RequestID,
						"requestStatus": map[string]any{"result": true, "code": 100},
						"responseData":  json.RawMessage(rawData),
					},
				})
			}
		},
	}
	httpSrv := httptest.NewServer(wsSrv)
	defer httpSrv.Close()

	u, _ := url.Parse(httpSrv.URL)
	port, _ := strconv.Atoi(u.Port())

	_, obsProv, mw := newTestStudio(t)
	mw.SetOBSController(obsProv)
	drainUI()

	if mw.obsBtn.Text != "OBS: Off" {
		t.Fatalf("initial obsBtn.Text = %q, want OBS: Off", mw.obsBtn.Text)
	}
	if _, ok := mw.catalogButtons[obs.ActionSwitchScene]; !ok {
		t.Fatal("expected Switch Scene button in Action Catalog")
	}

	if err := obsProv.SaveConnectionConfig(obs.ConnectionConfig{Host: u.Hostname(), Port: port}, "", false); err != nil {
		t.Fatalf("SaveConnectionConfig error = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := obsProv.Connect(ctx); err != nil {
		t.Fatalf("obsProv.Connect error = %v", err)
	}
	drainUI()

	if mw.obsBtn.Text != "OBS: Live (30.2.3)" {
		t.Fatalf("connected obsBtn.Text = %q, want OBS: Live (30.2.3)", mw.obsBtn.Text)
	}

	// Assign Switch Scene at (0, 0); Inspector renders SelectEntry populated with live OBS scenes.
	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 0})
	test.Tap(mw.catalogButtons[obs.ActionSwitchScene])
	drainUI()

	sceneBinding, ok := mw.inspector.fields["sceneName"]
	if !ok {
		t.Fatal("expected sceneName binding in inspector")
	}
	sceneEntry, ok := sceneBinding.widget.(*widget.SelectEntry)
	if !ok {
		t.Fatalf("expected *widget.SelectEntry for sceneName, got %T", sceneBinding.widget)
	}

	// Choose BRB, save, and press tile in Run Mode to switch OBS scene to BRB.
	sceneEntry.SetText("BRB")
	test.Tap(mw.inspector.saveBtn)
	drainUI()

	mw.SetRunMode(true)
	tile0 := mw.surface.tiles[(deck.Coordinates{Row: 0, Col: 0}).SlotKey()]
	test.Tap(tile0)
	drainUI()

	if tile0.subtitle != "ACTIVE" {
		t.Errorf("expected switched scene tile subtitle ACTIVE, got %q", tile0.subtitle)
	}
	if !tile0.isActive() || tile0.state != 1 {
		t.Errorf("expected switched scene tile to be active (state=1), got state=%d active=%v", tile0.state, tile0.isActive())
	}
	sceneMu.Lock()
	gotScene := programScene
	sceneMu.Unlock()
	if gotScene != "BRB" {
		t.Errorf("mock OBS programScene = %q, want BRB", gotScene)
	}
}

func TestMainWindowAppsActionsHotkeyAndSettingsDialog(t *testing.T) {
	eng, obsProv, appsDrv, mw := newTestStudioWithApps(t)
	mw.SetConfigPath("/tmp/test-config.json")
	mw.SetHotkeyCountProvider(func() int { return 1 })
	mw.SetOBSController(obsProv)
	drainUI()

	hotkeyBtn, ok := mw.catalogButtons[apps.ActionHotkey]
	if !ok {
		t.Fatal("expected Send Hotkey button in Action Catalog")
	}
	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 0})
	test.Tap(hotkeyBtn)
	drainUI()

	if mw.inspector.hotkeyEntry == nil {
		t.Fatal("expected Global Hotkey entry in Keypad inspector")
	}
	chordBinding, ok := mw.inspector.fields["chord"]
	if !ok {
		t.Fatal("expected chord field in inspector")
	}
	chordBinding.widget.(*widget.Entry).SetText("Ctrl+Shift+M")
	mw.inspector.hotkeyEntry.SetText("ctrl+shift+f1")
	test.Tap(mw.inspector.saveBtn)
	drainUI()

	slot0 := eng.Snapshot().Slots["0,0"]
	if slot0.Config == nil || slot0.Config.Hotkey != "Ctrl+Shift+F1" {
		t.Fatalf("expected canonical Global Hotkey Ctrl+Shift+F1 saved on slot, got %+v", slot0.Config)
	}
	tile0 := mw.surface.tiles[(deck.Coordinates{Row: 0, Col: 0}).SlotKey()]
	if tile0.hotkey != "Ctrl+Shift+F1" {
		t.Errorf("expected tile0.hotkey = Ctrl+Shift+F1, got %q", tile0.hotkey)
	}

	// Assign Media & System Volume to Dial 0 and rotate (+1).
	mw.SelectDial(0)
	test.Tap(mw.catalogButtons[apps.ActionMedia])
	drainUI()
	test.Tap(mw.surface.dials[0].plusBtn)
	drainUI()

	appsDrv.mu.Lock()
	medias := append([]apps.MediaCommand(nil), appsDrv.medias...)
	appsDrv.mu.Unlock()
	if len(medias) != 1 || medias[0] != apps.MediaVolumeUp {
		t.Fatalf("expected MediaVolumeUp from Dial 0 +, got %v", medias)
	}

	// Switch to top-level Settings tab and back to Control tab cleanly.
	mw.ShowSettingsTab(settingsTabGeneral)
	if mw.mainTabs.SelectedIndex() != mainTabSettings {
		t.Fatalf("expected Settings tab selected, got %d", mw.mainTabs.SelectedIndex())
	}
	mw.ShowControlTab()
	drainUI()
}

func TestMainWindowOverwriteConfirmAndUndoRedo(t *testing.T) {
	eng, _, _, mw := newTestStudioWithApps(t)

	if !mw.undoBtn.Disabled() || !mw.redoBtn.Disabled() {
		t.Fatal("expected Undo and Redo header buttons initially disabled")
	}

	// 1) Assigning onto an empty keypad slot happens in 1 click with no confirmation dialog.
	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 0})
	test.Tap(mw.catalogButtons[obs.ActionSwitchScene])
	drainUI()
	if mw.confirmDlg != nil {
		t.Fatal("expected no overwrite confirmation dialog for empty slot")
	}
	if mw.undoBtn.Disabled() {
		t.Fatal("expected Undo button enabled after assignment")
	}

	// Edit title, scene, and global hotkey and save atomically in 1 step.
	mw.inspector.titleEntry.SetText("Intro Scene")
	mw.inspector.hotkeyEntry.SetText("Ctrl+Shift+1")
	mw.inspector.fields["sceneName"].widget.(*widget.SelectEntry).SetText("Intro")
	test.Tap(mw.inspector.saveBtn)
	drainUI()

	slot0 := eng.Snapshot().Slots["0,0"]
	if slot0.Config == nil || slot0.Config.Title != "Intro Scene" || slot0.Config.Hotkey != "Ctrl+Shift+1" || slot0.Config.Settings["sceneName"] != "Intro" {
		t.Fatalf("unexpected saved slot state: %+v", slot0.Config)
	}

	// Single-step Undo reverts title, hotkey, and scene together and rebuilds inspector fields.
	test.Tap(mw.undoBtn)
	drainUI()
	slot0 = eng.Snapshot().Slots["0,0"]
	if slot0.Config == nil || slot0.Config.Title != "Scene" || slot0.Config.Hotkey != "" {
		t.Fatalf("expected single-step undo of Edit slot, got %+v", slot0.Config)
	}
	if mw.inspector.titleEntry.Text != "Scene" || mw.inspector.hotkeyEntry.Text != "" {
		t.Fatalf("expected inspector rebuilt after undo, got title=%q hotkey=%q",
			mw.inspector.titleEntry.Text, mw.inspector.hotkeyEntry.Text)
	}

	// Redo restores customized slot.
	triggerCanvasShortcut := func(s fyne.Shortcut) {
		t.Helper()
		mw.shortcuts.TypedShortcut(s)
	}
	triggerCanvasShortcut(&desktop.CustomShortcut{
		KeyName:  fyne.KeyZ,
		Modifier: fyne.KeyModifierShortcutDefault | fyne.KeyModifierShift,
	})
	drainUI()
	if slot0 = eng.Snapshot().Slots["0,0"]; slot0.Config == nil || slot0.Config.Title != "Intro Scene" || slot0.Config.Hotkey != "Ctrl+Shift+1" {
		t.Fatalf("expected Intro Scene restored via Ctrl+Shift+Z, got %+v", slot0.Config)
	}

	// 2) Clicking a different action on an occupied slot prompts confirmation; Dismiss keeps existing.
	test.Tap(mw.catalogButtons[apps.ActionOpenURL])
	if mw.confirmDlg == nil {
		t.Fatal("expected overwrite confirmation dialog for occupied slot")
	}
	mw.confirmDlg.Dismiss()
	drainUI()
	if mw.confirmDlg != nil {
		t.Fatal("expected confirmDlg cleared on Dismiss")
	}
	if slot0 = eng.Snapshot().Slots["0,0"]; slot0.Config == nil || slot0.Config.ActionUUID != obs.ActionSwitchScene || slot0.Config.Title != "Intro Scene" {
		t.Fatalf("expected dismissed overwrite to preserve SwitchScene, got %+v", slot0.Config)
	}

	// Confirming replacement overwrites the slot, and Ctrl+Z + Redo work cleanly.
	test.Tap(mw.catalogButtons[apps.ActionOpenURL])
	if mw.confirmDlg == nil {
		t.Fatal("expected overwrite confirmation dialog on second attempt")
	}
	mw.confirmDlg.Confirm()
	drainUI()
	if mw.confirmDlg != nil {
		t.Fatal("expected confirmDlg cleared on Confirm")
	}
	if slot0 = eng.Snapshot().Slots["0,0"]; slot0.Config == nil || slot0.Config.ActionUUID != apps.ActionOpenURL {
		t.Fatalf("expected OpenURL after Confirm, got %+v", slot0.Config)
	}

	triggerCanvasShortcut(&fyne.ShortcutUndo{})
	drainUI()
	slot0 = eng.Snapshot().Slots["0,0"]
	if slot0.Config == nil || slot0.Config.ActionUUID != obs.ActionSwitchScene || slot0.Config.Title != "Intro Scene" || slot0.Config.Hotkey != "Ctrl+Shift+1" {
		t.Fatalf("expected Ctrl+Z to restore Intro Scene, got %+v", slot0.Config)
	}
	if mw.inspector.titleEntry.Text != "Intro Scene" || mw.inspector.hotkeyEntry.Text != "Ctrl+Shift+1" {
		t.Fatalf("expected inspector to display restored Intro Scene, got title=%q hotkey=%q",
			mw.inspector.titleEntry.Text, mw.inspector.hotkeyEntry.Text)
	}

	test.Tap(mw.redoBtn)
	drainUI()
	if slot0 = eng.Snapshot().Slots["0,0"]; slot0.Config == nil || slot0.Config.ActionUUID != apps.ActionOpenURL {
		t.Fatalf("expected Redo button to reapply OpenURL, got %+v", slot0.Config)
	}

	// 3) Clear button clears slot, and Undo restores it.
	test.Tap(mw.inspector.clearBtn)
	drainUI()
	if _, exists := eng.Snapshot().Slots["0,0"]; exists {
		t.Fatal("expected slot (0,0) cleared")
	}
	test.Tap(mw.undoBtn)
	drainUI()
	if slot0 = eng.Snapshot().Slots["0,0"]; slot0.Config == nil || slot0.Config.ActionUUID != apps.ActionOpenURL {
		t.Fatalf("expected Undo of Clear to restore OpenURL, got %+v", slot0.Config)
	}

	// 4) Canvas Ctrl+Z must be ignored while on the Settings tab (outside Control tab).
	mw.ShowSettingsTab(settingsTabGeneral)
	triggerCanvasShortcut(&fyne.ShortcutUndo{})
	drainUI()
	if slot0 = eng.Snapshot().Slots["0,0"]; slot0.Config == nil || slot0.Config.ActionUUID != apps.ActionOpenURL {
		t.Fatalf("expected Ctrl+Z ignored while Settings tab is active, got %+v", slot0.Config)
	}
	mw.ShowControlTab()
	drainUI()

	// 5) Occupied encoder dial prompts confirmation and preserves dial action on Dismiss.
	mw.SelectDial(0)
	test.Tap(mw.catalogButtons[apps.ActionMedia])
	drainUI()
	if mw.confirmDlg != nil {
		t.Fatal("expected no prompt assigning to empty Dial 0")
	}
	test.Tap(mw.catalogButtons[core.ActionCounter])
	if mw.confirmDlg == nil {
		t.Fatal("expected overwrite confirmation prompt for occupied Dial 0")
	}
	mw.confirmDlg.Dismiss()
	drainUI()
	if dial0 := eng.Snapshot().DialSlots[0]; dial0.Config == nil || dial0.Config.ActionUUID != apps.ActionMedia {
		t.Fatalf("expected Dismiss on occupied Dial 0 to preserve ActionMedia, got %+v", dial0.Config)
	}
}

type openedPIRecord struct {
	title string
	url   string
}

type fakePIViewer struct {
	mu          sync.Mutex
	opened      []openedPIRecord
	closedCount int
}

func (f *fakePIViewer) Open(title, targetURL string) error {
	f.mu.Lock()
	f.opened = append(f.opened, openedPIRecord{title: title, url: targetURL})
	f.mu.Unlock()
	return nil
}

func (f *fakePIViewer) CloseAll() {
	f.mu.Lock()
	f.closedCount++
	f.mu.Unlock()
}

type fakeVisualProvider struct {
	mu   sync.Mutex
	host plugin.HostAPI
}

func (f *fakeVisualProvider) Kind() plugin.ProviderKind { return plugin.ProviderBuiltin }
func (f *fakeVisualProvider) Name() string              { return "Test Visual Provider" }
func (f *fakeVisualProvider) Manifests() []plugin.Manifest {
	return []plugin.Manifest{{
		UUID:     "com.test.visual",
		Name:     "Test Visual",
		Version:  "1.0.0",
		Provider: plugin.ProviderBuiltin,
		Actions:  f.Actions(),
	}}
}
func (f *fakeVisualProvider) Actions() []plugin.ActionDescriptor {
	return []plugin.ActionDescriptor{
		{
			UUID:        "test.svg.tile",
			PluginUUID:  "com.test.visual",
			Name:        "SVG Tile",
			Category:    "Visual Test",
			Controllers: []deck.ControllerType{deck.ControllerKeypad},
			Provider:    plugin.ProviderBuiltin,
		},
		{
			UUID:        "test.dial.meter",
			PluginUUID:  "com.test.visual",
			Name:        "Dial Meter",
			Category:    "Visual Test",
			Controllers: []deck.ControllerType{deck.ControllerEncoder},
			Provider:    plugin.ProviderBuiltin,
		},
	}
}
func (f *fakeVisualProvider) BindHost(host plugin.HostAPI) {
	f.mu.Lock()
	f.host = host
	f.mu.Unlock()
}
func (f *fakeVisualProvider) Dispatch(context.Context, plugin.ActionEvent) error { return nil }
func (f *fakeVisualProvider) Close() error                                       { return nil }

func TestMainWindowSDPluginArtworkDialFeedbackAndPI(t *testing.T) {
	drainUI()
	testApp := test.NewApp()
	t.Cleanup(func() {
		drainUI()
		testApp.Quit()
	})
	testApp.Settings().SetTheme(&StudioTheme{})

	rootTmp := t.TempDir()
	defaultPluginsDir := filepath.Join(rootTmp, "default_plugins")
	extraPluginsDir := filepath.Join(rootTmp, "extra_plugins")
	managedNodeDir := filepath.Join(rootTmp, "managed_node")
	bundleDir := filepath.Join(extraPluginsDir, "com.example.demo.sdPlugin")
	if err := os.MkdirAll(filepath.Join(bundleDir, "pi"), 0o755); err != nil {
		t.Fatalf("MkdirAll pi: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "bin"), 0o755); err != nil {
		t.Fatalf("MkdirAll bin: %v", err)
	}

	manifest := `{
		"UUID": "com.example.demo",
		"Name": "Demo Plugin",
		"Version": "1.2.3",
		"Author": "Tester",
		"SDKVersion": 2,
		"CodePath": "bin/plugin.js",
		"Nodejs": { "MinimumVersion": "999.0.0" },
		"PropertyInspectorPath": "pi/index.html",
		"Actions": [
			{
				"UUID": "com.example.demo.status",
				"Name": "Demo Status",
				"Controllers": ["Keypad", "Encoder"]
			}
		]
	}`
	if err := os.WriteFile(filepath.Join(bundleDir, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatalf("WriteFile manifest: %v", err)
	}
	piHTML := `<!DOCTYPE html><html><body>
		<input id="endpoint" data-setting="endpoint" type="text" placeholder="http://127.0.0.1:9000">
		<input id="autoPoll" data-setting="autoPoll" type="checkbox">
	</body></html>`
	if err := os.WriteFile(filepath.Join(bundleDir, "pi", "index.html"), []byte(piHTML), 0o600); err != nil {
		t.Fatalf("WriteFile pi/index.html: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "bin", "plugin.js"), []byte("// test stub\n"), 0o600); err != nil {
		t.Fatalf("WriteFile bin/plugin.js: %v", err)
	}

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core) error = %v", err)
	}
	visProv := &fakeVisualProvider{}
	if err := reg.RegisterProvider(visProv); err != nil {
		t.Fatalf("RegisterProvider(visProv) error = %v", err)
	}
	sdHost := sdplugin.NewProvider(sdplugin.Options{
		DefaultPluginsDir: defaultPluginsDir,
		ManagedNodeDir:    managedNodeDir,
	})
	if err := reg.RegisterProvider(sdHost); err != nil {
		t.Fatalf("RegisterProvider(sdHost) error = %v", err)
	}

	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	t.Cleanup(func() {
		_ = sdHost.Close()
		_ = eng.Close()
		drainUI()
	})
	if err := sdHost.Start(); err != nil {
		t.Fatalf("sdHost.Start() error = %v", err)
	}

	piViewer := &fakePIViewer{}
	mw := NewMainWindow(testApp, eng)
	mw.SetSDPluginController(sdHost)
	mw.SetPIViewer(piViewer)
	drainUI()

	if mw.catalogButtons["com.example.demo.status"] != nil {
		t.Fatal("expected external action absent before adding extra search path")
	}

	if err := sdHost.SaveHostConfig(sdplugin.HostConfig{
		ExtraPaths: []string{extraPluginsDir},
	}); err != nil {
		t.Fatalf("SaveHostConfig() error = %v", err)
	}
	if err := mw.ReloadExternalPlugins(); err != nil {
		t.Fatalf("ReloadExternalPlugins() error = %v", err)
	}
	drainUI()
	expandAllCatalogCategories(mw)

	demoBtn := mw.catalogButtons["com.example.demo.status"]
	if demoBtn == nil {
		t.Fatal("expected reloaded Action Catalog to include com.example.demo.status")
	}

	// Assign external action to (0, 0): verify extracted HTML fields + full PI launch.
	test.Tap(demoBtn)
	drainUI()
	if _, ok := mw.inspector.fields["endpoint"]; !ok {
		t.Fatalf("expected extracted native HTML field \"endpoint\" in inspector, got %+v", mw.inspector.fields)
	}
	if _, ok := mw.inspector.fields["autoPoll"]; !ok {
		t.Fatalf("expected extracted native HTML field \"autoPoll\" in inspector, got %+v", mw.inspector.fields)
	}
	if mw.inspector.openPIBtn == nil {
		t.Fatal("expected Open Full Property Inspector button for .sdPlugin action")
	}

	test.Tap(mw.inspector.openPIBtn)
	piViewer.mu.Lock()
	openedCount := len(piViewer.opened)
	var openedURL string
	if openedCount > 0 {
		openedURL = piViewer.opened[0].url
	}
	piViewer.mu.Unlock()
	if openedCount != 1 {
		t.Fatalf("expected 1 PI Open call, got %d", openedCount)
	}
	if !strings.HasPrefix(openedURL, "http://127.0.0.1:") || !strings.Contains(openedURL, "/pi/com.example.demo/pi/index.html?token=") {
		t.Fatalf("unexpected Property Inspector URL: %q", openedURL)
	}

	// Plugins tab should open cleanly.
	mw.ShowSettingsTab(settingsTabPlugins)
	drainUI()
	if mw.mainTabs.SelectedIndex() != mainTabPlugins {
		t.Fatalf("expected Plugins tab selected, got %d", mw.mainTabs.SelectedIndex())
	}
	mw.ShowControlTab()
	drainUI()

	// Test SVG + <text> artwork + setTitle("") full-art rendering on slot (0, 1).
	svgBtn := mw.catalogButtons["test.svg.tile"]
	if svgBtn == nil {
		t.Fatal("expected test.svg.tile in catalog")
	}
	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 1})
	test.Tap(svgBtn)
	drainUI()
	slot01 := eng.Snapshot().Slots["0,1"]
	if slot01.Config == nil {
		t.Fatal("expected slot (0,1) assigned")
	}
	emptyTitle := ""
	svgURI := "data:image/svg+xml;utf8,<svg xmlns='http://www.w3.org/2000/svg' width='144' height='144'><rect width='144' height='144' fill='%230a0a0c'/><text x='72' y='72' fill='%23ffffff'>REC</text></svg>"
	visProv.host.UpdateVisual(slot01.Config.Context, plugin.VisualPatch{
		Title:    &emptyTitle,
		ImageURI: &svgURI,
	})
	drainUI()

	tile01 := mw.surface.tiles["0,1"]
	if tile01 == nil {
		t.Fatal("expected tile widget for (0,1)")
	}
	if tile01.title != "" {
		t.Fatalf("expected explicit empty title preserved, got %q", tile01.title)
	}
	if tile01.decodedImg == nil || tile01.decodedImg.Bounds().Dx() != 144 {
		t.Fatalf("expected 144px decoded SVG image on tile (0,1), got %#v", tile01.decodedImg)
	}

	// Test Encoder dial setFeedback indicator bar on Dial 0.
	dialBtn := mw.catalogButtons["test.dial.meter"]
	if dialBtn == nil {
		t.Fatal("expected test.dial.meter in catalog")
	}
	mw.SelectDial(0)
	test.Tap(dialBtn)
	drainUI()
	dial0 := eng.Snapshot().DialSlots[0]
	if dial0.Config == nil {
		t.Fatal("expected dial 0 assigned")
	}
	dialVal := "75%"
	visProv.host.UpdateVisual(dial0.Config.Context, plugin.VisualPatch{
		Subtitle: &dialVal,
		Feedback: map[string]any{
			"value":     "75%",
			"indicator": map[string]any{"value": 75},
		},
	})
	drainUI()

	face := mw.surface.dials[0].face
	if face.value != "75%" {
		t.Fatalf("dial value = %q, want %q", face.value, "75%")
	}
	if !face.hasIndicator || face.indicatorPct != 75 {
		t.Fatalf("dial indicator = (%v, %v), want (true, 75)", face.hasIndicator, face.indicatorPct)
	}

	// Closing MainWindow must close any open Property Inspector windows.
	mw.Window().Close()
	piViewer.mu.Lock()
	closedCount := piViewer.closedCount
	piViewer.mu.Unlock()
	if closedCount < 1 {
		t.Fatalf("expected piViewer.CloseAll() invoked on window close, got closedCount=%d", closedCount)
	}
}

func TestMainWindowWebDeckSettingsAndHeaderBadge(t *testing.T) {
	eng, _, mw := newTestStudio(t)
	webSrv := webdeck.NewServer(eng, nil)
	t.Cleanup(func() {
		_ = webSrv.Close()
		drainUI()
	})

	mw.SetWebDeckController(webSrv)
	drainUI()

	if !mw.webBtn.Visible() || mw.webBtn.Text != "Web Deck: Off" {
		t.Fatalf("expected visible \"Web Deck: Off\" header badge, got visible=%v text=%q", mw.webBtn.Visible(), mw.webBtn.Text)
	}

	if err := webSrv.SaveConfig(webdeck.Config{
		Enabled:  true,
		Port:     0,
		BindMode: webdeck.BindLocalhost,
	}); err != nil {
		t.Fatalf("webSrv.SaveConfig() error = %v", err)
	}
	drainUI()

	st := webSrv.Status()
	wantBadge := "Web Deck: :" + strconv.Itoa(st.Port)
	if mw.webBtn.Text != wantBadge {
		t.Fatalf("header badge = %q, want %q", mw.webBtn.Text, wantBadge)
	}

	mw.ShowSettingsTab(settingsTabWeb)
	drainUI()

	openSt, err := webSrv.OpenPairingWindow(webdeck.DefaultPairingTTL)
	if err != nil || !openSt.PairingOpen || len(openSt.PIN) != 6 || openSt.HostFingerprint == "" {
		t.Fatalf("OpenPairingWindow() = (%+v, %v), want open window with 6-digit PIN & host fingerprint", openSt, err)
	}
	drainUI()

	qrImg, err := webSrv.QRImage(180)
	if err != nil || qrImg.Bounds().Dx() != 180 {
		t.Fatalf("QRImage(180) = (%#v, %v), want 180x180", qrImg, err)
	}

	mw.ShowControlTab()
	drainUI()

	// Verify incoming SPAKE2-verified pairing request opens and clears Studio's mutual confirmation modal.
	pendingSt := webSrv.Status()
	pendingSt.PendingPair = &webdeck.PendingPairInfo{
		AttemptID:         "att-ui-1",
		DeviceName:        "Pixel Companion",
		RemoteAddr:        "127.0.0.1",
		ClientFingerprint: "AAAA-BBBB-CCCC",
		SAS:               "482-915",
		ExpiresAt:         time.Now().Add(time.Minute),
	}
	mw.applyWebDeckStatus(pendingSt)
	drainUI()
	if mw.pairDialog == nil || mw.activePairAttemptID != "att-ui-1" || mw.pairApproveBtn == nil {
		t.Fatalf("expected active Studio pairing approval dialog, got dlg=%v id=%q btn=%v",
			mw.pairDialog, mw.activePairAttemptID, mw.pairApproveBtn)
	}
	pendingSt.PendingPair = nil
	mw.applyWebDeckStatus(pendingSt)
	drainUI()
	if mw.pairDialog != nil || mw.activePairAttemptID != "" {
		t.Fatalf("expected Studio pairing approval dialog cleared, got dlg=%v id=%q", mw.pairDialog, mw.activePairAttemptID)
	}

	webSrv.ClosePairingWindow()
	if err := webSrv.RevokeAllSessions(); err != nil {
		t.Fatalf("webSrv.RevokeAllSessions() error = %v", err)
	}

	if err := webSrv.Stop(); err != nil {
		t.Fatalf("webSrv.Stop() error = %v", err)
	}
	drainUI()
	if mw.webBtn.Text != "Web Deck: Off" {
		t.Fatalf("expected badge back to \"Web Deck: Off\" after Stop, got %q", mw.webBtn.Text)
	}
	drainUI()

	// Verify buildGridDimensionControls supports 5x2 presets, custom dimensions, and bounds validation.
	presetSel, colsEnt, rowsEnt, _, resolveGrid := buildGridDimensionControls(deck.DefaultGrid(), 2)
	presetSel.SetSelected("5×2 (Phone)")
	if colsEnt.Text != "5" || rowsEnt.Text != "2" {
		t.Fatalf("expected 5×2 preset to set entries 5x2, got %sx%s", colsEnt.Text, rowsEnt.Text)
	}
	colsEnt.SetText("7")
	rowsEnt.SetText("2")
	if presetSel.Selected != customGridPresetLabel {
		t.Fatalf("expected custom dimensions to select %q, got %q", customGridPresetLabel, presetSel.Selected)
	}
	if grid, dials, err := resolveGrid(); err != nil || grid != (deck.GridSize{Cols: 7, Rows: 2}) || dials != 2 {
		t.Fatalf("resolveGrid(7x2) = (%+v, %d, %v), want 7x2 / 2 / nil", grid, dials, err)
	}
	colsEnt.SetText("0")
	if _, _, err := resolveGrid(); err == nil {
		t.Fatal("expected resolveGrid(0x2) validation error")
	}
	colsEnt.SetText("20")
	if _, _, err := resolveGrid(); err == nil {
		t.Fatal("expected resolveGrid(20x2) validation error")
	}
}

func TestMainWindowWasmPluginReloadAndSettings(t *testing.T) {
	testApp := test.NewApp()
	t.Cleanup(func() {
		drainUI()
		testApp.Quit()
	})
	testApp.Settings().SetTheme(&StudioTheme{})

	tmp := t.TempDir()
	defaultDir := filepath.Join(tmp, "wasm_default")
	extraDir := filepath.Join(tmp, "wasm_extra")
	if err := os.MkdirAll(extraDir, 0o755); err != nil {
		t.Fatalf("MkdirAll extraDir: %v", err)
	}
	wasmPath := filepath.Join(extraDir, "pomodoro.wasm")

	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-o", wasmPath, ".")
	cmd.Dir = filepath.Join("..", "..", "examples", "wasm-pomodoro")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build wasm-pomodoro failed: %v\n%s", err, out)
	}

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core) error = %v", err)
	}
	wasmHost := wasmplugin.NewProvider(wasmplugin.Options{
		DefaultPluginsDir: defaultDir,
	})
	if err := reg.RegisterProvider(wasmHost); err != nil {
		t.Fatalf("RegisterProvider(wasmHost) error = %v", err)
	}

	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	t.Cleanup(func() {
		_ = wasmHost.Close()
		_ = eng.Close()
		drainUI()
	})
	if err := wasmHost.Start(); err != nil {
		t.Fatalf("wasmHost.Start() error = %v", err)
	}

	mw := NewMainWindow(testApp, eng)
	mw.SetWasmPluginController(wasmHost)
	drainUI()

	if mw.catalogButtons["com.poundcontrol.examples.pomodoro"] != nil {
		t.Fatal("expected pomodoro wasm action absent before adding extra search path")
	}

	if err := wasmHost.SaveHostConfig(wasmplugin.HostConfig{
		ExtraPaths: []string{extraDir},
	}); err != nil {
		t.Fatalf("SaveHostConfig() error = %v", err)
	}
	if err := mw.ReloadExternalPlugins(); err != nil {
		t.Fatalf("ReloadExternalPlugins() error = %v", err)
	}
	drainUI()
	expandAllCatalogCategories(mw)

	pomoBtn := mw.catalogButtons["com.poundcontrol.examples.pomodoro"]
	if pomoBtn == nil {
		t.Fatal("expected reloaded Action Catalog to include com.poundcontrol.examples.pomodoro")
	}

	test.Tap(pomoBtn)
	drainUI()

	for _, key := range []string{"label", "minutes", "seconds", "doneColor"} {
		if _, ok := mw.inspector.fields[key]; !ok {
			t.Fatalf("expected inspector field %q for pomodoro action, got %+v", key, mw.inspector.fields)
		}
	}
	if mw.inspector.accordion == nil {
		t.Fatal("expected collapsible accordion in inspector")
	}
	gotPomoSections, gotPomoOpen := accordionSnapshot(mw.inspector.accordion)
	wantPomoSections := []string{"General", "Timer", "Appearance", "Trigger", "Advanced"}
	wantPomoOpen := []bool{true, true, true, true, false}
	if !slices.Equal(gotPomoSections, wantPomoSections) || !slices.Equal(gotPomoOpen, wantPomoOpen) {
		t.Fatalf("pomodoro sections = (%v, %v), want (%v, %v)", gotPomoSections, gotPomoOpen, wantPomoSections, wantPomoOpen)
	}
	if _, isColorCtrl := mw.inspector.fields["doneColor"].control.(*colorFieldControl); !isColorCtrl {
		t.Fatalf("expected *colorFieldControl for pomodoro doneColor, got %T", mw.inspector.fields["doneColor"].control)
	}
	if mw.inspector.accentColorCtrl == nil {
		t.Fatal("expected accentColorCtrl on inspector")
	}
	mw.inspector.accentColorCtrl.SetValue("#FBBF24")
	test.Tap(mw.inspector.saveBtn)
	drainUI()

	if mw.inspector.triggerBtn == nil {
		t.Fatal("expected trigger button in inspector")
	}
	test.Tap(mw.inspector.triggerBtn)
	drainUI()

	tile00 := mw.surface.tiles["0,0"]
	if tile00 == nil {
		t.Fatal("expected tile widget for (0,0)")
	}
	if tile00.title != "Focus" {
		t.Fatalf("expected tile (0,0) title \"Focus\", got %q", tile00.title)
	}
	if tile00.subtitle == "" {
		t.Fatal("expected non-empty countdown subtitle on tile (0,0)")
	}
	if tile00.accentHex != "#FBBF24" {
		t.Fatalf("expected Pomodoro resting tile to keep user Accent Color #FBBF24, got %q", tile00.accentHex)
	}

	mw.ShowSettingsTab(settingsTabPlugins)
	drainUI()
	mw.ShowControlTab()
	drainUI()
}

func TestMainWindowMoveSwapCopyAcrossPagesAndProfiles(t *testing.T) {
	eng, _, mw := newTestStudio(t)
	mw.win.Resize(fyne.NewSize(1240, 760))
	drainUI()

	c00 := deck.Coordinates{Row: 0, Col: 0}
	c01 := deck.Coordinates{Row: 0, Col: 1}
	c02 := deck.Coordinates{Row: 0, Col: 2}
	c10 := deck.Coordinates{Row: 1, Col: 0}
	c11 := deck.Coordinates{Row: 1, Col: 1}

	// 1. Clickable Page Strip: starts with Page 1, "+" creates & switches to Page 2.
	if len(mw.pageButtons) != 1 || mw.pageButtons[0].Text != "Page 1" {
		t.Fatalf("unexpected initial page strip buttons: %d", len(mw.pageButtons))
	}
	if mw.pageAddBtn == nil {
		t.Fatal("expected non-nil pageAddBtn in page strip")
	}
	test.Tap(mw.pageAddBtn)
	drainUI()
	if snap := eng.Snapshot(); snap.PageCount != 2 || snap.PageIndex != 1 || len(mw.pageButtons) != 2 {
		t.Fatalf("expected Page 2 added & active, got count=%d idx=%d btns=%d", snap.PageCount, snap.PageIndex, len(mw.pageButtons))
	}
	test.Tap(mw.pageButtons[0])
	drainUI()
	if eng.Snapshot().PageIndex != 0 {
		t.Fatalf("expected Page 1 active after clicking page pill, got %d", eng.Snapshot().PageIndex)
	}

	// Assign customized actions on Page 1 (0,0) and (0,1).
	if _, err := eng.AssignKeypadAction(c00, core.ActionCounter); err != nil {
		t.Fatalf("AssignKeypadAction(c00) error = %v", err)
	}
	if err := eng.UpdateKeypadSlot(c00, "Alpha", "#38BDF8", nil); err != nil {
		t.Fatalf("UpdateKeypadSlot(c00) error = %v", err)
	}
	if _, err := eng.AssignKeypadAction(c01, core.ActionDelay); err != nil {
		t.Fatalf("AssignKeypadAction(c01) error = %v", err)
	}
	if err := eng.UpdateKeypadSlot(c01, "Beta", "#22C55E", nil); err != nil {
		t.Fatalf("UpdateKeypadSlot(c01) error = %v", err)
	}
	drainUI()

	// 2. Inspector Move + Cross-Page Pick-Target + Esc cancel + Auto-Swap + Undo.
	mw.SelectSlot(c00)
	drainUI()
	if mw.inspector.moveBtn.Disabled() || mw.inspector.copyBtn.Disabled() {
		t.Fatal("expected Move and Copy buttons enabled for assigned slot")
	}
	test.Tap(mw.inspector.moveBtn)
	drainUI()
	if mw.clipMode != clipMove || !mw.clipBanner.Visible() {
		t.Fatalf("expected clipMove active with visible banner, got mode=%v visible=%v", mw.clipMode, mw.clipBanner.Visible())
	}

	test.Tap(mw.pageButtons[1])
	drainUI()
	mw.handleKeyTap(c10)
	drainUI()
	if mw.clipMode != clipNone || mw.clipBanner.Visible() {
		t.Fatalf("expected Move mode cleared after placing on Page 2, got mode=%v", mw.clipMode)
	}
	if got := eng.Snapshot().Slots[c10.SlotKey()].Config; got == nil || got.Title != "Alpha" {
		t.Fatalf("expected Page 2 (1,0) to hold Alpha, got %+v", got)
	}

	// Start Move on Page 1 (0,1), verify bare Esc key cancels Move mode cleanly.
	test.Tap(mw.pageButtons[0])
	drainUI()
	if eng.Snapshot().Slots[c00.SlotKey()].Config != nil {
		t.Fatal("expected Page 1 (0,0) cleared after moving Alpha to Page 2")
	}
	mw.SelectSlot(c01)
	test.Tap(mw.inspector.moveBtn)
	drainUI()
	if mw.clipMode != clipMove {
		t.Fatal("expected clipMove before Esc")
	}
	mw.win.Canvas().OnTypedKey()(&fyne.KeyEvent{Name: fyne.KeyEscape})
	drainUI()
	if mw.clipMode != clipNone || mw.clipBanner.Visible() {
		t.Fatalf("expected bare Esc to cancel Move mode, got mode=%v", mw.clipMode)
	}

	// Move Page 1 (0,1) ("Beta") onto occupied Page 2 (1,0) ("Alpha") -> cross-page swap, then Undo.
	mw.StartMoveSelected()
	test.Tap(mw.pageButtons[1])
	drainUI()
	mw.handleKeyTap(c10)
	drainUI()
	if got := eng.Snapshot().Slots[c10.SlotKey()].Config; got == nil || got.Title != "Beta" {
		t.Fatalf("expected Page 2 (1,0) to hold Beta after swap, got %+v", got)
	}
	test.Tap(mw.pageButtons[0])
	drainUI()
	if got := eng.Snapshot().Slots[c01.SlotKey()].Config; got == nil || got.Title != "Alpha" {
		t.Fatalf("expected Page 1 (0,1) to hold Alpha after swap, got %+v", got)
	}
	mw.handleUndo()
	drainUI()
	if got := eng.Snapshot().Slots[c10.SlotKey()].Config; got == nil || got.Title != "Alpha" {
		t.Fatalf("expected Undo to restore Alpha at Page 2 (1,0), got %+v", got)
	}
	test.Tap(mw.pageButtons[0])
	drainUI()
	if got := eng.Snapshot().Slots[c01.SlotKey()].Config; got == nil || got.Title != "Beta" {
		t.Fatalf("expected Undo to restore Beta at Page 1 (0,1), got %+v", got)
	}
	test.Tap(mw.pageButtons[1])
	drainUI()

	// 3. Drag threshold guard (<10px ignored), tile->tile drag, and tile->pageAddBtn drop.
	// Force a fresh layout pass in headless test driver (NewMainWindow initialized at 1240x760).
	mw.win.Resize(fyne.NewSize(1280, 800))
	drainUI()
	tile10 := mw.surface.tiles[c10.SlotKey()]
	tile11 := mw.surface.tiles[c11.SlotKey()]
	if tile10 == nil || tile11 == nil {
		t.Fatal("expected tiles for (1,0) and (1,1)")
	}
	if tile11.Size().Width <= 0 || mw.pageAddBtn.Size().Width <= 0 {
		t.Fatalf("expected positive laid-out bounds, got tile11=%+v pageAddBtn=%+v", tile11.Size(), mw.pageAddBtn.Size())
	}
	tile10.Dragged(&fyne.DragEvent{
		Position: fyne.NewPos(10, 10),
		Dragged:  fyne.Delta{DX: 3, DY: 3},
	})
	if mw.dragActive {
		t.Fatal("expected sub-10px drag delta not to activate drag mode")
	}
	tile10.DragEnd()

	drv := fyne.CurrentApp().Driver()
	dstPos := drv.AbsolutePositionForObject(tile11).Add(fyne.NewPos(tile11.Size().Width/2, tile11.Size().Height/2))
	tile10.Dragged(&fyne.DragEvent{
		Position:         fyne.NewPos(12, 12),
		AbsolutePosition: dstPos,
		Dragged:          fyne.Delta{DX: 20, DY: 0},
	})
	if !mw.dragActive || !mw.hasHoverDropKey || mw.hoverDropKey != c11 {
		t.Fatalf("expected dragActive hovering (1,1), got active=%v hover=%v key=%+v", mw.dragActive, mw.hasHoverDropKey, mw.hoverDropKey)
	}
	tile10.DragEnd()
	drainUI()
	if mw.dragActive {
		t.Fatal("expected dragActive cleared after DragEnd")
	}
	if got := eng.Snapshot().Slots[c11.SlotKey()].Config; got == nil || got.Title != "Alpha" {
		t.Fatalf("expected drag drop to move Alpha to (1,1), got %+v", got)
	}

	addPos := drv.AbsolutePositionForObject(mw.pageAddBtn).Add(fyne.NewPos(mw.pageAddBtn.Size().Width/2, mw.pageAddBtn.Size().Height/2))
	mw.handleTileDragMove(c11, addPos)
	if !mw.dragActive || !mw.hoverAddPage {
		t.Fatalf("expected drag hover on '+' add page button, got active=%v hoverAdd=%v", mw.dragActive, mw.hoverAddPage)
	}
	mw.handleTileDragEnd(c11, addPos)
	drainUI()
	if snap := eng.Snapshot(); snap.PageCount != 3 || len(mw.pageButtons) != 3 {
		t.Fatalf("expected Page 3 created via drag onto '+', got PageCount=%d btns=%d", snap.PageCount, len(mw.pageButtons))
	}
	test.Tap(mw.pageButtons[2])
	drainUI()
	if got := eng.Snapshot().Slots[c00.SlotKey()].Config; got == nil || got.Title != "Alpha" {
		t.Fatalf("expected Page 3 (0,0) to hold Alpha after drop onto '+', got %+v", got)
	}

	// 4. Entry shortcut safety: Ctrl+C while Inspector Entry focused must NOT trigger slot Copy.
	mw.SelectSlot(c00)
	mw.inspector.titleEntry.SetText("Editable")
	mw.win.Canvas().Focus(mw.inspector.titleEntry)
	mw.shortcuts.TypedShortcut(&fyne.ShortcutCopy{})
	drainUI()
	if mw.clipMode != clipNone {
		t.Fatalf("expected focused entry Ctrl+C not to hijack Studio slot copy, got mode=%v", mw.clipMode)
	}
	mw.inspector.titleEntry.SetText("Alpha")
	mw.win.Canvas().Focus(nil)

	// 5. Cross-profile Copy/Paste (including Folder subtree cloning) + Dial Move/Swap.
	test.Tap(mw.pageButtons[0])
	drainUI()
	if _, err := eng.AssignKeypadAction(c02, core.ActionFolderOpen); err != nil {
		t.Fatalf("AssignKeypadAction(FolderOpen) error = %v", err)
	}
	if err := eng.PressKey(context.Background(), c02); err != nil {
		t.Fatalf("open folder error = %v", err)
	}
	origFolderID := eng.Snapshot().ActiveFolderID
	if _, err := eng.AssignKeypadAction(c01, core.ActionDelay); err != nil {
		t.Fatalf("AssignKeypadAction(folder child) error = %v", err)
	}
	if err := eng.UpdateKeypadSlot(c01, "Inner Delay", "", nil); err != nil {
		t.Fatalf("UpdateKeypadSlot(folder child) error = %v", err)
	}
	_ = eng.CloseFolder()
	drainUI()

	mw.SelectSlot(c02)
	mw.shortcuts.TypedShortcut(&fyne.ShortcutCopy{})
	drainUI()
	if mw.clipMode != clipCopy || mw.clipSlot == nil {
		t.Fatalf("expected clipCopy after Ctrl+C on folder slot, got mode=%v", mw.clipMode)
	}

	if _, err := eng.CreateProfile("Second", deck.GridSize{Cols: 3, Rows: 2}, 2); err != nil {
		t.Fatalf("CreateProfile(Second) error = %v", err)
	}
	drainUI()
	mw.SelectSlot(c00)
	mw.shortcuts.TypedShortcut(&fyne.ShortcutPaste{})
	drainUI()
	if mw.confirmDlg != nil {
		t.Fatal("expected no confirmation dialog when pasting onto empty slot")
	}

	pastedFolder := eng.Snapshot().Slots[c00.SlotKey()].Config
	if pastedFolder == nil || pastedFolder.ActionUUID != core.ActionFolderOpen {
		t.Fatalf("expected pasted FolderOpen at Profile 2 (0,0), got %+v", pastedFolder)
	}
	clonedFID, _ := pastedFolder.Settings["folderId"].(string)
	if clonedFID == "" || clonedFID == origFolderID {
		t.Fatalf("expected independent cloned folderId != %q, got %q", origFolderID, clonedFID)
	}
	if err := eng.PressKey(context.Background(), c00); err != nil {
		t.Fatalf("open pasted folder error = %v", err)
	}
	drainUI()
	if inner := eng.Snapshot().Slots[c01.SlotKey()].Config; inner == nil || inner.Title != "Inner Delay" {
		t.Fatalf("expected Inner Delay inside cloned folder at (0,1), got %+v", inner)
	}
	_ = eng.CloseFolder()
	drainUI()

	// Pasting onto an occupied slot prompts confirmation: Dismiss keeps existing, Confirm replaces (and Undo restores).
	if _, err := eng.AssignKeypadAction(c01, core.ActionCounter); err != nil {
		t.Fatalf("AssignKeypadAction(c01) error = %v", err)
	}
	if err := eng.UpdateKeypadSlot(c01, "KeepMe", "", nil); err != nil {
		t.Fatalf("UpdateKeypadSlot(c01) error = %v", err)
	}
	drainUI()
	mw.SelectSlot(c01)
	mw.shortcuts.TypedShortcut(&fyne.ShortcutPaste{})
	drainUI()
	if mw.confirmDlg == nil {
		t.Fatal("expected overwrite confirmation dialog when pasting onto occupied slot")
	}
	if got := eng.Snapshot().Slots[c01.SlotKey()].Config; got == nil || got.Title != "KeepMe" {
		t.Fatalf("expected KeepMe preserved before confirming paste, got %+v", got)
	}
	mw.confirmDlg.Dismiss()
	drainUI()
	if mw.confirmDlg != nil {
		t.Fatal("expected confirmDlg cleared after Dismiss")
	}
	if got := eng.Snapshot().Slots[c01.SlotKey()].Config; got == nil || got.Title != "KeepMe" {
		t.Fatalf("expected Dismiss to preserve KeepMe, got %+v", got)
	}

	mw.shortcuts.TypedShortcut(&fyne.ShortcutPaste{})
	drainUI()
	if mw.confirmDlg == nil {
		t.Fatal("expected overwrite confirmation dialog on second paste attempt")
	}
	mw.confirmDlg.Confirm()
	drainUI()
	if mw.confirmDlg != nil {
		t.Fatal("expected confirmDlg cleared after Confirm")
	}
	if got := eng.Snapshot().Slots[c01.SlotKey()].Config; got == nil || got.ActionUUID != core.ActionFolderOpen {
		t.Fatalf("expected Confirm to replace (0,1) with FolderOpen, got %+v", got)
	}
	mw.handleUndo()
	drainUI()
	if got := eng.Snapshot().Slots[c01.SlotKey()].Config; got == nil || got.Title != "KeepMe" {
		t.Fatalf("expected Undo after confirmed paste to restore KeepMe, got %+v", got)
	}

	mw.ClearClipboard()

	// Dial Move / Swap in Profile 2 (2 dials).
	if _, err := eng.AssignDialAction(0, core.ActionCounter); err != nil {
		t.Fatalf("AssignDialAction(0) error = %v", err)
	}
	if err := eng.UpdateDialSlot(0, "Dial Zero", "", nil); err != nil {
		t.Fatalf("UpdateDialSlot(0) error = %v", err)
	}
	if _, err := eng.AssignDialAction(1, core.ActionCounter); err != nil {
		t.Fatalf("AssignDialAction(1) error = %v", err)
	}
	if err := eng.UpdateDialSlot(1, "Dial One", "", nil); err != nil {
		t.Fatalf("UpdateDialSlot(1) error = %v", err)
	}
	drainUI()

	mw.SelectDial(0)
	mw.StartMoveSelected()
	mw.handleDialTap(1)
	drainUI()
	dials := eng.Snapshot().DialSlots
	if dials[0].Config == nil || dials[0].Config.Title != "Dial One" || dials[1].Config == nil || dials[1].Config.Title != "Dial Zero" {
		t.Fatalf("expected swapped dials, got d0=%+v d1=%+v", dials[0].Config, dials[1].Config)
	}
}

type widgetTestProvider struct{}

func (p *widgetTestProvider) Kind() plugin.ProviderKind { return plugin.ProviderWasm }
func (p *widgetTestProvider) Name() string              { return "Widget Test Provider" }

func (p *widgetTestProvider) Manifests() []plugin.Manifest {
	return []plugin.Manifest{{
		UUID:     "com.test.ui.widgets",
		Name:     "Widget Test",
		Version:  "1.0.0",
		Provider: plugin.ProviderWasm,
		Actions:  p.Actions(),
	}}
}

func (p *widgetTestProvider) Actions() []plugin.ActionDescriptor {
	return []plugin.ActionDescriptor{{
		UUID:        "test.ui.widgets",
		PluginUUID:  "com.test.ui.widgets",
		Name:        "All Schema Widgets",
		Category:    "Test",
		Controllers: []deck.ControllerType{deck.ControllerKeypad},
		Provider:    plugin.ProviderWasm,
		SettingsSchema: []plugin.SettingField{
			{Key: "tint", Label: "Tint Color", Type: plugin.FieldColor, Default: "#38BDF8"},
			{Key: "badge", Label: "Badge Image", Type: plugin.FieldImage},
			{Key: "script", Label: "Target File", Type: plugin.FieldFile},
		},
	}}
}

func (p *widgetTestProvider) BindHost(plugin.HostAPI)                  {}
func (p *widgetTestProvider) Dispatch(context.Context, plugin.ActionEvent) error { return nil }
func (p *widgetTestProvider) Close() error                             { return nil }

func TestMainWindowCustomPaletteBackgroundsAndSchemaWidgets(t *testing.T) {
	drainUI()
	testApp := test.NewApp()
	t.Cleanup(func() {
		drainUI()
		testApp.Quit()
	})
	testApp.Settings().SetTheme(&StudioTheme{})

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core) error = %v", err)
	}
	if err := reg.RegisterProvider(&widgetTestProvider{}); err != nil {
		t.Fatalf("RegisterProvider(widgetTestProvider) error = %v", err)
	}
	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	t.Cleanup(func() {
		_ = eng.Close()
		drainUI()
	})

	cfgDir := t.TempDir()
	mw := NewMainWindow(testApp, eng)
	mw.SetConfigPath(filepath.Join(cfgDir, "config.json"))
	drainUI()
	expandAllCatalogCategories(mw)

	btn := mw.catalogButtons["test.ui.widgets"]
	if btn == nil {
		t.Fatal("expected test.ui.widgets in Action Catalog")
	}
	test.Tap(btn)
	drainUI()

	tintCtrl, okTint := mw.inspector.fields["tint"].control.(*colorFieldControl)
	if !okTint || tintCtrl == nil {
		t.Fatalf("expected *colorFieldControl for FieldColor, got %T", mw.inspector.fields["tint"].control)
	}
	if _, okImg := mw.inspector.fields["badge"].control.(*imageFieldControl); !okImg {
		t.Fatalf("expected *imageFieldControl for FieldImage, got %T", mw.inspector.fields["badge"].control)
	}
	if _, okFile := mw.inspector.fields["script"].control.(*fileFieldControl); !okFile {
		t.Fatalf("expected *fileFieldControl for FieldFile, got %T", mw.inspector.fields["script"].control)
	}

	// Live palette update adds swatch chip without clobbering unsaved title edits.
	mw.inspector.titleEntry.SetText("Unsaved Title")
	origCount := len(mw.inspector.accentColorCtrl.swatchBtns)
	if err := eng.AddColorSwatch("Mint", "#10B981"); err != nil {
		t.Fatalf("AddColorSwatch() error = %v", err)
	}
	drainUI()
	if gotCount := len(mw.inspector.accentColorCtrl.swatchBtns); gotCount != origCount+1 {
		t.Fatalf("expected swatch button count %d, got %d", origCount+1, gotCount)
	}
	if mw.inspector.titleEntry.Text != "Unsaved Title" {
		t.Fatalf("expected unsaved titleEntry preserved on palette refresh, got %q", mw.inspector.titleEntry.Text)
	}

	// Solid bright background color + custom schema color save -> contrast text stays dark on bright Amber.
	mw.inspector.bgColorCtrl.SetValue("#FBBF24")
	tintCtrl.SetValue("14b8a6")
	test.Tap(mw.inspector.saveBtn)
	drainUI()

	tile00 := mw.surface.tiles["0,0"]
	if tile00 == nil || tile00.bgColorHex != "#FBBF24" {
		t.Fatalf("expected tile (0,0) bgColorHex #FBBF24, got %+v", tile00)
	}
	if gotContrast := contrastTextColor(parseHexColor("#FBBF24", ColorDarkCharcoal)); gotContrast != ColorObsidianSlate {
		t.Fatalf("expected dark contrast text for #FBBF24, got %+v", gotContrast)
	}
	savedSlot := eng.Snapshot().Slots["0,0"].Config
	if savedSlot == nil || savedSlot.Settings["tint"] != "#14B8A6" {
		t.Fatalf("expected normalized tint #14B8A6 in saved settings, got %+v", savedSlot)
	}

	// Import a rectangular PNG (12x8) as Background Image + enable Hide Title.
	srcPNG := filepath.Join(cfgDir, "bg-source.png")
	rectImg := image.NewRGBA(image.Rect(0, 0, 12, 8))
	for y := range 8 {
		for x := range 12 {
			rectImg.SetRGBA(x, y, color.RGBA{R: 56, G: 189, B: 248, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, rectImg); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}
	if err := os.WriteFile(srcPNG, pngBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile(srcPNG) error = %v", err)
	}

	if err := mw.inspector.bgImageCtrl.ImportFile(srcPNG); err != nil {
		t.Fatalf("bgImageCtrl.ImportFile() error = %v", err)
	}
	mw.inspector.hideTitleCheck.SetChecked(true)
	test.Tap(mw.inspector.saveBtn)
	drainUI()

	assetsDir := filepath.Join(cfgDir, "assets")
	if !strings.HasPrefix(tile00.bgImageURI, assetsDir) {
		t.Fatalf("expected imported background image inside %q, got %q", assetsDir, tile00.bgImageURI)
	}
	if tile00.decodedBgImg == nil || tile00.decodedBgImg.Bounds().Dx() != 8 || tile00.decodedBgImg.Bounds().Dy() != 8 {
		t.Fatalf("expected 8x8 square-cropped background image, got %+v", tile00.decodedBgImg)
	}
	if tile00.title != "" {
		t.Fatalf("expected HideTitle to blank tile title, got %q", tile00.title)
	}

	// Open General Settings tab containing Custom Color Palette manager & return cleanly.
	mw.ShowSettingsTab(settingsTabGeneral)
	drainUI()
	mw.ShowControlTab()
	drainUI()
}

type sectionTestProvider struct{}

func (p *sectionTestProvider) Kind() plugin.ProviderKind { return plugin.ProviderWasm }
func (p *sectionTestProvider) Name() string              { return "Section Test Provider" }
func (p *sectionTestProvider) Manifests() []plugin.Manifest {
	return []plugin.Manifest{{
		UUID:     "com.test.ui.sections",
		Name:     "Section Test",
		Version:  "1.0.0",
		Provider: plugin.ProviderWasm,
		Actions:  p.Actions(),
	}}
}

func (p *sectionTestProvider) Actions() []plugin.ActionDescriptor {
	return []plugin.ActionDescriptor{{
		UUID:        "test.ui.sections",
		PluginUUID:  "com.test.ui.sections",
		Name:        "Grouped Sections Action",
		Category:    "Test",
		Controllers: []deck.ControllerType{deck.ControllerKeypad},
		Provider:    plugin.ProviderWasm,
		SettingsSchema: []plugin.SettingField{
			{Key: "rawColor", Label: "Raw Color", Type: plugin.FieldColor, Default: "#EF4444"},
			{Key: "warnAt", Label: "Warn At", Type: plugin.FieldNumber, Section: "Thresholds", Default: 75},
			{Key: "critAt", Label: "Critical At", Type: plugin.FieldNumber, Section: "thresholds", Default: 90},
			{Key: "activeColor", Label: "Active Color", Type: plugin.FieldColor, Section: "appearance", Default: "#22C55E"},
			{Key: "repeatMs", Label: "Repeat Interval (ms)", Type: plugin.FieldNumber, Section: "Trigger", Default: 250},
			{Key: "debug", Label: "Debug Logging", Type: plugin.FieldBool, Section: "Advanced", Default: false},
		},
	}}
}

func (p *sectionTestProvider) BindHost(plugin.HostAPI)                  {}
func (p *sectionTestProvider) Dispatch(context.Context, plugin.ActionEvent) error { return nil }
func (p *sectionTestProvider) Close() error                             { return nil }

func canvasContains(root, target fyne.CanvasObject) bool {
	if root == nil || target == nil {
		return false
	}
	if root == target {
		return true
	}
	if c, ok := root.(*fyne.Container); ok {
		for _, child := range c.Objects {
			if canvasContains(child, target) {
				return true
			}
		}
	}
	return false
}

func accordionSnapshot(acc *widget.Accordion) ([]string, []bool) {
	if acc == nil {
		return nil, nil
	}
	titles := make([]string, len(acc.Items))
	opens := make([]bool, len(acc.Items))
	for i, item := range acc.Items {
		titles[i] = item.Title
		opens[i] = item.Open
	}
	return titles, opens
}

func TestMainWindowInspectorSectionGroupingAndPersistence(t *testing.T) {
	drainUI()
	testApp := test.NewApp()
	t.Cleanup(func() {
		drainUI()
		testApp.Quit()
	})
	testApp.Settings().SetTheme(&StudioTheme{})

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core) error = %v", err)
	}
	if err := reg.RegisterProvider(&sectionTestProvider{}); err != nil {
		t.Fatalf("RegisterProvider(sectionTestProvider) error = %v", err)
	}
	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	t.Cleanup(func() {
		_ = eng.Close()
		drainUI()
	})

	mw := NewMainWindow(testApp, eng)
	drainUI()
	expandAllCatalogCategories(mw)

	c00 := deck.Coordinates{Row: 0, Col: 0}
	c01 := deck.Coordinates{Row: 0, Col: 1}
	c02 := deck.Coordinates{Row: 0, Col: 2}

	mw.SelectSlot(c00)
	drainUI()
	btn := mw.catalogButtons["test.ui.sections"]
	if btn == nil {
		t.Fatal("expected test.ui.sections in Action Catalog")
	}
	test.Tap(btn)
	drainUI()

	titles, opens := accordionSnapshot(mw.inspector.accordion)
	wantTitles := []string{"General", "Thresholds", "Appearance", "Trigger", "Advanced"}
	wantOpens := []bool{true, true, true, true, false}
	if !slices.Equal(titles, wantTitles) || !slices.Equal(opens, wantOpens) {
		t.Fatalf("initial sections = (%v, %v), want (%v, %v)", titles, opens, wantTitles, wantOpens)
	}

	// Verify explicit opt-in placement across sections.
	itemByTitle := make(map[string]*widget.AccordionItem, len(mw.inspector.accordion.Items))
	for _, item := range mw.inspector.accordion.Items {
		itemByTitle[item.Title] = item
	}
	if !canvasContains(itemByTitle["General"].Detail, mw.inspector.fields["rawColor"].widget) {
		t.Fatal("expected uncategorized FieldColor rawColor to remain in General")
	}
	if canvasContains(itemByTitle["Appearance"].Detail, mw.inspector.fields["rawColor"].widget) {
		t.Fatal("expected uncategorized FieldColor rawColor NOT to auto-move to Appearance")
	}
	if !canvasContains(itemByTitle["Thresholds"].Detail, mw.inspector.fields["warnAt"].widget) ||
		!canvasContains(itemByTitle["Thresholds"].Detail, mw.inspector.fields["critAt"].widget) {
		t.Fatal("expected warnAt and critAt merged case-insensitively into Thresholds section")
	}
	if !canvasContains(itemByTitle["Appearance"].Detail, mw.inspector.fields["activeColor"].widget) {
		t.Fatal("expected activeColor in Appearance section")
	}
	if !canvasContains(itemByTitle["Trigger"].Detail, mw.inspector.fields["repeatMs"].widget) {
		t.Fatal("expected repeatMs in Trigger section")
	}
	if !canvasContains(itemByTitle["Advanced"].Detail, mw.inspector.fields["debug"].widget) {
		t.Fatal("expected debug in Advanced section")
	}

	// Toggle section open state, switch away (empty slot -> another action -> back), and verify state persists.
	mw.inspector.accordion.Close(2) // Collapse Appearance
	mw.inspector.accordion.Open(4)  // Expand Advanced

	mw.SelectSlot(c02) // Empty slot -> clearForm saves state
	drainUI()

	mw.SelectSlot(c01)
	drainUI()
	counterBtn := mw.catalogButtons[core.ActionCounter]
	if counterBtn == nil {
		t.Fatal("expected Counter action in catalog")
	}
	test.Tap(counterBtn)
	drainUI()

	cTitles, cOpens := accordionSnapshot(mw.inspector.accordion)
	wantCounterTitles := []string{"General", "Appearance", "Trigger"} // No Advanced fields -> omitted
	wantCounterOpens := []bool{true, false, true}
	if !slices.Equal(cTitles, wantCounterTitles) || !slices.Equal(cOpens, wantCounterOpens) {
		t.Fatalf("counter keypad sections = (%v, %v), want (%v, %v)", cTitles, cOpens, wantCounterTitles, wantCounterOpens)
	}

	mw.SelectSlot(c00)
	drainUI()
	_, backOpens := accordionSnapshot(mw.inspector.accordion)
	wantBackOpens := []bool{true, true, false, true, true}
	if !slices.Equal(backOpens, wantBackOpens) {
		t.Fatalf("persisted section open state = %v, want %v", backOpens, wantBackOpens)
	}

	// Saving while Appearance is collapsed must still collect and persist Appearance controls/fields.
	activeCtrl := mw.inspector.fields["activeColor"].control.(*colorFieldControl)
	activeCtrl.SetValue("#A855F7")
	mw.inspector.bgColorCtrl.SetValue("#1E293B")
	test.Tap(mw.inspector.saveBtn)
	drainUI()

	saved00 := eng.Snapshot().Slots["0,0"].Config
	if saved00 == nil || saved00.BackgroundColor != "#1E293B" || saved00.Settings["activeColor"] != "#A855F7" {
		t.Fatalf("expected collapsed Appearance controls saved cleanly, got %+v", saved00)
	}

	// Counter assigned to an Encoder dial without Trigger/Advanced omits both Trigger and Advanced sections.
	if _, err := eng.CreateProfile("Dial Sections", deck.GridSize{Cols: 3, Rows: 2}, 2); err != nil {
		t.Fatalf("CreateProfile() error = %v", err)
	}
	drainUI()
	mw.SelectDial(0)
	drainUI()
	test.Tap(mw.catalogButtons[core.ActionCounter])
	drainUI()

	dTitles, _ := accordionSnapshot(mw.inspector.accordion)
	wantDialTitles := []string{"General", "Appearance"}
	if !slices.Equal(dTitles, wantDialTitles) {
		t.Fatalf("counter dial sections = %v, want %v", dTitles, wantDialTitles)
	}
}

func TestActionCatalogFoldingIconsAndSearch(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core) error = %v", err)
	}
	if err := reg.RegisterProvider(apps.New(&fakeAppsDriver{})); err != nil {
		t.Fatalf("RegisterProvider(apps) error = %v", err)
	}

	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	defer func() { _ = eng.Close() }()

	mw := NewMainWindow(a, eng)

	// Verify category headers and action buttons have icons.
	if len(mw.catalogGroupHeaders) == 0 {
		t.Fatal("expected collapsible category headers in Action Catalog")
	}
	var coreCat string
	for _, act := range reg.Actions() {
		if act.UUID == core.ActionFolderOpen {
			coreCat = act.Category
			break
		}
	}
	if coreCat == "" {
		coreCat = "General"
	}
	hdr := mw.catalogGroupHeaders[coreCat]
	if hdr == nil {
		t.Fatalf("expected header button for category %q", coreCat)
	}
	// Action Catalog starts with all categories collapsed by default.
	if len(mw.catalogButtons) != 0 {
		t.Fatalf("expected all categories collapsed on startup, found %d visible action buttons", len(mw.catalogButtons))
	}
	for cat, h := range mw.catalogGroupHeaders {
		if h == nil || !strings.HasPrefix(h.Text, "▸ ") {
			t.Fatalf("expected collapsed startup header for %q, got %+v", cat, h)
		}
	}
	if hdr.Icon == nil {
		t.Fatalf("expected header icon for category %q", coreCat)
	}

	// Tap header to expand the category -> its actions appear in catalogButtons with icons.
	test.Tap(hdr)
	if !mw.catalogExpanded[coreCat] {
		t.Fatalf("expected category %q to be expanded after tap", coreCat)
	}
	expandedHdr := mw.catalogGroupHeaders[coreCat]
	if expandedHdr == nil || expandedHdr.Icon == nil || !strings.HasPrefix(expandedHdr.Text, "▾ ") {
		t.Fatalf("expected expanded header with icon, got %+v", expandedHdr)
	}
	folderBtn := mw.catalogButtons[core.ActionFolderOpen]
	if folderBtn == nil || folderBtn.Icon == nil {
		t.Fatalf("expected folder action button with icon, got %+v", folderBtn)
	}

	// Tap header again to fold the category -> its actions disappear from catalogButtons.
	test.Tap(expandedHdr)
	if mw.catalogExpanded[coreCat] {
		t.Fatalf("expected category %q to be collapsed after second tap", coreCat)
	}
	if _, visible := mw.catalogButtons[core.ActionFolderOpen]; visible {
		t.Fatal("expected folder action to be hidden while its category is folded")
	}
	if collapsedHdr := mw.catalogGroupHeaders[coreCat]; collapsedHdr == nil || !strings.HasPrefix(collapsedHdr.Text, "▸ ") {
		t.Fatalf("expected collapsed chevron header, got %+v", collapsedHdr)
	}

	// Search by category name -> auto-expands folded category and shows all its actions.
	mw.catalogSearch.SetText(strings.ToLower(coreCat))
	if _, visible := mw.catalogButtons[core.ActionFolderOpen]; !visible {
		t.Fatalf("expected folder action visible when searching by category %q", coreCat)
	}
	if _, visible := mw.catalogButtons[core.ActionCounter]; !visible {
		t.Fatalf("expected counter action visible when searching by category %q", coreCat)
	}

	// Search by action name -> filters down to matching action only.
	mw.catalogSearch.SetText("counter")
	if _, visible := mw.catalogButtons[core.ActionCounter]; !visible {
		t.Fatal("expected Counter action visible when searching 'counter'")
	}
	if _, visible := mw.catalogButtons[core.ActionFolderOpen]; visible {
		t.Fatal("expected Folder action filtered out when searching 'counter'")
	}

	// Clearing search restores the user's previous collapsed fold state.
	test.Tap(mw.catalogClearBtn)
	if mw.catalogSearch.Text != "" {
		t.Fatalf("expected search text cleared, got %q", mw.catalogSearch.Text)
	}
	if _, visible := mw.catalogButtons[core.ActionFolderOpen]; visible {
		t.Fatal("expected folded state to be restored after clearing search")
	}
}

func TestSettingsPluginsOpenActionDiagnosticsAndMarketplace(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()

	root := t.TempDir()
	defaultDir := filepath.Join(root, "plugins")
	if err := os.MkdirAll(defaultDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}

	// Place an encrypted Elgato bundle to verify diagnostic reporting in Settings -> Plugins.
	encDir := filepath.Join(defaultDir, "com.elgato.locked.sdPlugin")
	if err := os.MkdirAll(encDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(encDir) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(encDir, "manifest.json"), []byte("ELGATO\x01\x00locked"), 0o600); err != nil {
		t.Fatalf("WriteFile(encrypted) error = %v", err)
	}

	// Build an in-memory .streamDeckPlugin archive served by a mock OpenAction Marketplace server.
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	addZipFile := func(name, content string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create(%q) error = %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip.Write(%q) error = %v", name, err)
		}
	}
	addZipFile("com.example.uiinstall.sdPlugin/manifest.json", `{
		"SDKVersion": 2,
		"UUID": "com.example.uiinstall",
		"Name": "UI Market Plugin",
		"Version": "1.0.0",
		"Category": "UI Market",
		"CodePath": "bin/plugin.js",
		"Actions": [{"UUID": "com.example.uiinstall.ping", "Name": "UI Ping"}]
	}`)
	addZipFile("com.example.uiinstall.sdPlugin/bin/plugin.js", "// ok")
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close() error = %v", err)
	}
	archiveBytes := zipBuf.Bytes()

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalogue.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"com.example.uiinstall": map[string]any{
					"name":         "UI Market Plugin",
					"author":       "Tester",
					"description":  "Installed from UI test",
					"version":      "1.0.0",
					"download_url": srvURL + "/dl/uiinstall.streamDeckPlugin",
				},
			})
		case "/dl/uiinstall.streamDeckPlugin":
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core) error = %v", err)
	}
	sdProv := sdplugin.NewProvider(sdplugin.Options{
		DefaultPluginsDir: defaultDir,
	})
	if err := reg.RegisterProvider(sdProv); err != nil {
		t.Fatalf("RegisterProvider(sdplugin) error = %v", err)
	}

	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	defer func() { _ = eng.Close() }()
	defer func() { _ = sdProv.Close() }()

	if err := sdProv.Start(); err != nil {
		t.Fatalf("sdProv.Start() error = %v", err)
	}

	client := &sdplugin.CatalogueClient{
		CatalogueURL:     srv.URL + "/catalogue.json",
		GitHubAPIBaseURL: srv.URL,
		HTTPClient:       srv.Client(),
	}

	mw := NewMainWindow(a, eng)
	mw.SetSDPluginController(sdProv)
	mw.SetCatalogueClient(client)

	// Switch to Plugins tab and verify encrypted diagnostic + ScanOpenDeck checkbox exist.
	mw.ShowSettingsTab(settingsTabPlugins)
	if mw.mainTabs.SelectedIndex() != mainTabPlugins {
		t.Fatalf("expected Plugins tab selected, got %d", mw.mainTabs.SelectedIndex())
	}

	var foundDRMDiag bool
	var openDeckCheck *widget.Check
	var walk func(obj fyne.CanvasObject)
	walk = func(obj fyne.CanvasObject) {
		if obj == nil {
			return
		}
		if lbl, ok := obj.(*widget.Label); ok && strings.Contains(lbl.Text, "DRM") {
			foundDRMDiag = true
		}
		if ch, ok := obj.(*widget.Check); ok && strings.Contains(ch.Text, "OpenDeck") {
			openDeckCheck = ch
		}
		if c, ok := obj.(*fyne.Container); ok {
			for _, child := range c.Objects {
				walk(child)
			}
		}
		if sc, ok := obj.(*container.Scroll); ok {
			walk(sc.Content)
		}
		if tabs, ok := obj.(*container.AppTabs); ok {
			for _, item := range tabs.Items {
				walk(item.Content)
			}
		}
		if w, ok := obj.(fyne.Widget); ok {
			if r := test.WidgetRenderer(w); r != nil {
				for _, child := range r.Objects() {
					if child != obj {
						walk(child)
					}
				}
			}
		}
	}
	walk(mw.pluginsTabItem.Content)
	if !foundDRMDiag {
		t.Fatal("expected encrypted Elgato DRM diagnostic label in Settings -> Plugins")
	}
	if openDeckCheck == nil {
		t.Fatal("expected Scan OpenDeck checkbox in Settings -> Plugins")
	}
	openDeckCheck.SetChecked(true)
	if !sdProv.HostConfig().ScanOpenDeck {
		t.Fatal("expected ScanOpenDeck to persist when checked")
	}

	// Verify Marketplace install + ReloadExternalPlugins brings the new action into the catalog.
	entries, err := client.Fetch(context.Background(), true)
	if err != nil || len(entries) != 1 {
		t.Fatalf("client.Fetch() = (%d, %v)", len(entries), err)
	}
	if _, err := sdProv.InstallFromCatalogue(context.Background(), client, entries[0], nil); err != nil {
		t.Fatalf("InstallFromCatalogue() error = %v", err)
	}
	if err := mw.ReloadExternalPlugins(); err != nil {
		t.Fatalf("ReloadExternalPlugins() error = %v", err)
	}
	expandAllCatalogCategories(mw)
	if _, ok := mw.catalogButtons["com.example.uiinstall.ping"]; !ok {
		t.Fatal("expected newly installed OpenAction Marketplace action in Action Catalog")
	}
}

func TestPageStripDeleteWithConfirmation(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core) error = %v", err)
	}
	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	defer func() { _ = eng.Close() }()

	mw := NewMainWindow(a, eng)

	// With only 1 page, delete button must be disabled.
	if mw.pageDeleteBtn == nil || !mw.pageDeleteBtn.Disabled() {
		t.Fatal("expected pageDeleteBtn disabled when only 1 page exists")
	}

	// Add a second page -> delete button becomes enabled.
	test.Tap(mw.pageAddBtn)
	drainUI()
	if eng.Snapshot().PageCount != 2 {
		t.Fatalf("expected 2 pages after tapping pageAddBtn, got %d", eng.Snapshot().PageCount)
	}
	if mw.pageDeleteBtn == nil || mw.pageDeleteBtn.Disabled() {
		t.Fatal("expected pageDeleteBtn enabled when 2 pages exist")
	}

	// Switch to Page 2 and tap delete -> confirmation dialog opens.
	test.Tap(mw.pageButtons[1])
	drainUI()
	test.Tap(mw.pageDeleteBtn)
	drainUI()
	if mw.confirmDlg == nil {
		t.Fatal("expected confirmation dialog before deleting page")
	}

	// Dismissing confirmation keeps both pages intact.
	mw.confirmDlg.Dismiss()
	drainUI()
	if eng.Snapshot().PageCount != 2 {
		t.Fatalf("expected 2 pages after dismissing delete confirmation, got %d", eng.Snapshot().PageCount)
	}

	// Confirming deletes Page 2 and disables pageDeleteBtn again.
	test.Tap(mw.pageDeleteBtn)
	drainUI()
	if mw.confirmDlg == nil {
		t.Fatal("expected confirmation dialog on second delete tap")
	}
	mw.confirmDlg.Confirm()
	drainUI()
	if eng.Snapshot().PageCount != 1 {
		t.Fatalf("expected 1 page after confirming delete, got %d", eng.Snapshot().PageCount)
	}
	if mw.pageDeleteBtn == nil || !mw.pageDeleteBtn.Disabled() {
		t.Fatal("expected pageDeleteBtn disabled again after returning to 1 page")
	}
}

type fakeConfigurablePluginProvider struct {
	mu           sync.Mutex
	manifest     plugin.Manifest
	lastNotified map[string]any
}

func (f *fakeConfigurablePluginProvider) Kind() plugin.ProviderKind        { return plugin.ProviderWasm }
func (f *fakeConfigurablePluginProvider) Name() string                     { return f.manifest.Name }
func (f *fakeConfigurablePluginProvider) Manifests() []plugin.Manifest     { return []plugin.Manifest{f.manifest} }
func (f *fakeConfigurablePluginProvider) Actions() []plugin.ActionDescriptor { return f.manifest.Actions }
func (f *fakeConfigurablePluginProvider) BindHost(plugin.HostAPI)          {}
func (f *fakeConfigurablePluginProvider) Dispatch(context.Context, plugin.ActionEvent) error {
	return nil
}
func (f *fakeConfigurablePluginProvider) Close() error { return nil }
func (f *fakeConfigurablePluginProvider) OnGlobalSettingsChanged(_ context.Context, _ string, settings map[string]any) error {
	f.mu.Lock()
	f.lastNotified = settings
	f.mu.Unlock()
	return nil
}

func TestActionCatalogGearIconsAndPluginConfigTabs(t *testing.T) {
	eng, _, mw := newTestStudio(t)
	memSecrets := secrets.NewMemoryStore()
	eng.SetSecretStore(memSecrets)

	const twitchUUID = "com.test.wasm.twitch"
	twitchProv := &fakeConfigurablePluginProvider{
		manifest: plugin.Manifest{
			UUID:        twitchUUID,
			Name:        "Twitch",
			Version:     "1.2.0",
			Author:      "Tester",
			Description: "Twitch stream controls",
			Provider:    plugin.ProviderWasm,
			GlobalSettingsSchema: []plugin.SettingField{
				{Key: "defaultChannel", Label: "Default Channel", Type: plugin.FieldText, Default: "lobby"},
				{Key: "oauthToken", Label: "OAuth Token", Type: plugin.FieldPassword},
				{Key: "autoReconnect", Label: "Auto Reconnect", Type: plugin.FieldBool, Section: plugin.SectionAdvanced, Default: true},
			},
			Actions: []plugin.ActionDescriptor{
				{UUID: twitchUUID + ".marker", PluginUUID: twitchUUID, Name: "Create Marker", Category: "Twitch"},
			},
		},
	}
	if err := eng.Registry().RegisterProvider(twitchProv); err != nil {
		t.Fatalf("RegisterProvider(twitch) error = %v", err)
	}
	mw.RefreshActionCatalog()

	// Core Navigation has no GlobalSettingsSchema -> no gear button.
	if _, hasCoreGear := mw.catalogConfigButtons["Core Navigation"]; hasCoreGear {
		t.Fatal("expected Core Navigation to have no gear button")
	}

	// OBS Studio has a gear button that jumps to Settings -> OBS Studio.
	obsGear, ok := mw.catalogConfigButtons["OBS Studio"]
	if !ok {
		t.Fatal("expected gear button for OBS Studio category")
	}
	test.Tap(obsGear)
	if mw.mainTabs.SelectedIndex() != mainTabSettings {
		t.Fatalf("expected Settings tab active after OBS gear tap, got %d", mw.mainTabs.SelectedIndex())
	}
	if mw.settingsTabs.SelectedIndex() != settingsSubTabOBS {
		t.Fatalf("expected OBS Studio settings sub-tab selected, got %d", mw.settingsTabs.SelectedIndex())
	}

	// App & System Control has a gear button that jumps to its Settings sub-tab.
	appsGear, ok := mw.catalogConfigButtons["App & System Control"]
	if !ok {
		t.Fatal("expected gear button for App & System Control category")
	}
	test.Tap(appsGear)
	if gotIdx, wantIdx := mw.settingsTabs.SelectedIndex(), mw.settingsPluginTabs[apps.PluginUUID]; gotIdx != wantIdx {
		t.Fatalf("expected App & System Control settings sub-tab %d, got %d", wantIdx, gotIdx)
	}

	// Twitch WASM plugin gear button opens its Settings sub-tab.
	twitchGear, ok := mw.catalogConfigButtons["Twitch"]
	if !ok {
		t.Fatal("expected gear button for Twitch category")
	}
	test.Tap(twitchGear)
	if mw.mainTabs.SelectedIndex() != mainTabSettings {
		t.Fatalf("expected Settings tab active after Twitch gear tap, got %d", mw.mainTabs.SelectedIndex())
	}
	wantTwitchIdx, hasTab := mw.settingsPluginTabs[twitchUUID]
	if !hasTab || mw.settingsTabs.SelectedIndex() != wantTwitchIdx {
		t.Fatalf("expected Twitch settings sub-tab selected (want %d, has=%v), got %d", wantTwitchIdx, hasTab, mw.settingsTabs.SelectedIndex())
	}

	view := mw.settingsPluginViews[twitchUUID]
	if view == nil {
		t.Fatal("expected pluginConfigTabView for Twitch")
	}

	// Enter channel + secret token and save.
	chEntry := view.form.fields["defaultChannel"].widget.(*widget.Entry)
	tokEntry := view.form.fields["oauthToken"].secretEntry
	tokClear := view.form.fields["oauthToken"].clearSecretCheck
	chEntry.SetText("mrpoundsign")
	tokEntry.SetText("oauth:secret123")
	test.Tap(view.saveBtn)

	if !eng.HasGlobalSecret(twitchUUID, "oauthToken") {
		t.Fatal("expected oauthToken stored in secret store")
	}
	if tokEntry.Text != "" {
		t.Fatalf("expected password entry cleared after save, got %q", tokEntry.Text)
	}
	if tokClear.Disabled() {
		t.Fatal("expected clear secret checkbox enabled after saving secret")
	}
	gs := eng.GlobalSettings(twitchUUID)
	if gs["defaultChannel"] != "mrpoundsign" || gs["oauthToken"] != "oauth:secret123" {
		t.Fatalf("unexpected saved global settings: %+v", gs)
	}
	twitchProv.mu.Lock()
	if twitchProv.lastNotified["defaultChannel"] != "mrpoundsign" || twitchProv.lastNotified["oauthToken"] != "oauth:secret123" {
		t.Fatalf("expected OnGlobalSettingsChanged notification, got %+v", twitchProv.lastNotified)
	}
	twitchProv.mu.Unlock()

	// Edit channel without touching token -> existing token must remain intact.
	chEntry.SetText("secondchannel")
	test.Tap(view.saveBtn)
	gs2 := eng.GlobalSettings(twitchUUID)
	if gs2["defaultChannel"] != "secondchannel" || gs2["oauthToken"] != "oauth:secret123" {
		t.Fatalf("expected oauthToken preserved when untouched, got %+v", gs2)
	}

	// Check Clear saved OAuth Token and save -> token removed from secret store.
	tokClear.SetChecked(true)
	test.Tap(view.saveBtn)
	if eng.HasGlobalSecret(twitchUUID, "oauthToken") {
		t.Fatal("expected oauthToken cleared from secret store")
	}
	if !tokClear.Disabled() {
		t.Fatal("expected clear secret checkbox disabled after clearing secret")
	}

	// Reset Defaults restores defaultChannel = "lobby".
	test.Tap(view.resetBtn)
	gs3 := eng.GlobalSettings(twitchUUID)
	if gs3["defaultChannel"] != "lobby" {
		t.Fatalf("expected defaultChannel reset to lobby, got %+v", gs3)
	}
}

type noopSoundEngine struct{ muted bool }

func (n *noopSoundEngine) ListOutputDevices() ([]soundboard.OutputDevice, error) { return nil, nil }
func (n *noopSoundEngine) SetOutputDevice(string) error                          { return nil }
func (n *noopSoundEngine) OutputDevice() string                                  { return soundboard.SystemDefaultDevice }
func (n *noopSoundEngine) Play(string, *soundboard.Clip, float32) (uint64, error) {
	return 1, nil
}
func (n *noopSoundEngine) StopSlot(string, time.Duration)            {}
func (n *noopSoundEngine) StopOthers(string, time.Duration)          {}
func (n *noopSoundEngine) StopAll(time.Duration)                     {}
func (n *noopSoundEngine) ActiveForSlot(string) (int, time.Duration) { return 0, 0 }
func (n *noopSoundEngine) TotalActive() int                          { return 0 }
func (n *noopSoundEngine) SetMasterVolume(float32)                   {}
func (n *noopSoundEngine) MasterVolume() float32                     { return 1.0 }
func (n *noopSoundEngine) SetMuted(m bool)                           { n.muted = m }
func (n *noopSoundEngine) IsMuted() bool                             { return n.muted }
func (n *noopSoundEngine) SetMaxVoices(int)                          {}
func (n *noopSoundEngine) SetOnChange(func())                        {}
func (n *noopSoundEngine) Close() error                              { return nil }

func TestMainWindowEnableDisablePluginsAndPreserveButtonSettings(t *testing.T) {
	drainUI()
	testApp := test.NewApp()
	t.Cleanup(func() {
		drainUI()
		testApp.Quit()
	})
	testApp.Settings().SetTheme(&StudioTheme{})

	reg := plugin.NewRegistry()
	_ = reg.RegisterProvider(core.New())
	obsProv := obs.New(secrets.NewMemoryStore())
	_ = reg.RegisterProvider(obsProv)
	_ = reg.RegisterProvider(apps.New(&fakeAppsDriver{}))
	sbProv := soundboard.NewWithOptions(soundboard.Options{
		Engine:               &noopSoundEngine{},
		FileCheckInterval:    -1,
		PlaybackTickInterval: -1,
		SyncDecode:           true,
	})
	_ = reg.RegisterProvider(sbProv)

	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	mw := NewMainWindow(testApp, eng)
	mw.SetOBSController(obsProv)
	drainUI()

	if !mw.obsBtn.Visible() {
		t.Fatal("expected OBS header badge visible when OBS plugin enabled")
	}

	// Assign a Soundboard button with custom settings at (0,0).
	c00 := deck.Coordinates{Row: 0, Col: 0}
	if _, err := eng.AssignKeypadAction(c00, soundboard.ActionPlaySound); err != nil {
		t.Fatalf("AssignKeypadAction(soundboard) error = %v", err)
	}
	if err := eng.UpdateKeypadSlot(c00, "Airhorn", "#A855F7", map[string]any{
		"filePath":   `C:\Sounds\airhorn.wav`,
		"volume":     75,
		"stopOthers": true,
	}); err != nil {
		t.Fatalf("UpdateKeypadSlot() error = %v", err)
	}
	drainUI()

	// Disable OBS and Soundboard via Plugins tab checkboxes.
	mw.ShowSettingsTab(settingsTabPlugins)
	drainUI()

	findPluginCheck := func(labelPrefix string) *widget.Check {
		var found *widget.Check
		var walk func(fyne.CanvasObject)
		walk = func(obj fyne.CanvasObject) {
			if obj == nil || found != nil {
				return
			}
			if ch, ok := obj.(*widget.Check); ok && strings.HasPrefix(ch.Text, labelPrefix) {
				found = ch
				return
			}
			if c, ok := obj.(*fyne.Container); ok {
				for _, child := range c.Objects {
					walk(child)
				}
			}
			if sc, ok := obj.(*container.Scroll); ok {
				walk(sc.Content)
			}
		}
		walk(mw.pluginsTabItem.Content)
		return found
	}

	coreChk := findPluginCheck("Core Navigation")
	if coreChk == nil || !coreChk.Disabled() || !coreChk.Checked {
		t.Fatalf("expected Core checkbox checked and disabled, got %#v", coreChk)
	}
	obsChk := findPluginCheck("OBS Studio")
	sbChk := findPluginCheck("Soundboard")
	if obsChk == nil || sbChk == nil {
		t.Fatalf("expected OBS Studio and Soundboard checkboxes in Plugins tab, obs=%v sb=%v", obsChk != nil, sbChk != nil)
	}

	obsChk.SetChecked(false)
	sbChk.SetChecked(false)
	waitForCondition(t, 2*time.Second, func() bool {
		return !mw.obsBtn.Visible() &&
			!eng.IsPluginEnabled(obs.PluginUUID) &&
			!eng.IsPluginEnabled(soundboard.PluginUUID)
	})

	if _, has := mw.catalogButtons[soundboard.ActionPlaySound]; has {
		t.Fatal("expected Soundboard actions removed from catalog when disabled")
	}
	if _, has := mw.catalogButtons[obs.ActionStream]; has {
		t.Fatal("expected OBS actions removed from catalog when disabled")
	}

	// Opening Settings -> Web Deck must select Web Deck even with OBS Studio tab hidden.
	mw.ShowSettingsTab(settingsTabWeb)
	drainUI()
	if mw.settingsTabs.SelectedIndex() != mw.webTabIdx || mw.webTabIdx != 1 {
		t.Fatalf("expected Web Deck tab at index 1 when OBS disabled, selected=%d webTabIdx=%d", mw.settingsTabs.SelectedIndex(), mw.webTabIdx)
	}
	if _, hasSBTab := mw.settingsPluginTabs[soundboard.PluginUUID]; hasSBTab {
		t.Fatal("expected Soundboard config tab omitted when disabled")
	}

	// Select the disabled Soundboard slot, edit Title, Save -> saved filePath/volume/stopOthers MUST be preserved!
	mw.ShowControlTab()
	mw.SelectSlot(c00)
	drainUI()
	if !mw.inspector.triggerBtn.Disabled() {
		t.Fatal("expected Inspector Trigger button disabled for disabled plugin slot")
	}
	mw.inspector.titleEntry.SetText("Airhorn Edited")
	test.Tap(mw.inspector.saveBtn)
	drainUI()

	saved := eng.Snapshot().Slots[c00.SlotKey()]
	if !saved.Disabled || saved.Config.Title != "Airhorn Edited" ||
		saved.Config.Settings["filePath"] != `C:\Sounds\airhorn.wav` ||
		saved.Config.Settings["stopOthers"] != true {
		t.Fatalf("expected disabled slot edits to preserve plugin settings, got %+v", saved)
	}

	// Re-enable Soundboard via Inspector button and OBS via Plugins tab checkbox -> everything returns cleanly.
	if err := mw.SetPluginEnabled(soundboard.PluginUUID, true); err != nil {
		t.Fatalf("SetPluginEnabled(soundboard, true) error = %v", err)
	}
	if err := mw.SetPluginEnabled(obs.PluginUUID, true); err != nil {
		t.Fatalf("SetPluginEnabled(obs, true) error = %v", err)
	}
	drainUI()

	if !mw.obsBtn.Visible() {
		t.Fatal("expected OBS header badge restored when re-enabled")
	}
	expandAllCatalogCategories(mw)
	if _, has := mw.catalogButtons[soundboard.ActionPlaySound]; !has {
		t.Fatal("expected Soundboard actions restored in catalog")
	}
	restored := eng.Snapshot().Slots[c00.SlotKey()]
	if restored.Disabled || restored.Config.Title != "Airhorn Edited" || restored.Config.Settings["volume"] != 75 {
		t.Fatalf("expected Soundboard slot cleanly restored with preserved settings, got %+v", restored)
	}
}

func TestActionCatalogWasmIconsAndUniqueResourceCache(t *testing.T) {
	eng, _, mw := newTestStudio(t)

	const (
		wasmPluginUUID = "com.test.wasm.icons"
		catSVG         = `data:image/svg+xml,<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" fill="%239146FF"/></svg>`
		act1SVG        = `data:image/svg+xml,<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="10" fill="%2338BDF8"/></svg>`
		act2SVG        = `data:image/svg+xml,<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><polygon points="12,2 22,22 2,22" fill="%2310B981"/></svg>`
	)
	prov := &fakeConfigurablePluginProvider{
		manifest: plugin.Manifest{
			UUID:         wasmPluginUUID,
			Name:         "Wasm Icons",
			Version:      "1.0.0",
			CategoryIcon: catSVG,
			Provider:     plugin.ProviderWasm,
			Actions: []plugin.ActionDescriptor{
				{
					UUID:       wasmPluginUUID + ".one",
					PluginUUID: wasmPluginUUID,
					Name:       "Action One",
					Category:   "Wasm Icons",
					Icon:       act1SVG,
					Provider:   plugin.ProviderWasm,
				},
				{
					UUID:         wasmPluginUUID + ".two",
					PluginUUID:   wasmPluginUUID,
					Name:         "Action Two",
					Category:     "Wasm Icons",
					Icon:         act2SVG,
					DefaultImage: act2SVG,
					Provider:     plugin.ProviderWasm,
				},
			},
		},
	}
	if err := eng.Registry().RegisterProvider(prov); err != nil {
		t.Fatalf("RegisterProvider() error = %v", err)
	}
	mw.RefreshActionCatalog()
	expandAllCatalogCategories(mw)

	hdr := mw.catalogGroupHeaders["Wasm Icons"]
	btn1 := mw.catalogButtons[wasmPluginUUID+".one"]
	btn2 := mw.catalogButtons[wasmPluginUUID+".two"]
	if hdr == nil || hdr.Icon == nil || btn1 == nil || btn1.Icon == nil || btn2 == nil || btn2.Icon == nil {
		t.Fatalf("expected non-nil icons for Wasm header and actions: hdr=%v btn1=%v btn2=%v", hdr, btn1, btn2)
	}
	if hdr.Icon.Name() == btn1.Icon.Name() || hdr.Icon.Name() == btn2.Icon.Name() || btn1.Icon.Name() == btn2.Icon.Name() {
		t.Fatalf("expected distinct Fyne resource names for distinct data URI icons, got hdr=%q act1=%q act2=%q",
			hdr.Icon.Name(), btn1.Icon.Name(), btn2.Icon.Name())
	}
	if bytes.Equal(btn1.Icon.Content(), btn2.Icon.Content()) {
		t.Fatal("expected distinct decoded icon bytes for distinct Wasm action icons")
	}
}

type fakeDynamicWasmProvider struct {
	mu       sync.Mutex
	manifest plugin.Manifest
	options  map[string][]plugin.SelectOption
}

func (f *fakeDynamicWasmProvider) Kind() plugin.ProviderKind        { return plugin.ProviderWasm }
func (f *fakeDynamicWasmProvider) Name() string                     { return f.manifest.Name }
func (f *fakeDynamicWasmProvider) Manifests() []plugin.Manifest     { return []plugin.Manifest{f.manifest} }
func (f *fakeDynamicWasmProvider) Actions() []plugin.ActionDescriptor { return f.manifest.Actions }
func (f *fakeDynamicWasmProvider) BindHost(plugin.HostAPI)          {}
func (f *fakeDynamicWasmProvider) Dispatch(context.Context, plugin.ActionEvent) error {
	return nil
}
func (f *fakeDynamicWasmProvider) Close() error { return nil }
func (f *fakeDynamicWasmProvider) DynamicOptions(_ context.Context, optionsKey string, _ map[string]any) []plugin.SelectOption {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.options[optionsKey])
}

func TestMainWindowWasmDynamicOptionsAndExtraHostsConfig(t *testing.T) {
	eng, _, mw := newTestStudio(t)

	const wasmUUID = "com.test.wasm.dynopts"
	dynProv := &fakeDynamicWasmProvider{
		manifest: plugin.Manifest{
			UUID:     wasmUUID,
			Name:     "DynOpts Test",
			Version:  "1.0.0",
			Provider: plugin.ProviderWasm,
			Actions: []plugin.ActionDescriptor{
				{
					UUID:       wasmUUID + ".run",
					PluginUUID: wasmUUID,
					Name:       "Run Target",
					Category:   "DynOpts Test",
					Provider:   plugin.ProviderWasm,
					SettingsSchema: []plugin.SettingField{
						{
							Key:        "target",
							Label:      "Target",
							Type:       plugin.FieldSelect,
							OptionsKey: "dyn.targets",
						},
					},
				},
			},
		},
		options: map[string][]plugin.SelectOption{
			"dyn.targets": {
				{Label: "First", Value: "first"},
			},
		},
	}
	if err := eng.Registry().RegisterProvider(dynProv); err != nil {
		t.Fatalf("RegisterProvider() error = %v", err)
	}
	mw.RefreshActionCatalog()
	expandAllCatalogCategories(mw)

	btn := mw.catalogButtons[wasmUUID+".run"]
	if btn == nil {
		t.Fatal("expected catalog button for dynopts action")
	}
	test.Tap(btn)
	drainUI()

	// Update dynamic options and verify MainWindow.RefreshDynamicOptions updates the SelectEntry without error.
	dynProv.mu.Lock()
	dynProv.options["dyn.targets"] = []plugin.SelectOption{
		{Label: "First", Value: "first"},
		{Label: "Second", Value: "second"},
	}
	dynProv.mu.Unlock()

	mw.RefreshDynamicOptions()
	drainUI()

	binding, ok := mw.inspector.fields["target"]
	if !ok {
		t.Fatal("expected target field in inspector")
	}
	se, ok := binding.widget.(*widget.SelectEntry)
	if !ok {
		t.Fatalf("expected *widget.SelectEntry for target field, got %T", binding.widget)
	}
	se.SetText("second")
	test.Tap(mw.inspector.saveBtn)
	drainUI()

	snap := eng.Snapshot()
	slot00 := snap.Slots["0,0"]
	if slot00.Config == nil || slot00.Config.Settings["target"] != "second" {
		t.Fatalf("expected saved target setting 'second', got %+v", slot00.Config)
	}

	// Verify HostConfig.ExtraPluginHosts round-trips cleanly via an isolated temp wasmplugin.Provider.
	wasmHost := wasmplugin.NewProvider(wasmplugin.Options{
		DefaultPluginsDir: t.TempDir(),
	})
	if err := eng.Registry().RegisterProvider(wasmHost); err != nil {
		t.Fatalf("RegisterProvider(wasmHost) error = %v", err)
	}
	t.Cleanup(func() { _ = wasmHost.Close() })
	mw.SetWasmPluginController(wasmHost)

	if err := wasmHost.SaveHostConfig(wasmplugin.HostConfig{
		ExtraPluginHosts: map[string][]string{
			wasmUUID: {"192.168.1.50:8080"},
		},
	}); err != nil {
		t.Fatalf("SaveHostConfig() error = %v", err)
	}
	gotCfg := wasmHost.HostConfig()
	if !slices.Equal(gotCfg.ExtraPluginHosts[wasmUUID], []string{"192.168.1.50:8080"}) {
		t.Fatalf("HostConfig().ExtraPluginHosts[%s] = %v, want [192.168.1.50:8080]", wasmUUID, gotCfg.ExtraPluginHosts[wasmUUID])
	}

	mw.ShowSettingsTab(settingsTabPlugins)
	drainUI()
	mw.ShowControlTab()
	drainUI()
}

func TestSchemaFormDynamicSelectSearchAndLabelValueRoundTrip(t *testing.T) {
	eng, _, mw := newTestStudio(t)

	const wasmUUID = "com.test.wasm.searchselect"
	dynProv := &fakeDynamicWasmProvider{
		manifest: plugin.Manifest{
			UUID:     wasmUUID,
			Name:     "SearchSelect Test",
			Version:  "1.0.0",
			Provider: plugin.ProviderWasm,
			Actions: []plugin.ActionDescriptor{
				{
					UUID:       wasmUUID + ".run",
					PluginUUID: wasmUUID,
					Name:       "Run Bot Action",
					Category:   "SearchSelect Test",
					Provider:   plugin.ProviderWasm,
					SettingsSchema: []plugin.SettingField{
						{
							Key:        "actionId",
							Label:      "Bot Action",
							Type:       plugin.FieldSelect,
							OptionsKey: "dyn.actions",
						},
					},
				},
			},
		},
		options: map[string][]plugin.SelectOption{},
	}
	if err := eng.Registry().RegisterProvider(dynProv); err != nil {
		t.Fatalf("RegisterProvider() error = %v", err)
	}
	mw.RefreshActionCatalog()
	expandAllCatalogCategories(mw)

	// Assign action before dynamic options are populated, saving raw ID directly.
	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 0})
	test.Tap(mw.catalogButtons[wasmUUID+".run"])
	drainUI()

	binding := mw.inspector.fields["actionId"]
	se := binding.widget.(*widget.SelectEntry)
	_ = binding.control.(*dynamicSelectControl)

	se.SetText("act_123")
	test.Tap(mw.inspector.saveBtn)
	drainUI()

	if got := eng.Snapshot().Slots["0,0"].Config.Settings["actionId"]; got != "act_123" {
		t.Fatalf("saved raw actionId = %v, want act_123", got)
	}

	// Populate dynamic options asynchronously; RefreshDynamicOptions should upgrade raw ID -> human label.
	dynProv.mu.Lock()
	dynProv.options["dyn.actions"] = []plugin.SelectOption{
		{Label: "OBS / Switch Cam", Value: "act_123"},
		{Label: "Chat / Shoutout", Value: "act_456"},
		{Label: "Audio / Panic Reset", Value: "act_789"},
	}
	dynProv.mu.Unlock()

	mw.RefreshDynamicOptions()
	drainUI()

	binding = mw.inspector.fields["actionId"]
	se = binding.widget.(*widget.SelectEntry)
	ctrl := binding.control.(*dynamicSelectControl)

	if se.Text != "OBS / Switch Cam" {
		t.Fatalf("expected raw ID to upgrade to label 'OBS / Switch Cam', got %q", se.Text)
	}
	if got := ctrl.Value(); got != "act_123" {
		t.Fatalf("ctrl.Value() = %v, want act_123", got)
	}

	// Live search filtering narrows choices and restores full list on exact match or empty query.
	se.SetText("shout")
	drainUI()
	if gotOpts := ctrl.filteredDisplays("shout"); !slices.Equal(gotOpts, []string{"Chat / Shoutout"}) {
		t.Fatalf("filteredDisplays('shout') = %v, want [Chat / Shoutout]", gotOpts)
	}
	se.SetText("Chat / Shoutout")
	drainUI()
	if gotOpts := ctrl.filteredDisplays("Chat / Shoutout"); len(gotOpts) != 3 {
		t.Fatalf("expected exact match to keep full browseable list of 3 options, got %v", gotOpts)
	}

	test.Tap(mw.inspector.saveBtn)
	drainUI()
	if got := eng.Snapshot().Slots["0,0"].Config.Settings["actionId"]; got != "act_456" {
		t.Fatalf("expected selected label 'Chat / Shoutout' to save value 'act_456', got %v", got)
	}

	// Switching away and back to slot (0,0) reloads the human-readable label.
	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 1})
	drainUI()
	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 0})
	drainUI()

	reopened := mw.inspector.fields["actionId"].widget.(*widget.SelectEntry)
	if reopened.Text != "Chat / Shoutout" {
		t.Fatalf("expected reopened slot to display label 'Chat / Shoutout', got %q", reopened.Text)
	}
}

func TestHiddenActionsOmittedFromCatalogButRenderAndDispatch(t *testing.T) {
	eng, _, mw := newTestStudio(t)

	const pluginUUID = "com.test.hidden"
	const visibleUUID = pluginUUID + ".unified"
	const hiddenUUID = pluginUUID + ".legacy"
	prov := &fakeDynamicWasmProvider{
		manifest: plugin.Manifest{
			UUID:     pluginUUID,
			Name:     "HiddenTest",
			Version:  "1.0.0",
			Provider: plugin.ProviderWasm,
			Actions: []plugin.ActionDescriptor{
				{
					UUID:       visibleUUID,
					PluginUUID: pluginUUID,
					Name:       "Unified Plugin",
					Category:   "HiddenTest",
					Provider:   plugin.ProviderWasm,
				},
				{
					UUID:       hiddenUUID,
					PluginUUID: pluginUUID,
					Name:       "Legacy Action",
					Category:   "HiddenTest",
					Hidden:     true,
					Provider:   plugin.ProviderWasm,
				},
			},
		},
	}
	if err := eng.Registry().RegisterProvider(prov); err != nil {
		t.Fatalf("RegisterProvider() error = %v", err)
	}

	mw.RefreshActionCatalog()
	expandAllCatalogCategories(mw)
	if _, ok := mw.catalogButtons[visibleUUID]; !ok {
		t.Fatalf("expected visible action %q in Action Catalog", visibleUUID)
	}
	if _, ok := mw.catalogButtons[hiddenUUID]; ok {
		t.Fatalf("expected hidden action %q to be omitted from Action Catalog", hiddenUUID)
	}

	// Search must also omit hidden actions.
	mw.catalogSearch.SetText("Legacy")
	drainUI()
	if _, ok := mw.catalogButtons[hiddenUUID]; ok {
		t.Fatalf("expected hidden action %q to be omitted from catalog search", hiddenUUID)
	}
	mw.catalogSearch.SetText("")
	drainUI()

	// Hidden action remains resolvable in Registry and renders without MISSING PLUGIN.
	if _, err := eng.AssignKeypadAction(deck.Coordinates{Row: 0, Col: 0}, hiddenUUID); err != nil {
		t.Fatalf("AssignKeypadAction(hiddenUUID) error = %v", err)
	}
	slot := eng.Snapshot().Slots["0,0"]
	if slot.Unavailable || slot.Visual.Subtitle == "MISSING PLUGIN" {
		t.Fatalf("expected hidden action slot to remain available, got %+v", slot)
	}
}

func TestSchemaFormVisibleWhenAndStaticFallback(t *testing.T) {
	eng, _, mw := newTestStudio(t)

	const wasmUUID = "com.test.wasm.conditional"
	dynProv := &fakeDynamicWasmProvider{
		manifest: plugin.Manifest{
			UUID:     wasmUUID,
			Name:     "Conditional Test",
			Version:  "1.0.0",
			Provider: plugin.ProviderWasm,
			Actions: []plugin.ActionDescriptor{
				{
					UUID:       wasmUUID + ".plugin",
					PluginUUID: wasmUUID,
					Name:       "GoXLR",
					Category:   "Conditional Test",
					Provider:   plugin.ProviderWasm,
					SettingsSchema: []plugin.SettingField{
						{
							Key:        "actionId",
							Label:      "Action",
							Type:       plugin.FieldSelect,
							OptionsKey: "dyn.goxlr.actions",
							Options: []plugin.SelectOption{
								{Label: "Fader Mute", Value: "set_fader_mute"},
								{Label: "Load Profile", Value: "load_profile"},
								{Label: "Toggle FX", Value: "set_fx_enabled"},
							},
						},
						{
							Key:         "param.set_fader_mute.mode",
							Label:       "Mute Mode",
							Type:        plugin.FieldSelect,
							Default:     "toggle",
							Options:     []plugin.SelectOption{{Label: "Toggle", Value: "toggle"}, {Label: "Mute", Value: "MutedToAll"}},
							VisibleWhen: &plugin.FieldCondition{Key: "actionId", Equals: "set_fader_mute"},
						},
						{
							Key:         "param.load_profile.profile",
							Label:       "Profile",
							Type:        plugin.FieldText,
							Default:     "Default",
							VisibleWhen: &plugin.FieldCondition{Key: "actionId", Equals: "load_profile"},
						},
						{
							Key:         "param.shared.note",
							Label:       "Shared Note",
							Type:        plugin.FieldText,
							Default:     "hi",
							VisibleWhen: &plugin.FieldCondition{Key: "actionId", In: []string{"set_fader_mute", "set_fx_enabled"}},
						},
					},
				},
			},
		},
		// Deliberately empty dynamic options to verify static Options fallback.
		options: map[string][]plugin.SelectOption{},
	}
	if err := eng.Registry().RegisterProvider(dynProv); err != nil {
		t.Fatalf("RegisterProvider() error = %v", err)
	}
	mw.RefreshActionCatalog()
	expandAllCatalogCategories(mw)

	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 0})
	test.Tap(mw.catalogButtons[wasmUUID+".plugin"])
	drainUI()

	actCtrl := mw.inspector.fields["actionId"].control.(*dynamicSelectControl)
	if len(actCtrl.opts) != 3 {
		t.Fatalf("expected static fallback options of length 3, got %+v", actCtrl.opts)
	}

	muteRow := mw.inspector.fields["param.set_fader_mute.mode"].rowBox
	profRow := mw.inspector.fields["param.load_profile.profile"].rowBox
	noteRow := mw.inspector.fields["param.shared.note"].rowBox

	// Initially empty actionId: all conditional rows hidden.
	if muteRow.Visible() || profRow.Visible() || noteRow.Visible() {
		t.Fatalf("expected all conditional rows hidden when actionId is empty, got mute=%v prof=%v note=%v",
			muteRow.Visible(), profRow.Visible(), noteRow.Visible())
	}

	// Selecting human label "Fader Mute" resolves to "set_fader_mute".
	actEntry := mw.inspector.fields["actionId"].widget.(*widget.SelectEntry)
	actEntry.SetText("Fader Mute")
	drainUI()
	if !muteRow.Visible() || profRow.Visible() || !noteRow.Visible() {
		t.Fatalf("for Fader Mute expected mute=true prof=false note=true, got mute=%v prof=%v note=%v",
			muteRow.Visible(), profRow.Visible(), noteRow.Visible())
	}
	gotSettings := mw.inspector.schemaForm.collectSettings()
	if gotSettings["actionId"] != "set_fader_mute" {
		t.Fatalf("expected collected actionId=set_fader_mute, got %v", gotSettings["actionId"])
	}
	if _, hasProf := gotSettings["param.load_profile.profile"]; hasProf {
		t.Fatalf("expected hidden profile field omitted from collectSettings(), got %+v", gotSettings)
	}
	if _, hasMute := gotSettings["param.set_fader_mute.mode"]; !hasMute {
		t.Fatalf("expected visible mute field present in collectSettings(), got %+v", gotSettings)
	}

	// Switching to "Load Profile" flips visibility and collected keys.
	actEntry.SetText("Load Profile")
	drainUI()
	if muteRow.Visible() || !profRow.Visible() || noteRow.Visible() {
		t.Fatalf("for Load Profile expected mute=false prof=true note=false, got mute=%v prof=%v note=%v",
			muteRow.Visible(), profRow.Visible(), noteRow.Visible())
	}
	test.Tap(mw.inspector.saveBtn)
	drainUI()
	saved := eng.Snapshot().Slots["0,0"].Config.Settings
	if saved["actionId"] != "load_profile" {
		t.Fatalf("expected saved actionId=load_profile, got %+v", saved)
	}
	if saved["param.load_profile.profile"] != "Default" {
		t.Fatalf("expected saved profile=Default, got %+v", saved)
	}
	if _, hasMute := saved["param.set_fader_mute.mode"]; hasMute {
		t.Fatalf("expected hidden mute field excluded from saved settings, got %+v", saved)
	}
}

func TestActionCatalogSeparatesPluginsSharingCategoryName(t *testing.T) {
	eng, _, mw := newTestStudio(t)

	wasmProv := &fakeDynamicWasmProvider{
		manifest: plugin.Manifest{
			UUID:     "com.test.towncrier.wasm",
			Name:     "TownCrier & Plugins",
			Version:  "1.0.0",
			Provider: plugin.ProviderWasm,
			Actions: []plugin.ActionDescriptor{
				{
					UUID:       "com.test.towncrier.wasm.bot_action",
					PluginUUID: "com.test.towncrier.wasm",
					Name:       "Run Bot Action",
					Category:   "TownCrier",
					Provider:   plugin.ProviderWasm,
				},
			},
		},
	}
	sdProv := &fakeDynamicWasmProvider{
		manifest: plugin.Manifest{
			UUID:     "com.test.towncrier.sd",
			Name:     "TownCrier",
			Version:  "1.0.0",
			Provider: plugin.ProviderStreamDeck,
			Actions: []plugin.ActionDescriptor{
				{
					UUID:       "com.test.towncrier.sd.action",
					PluginUUID: "com.test.towncrier.sd",
					Name:       "Run Bot / Plugin Action",
					Category:   "TownCrier",
					Provider:   plugin.ProviderStreamDeck,
				},
			},
		},
	}
	if err := eng.Registry().RegisterProvider(wasmProv); err != nil {
		t.Fatalf("RegisterProvider(wasm) error = %v", err)
	}
	if err := eng.Registry().RegisterProvider(sdProv); err != nil {
		t.Fatalf("RegisterProvider(sd) error = %v", err)
	}

	mw.RefreshActionCatalog()
	const wasmHdrKey = "TownCrier (WASM)"
	const sdHdrKey = "TownCrier (Stream Deck)"
	if _, ok := mw.catalogGroupHeaders[wasmHdrKey]; !ok {
		t.Fatalf("expected separate group header %q, got %v", wasmHdrKey, mw.catalogGroupHeaders)
	}
	if _, ok := mw.catalogGroupHeaders[sdHdrKey]; !ok {
		t.Fatalf("expected separate group header %q, got %v", sdHdrKey, mw.catalogGroupHeaders)
	}
	if _, merged := mw.catalogGroupHeaders["TownCrier"]; merged {
		t.Fatalf("expected plugins sharing category name not to be merged under 'TownCrier'")
	}

	// Expanding one group leaves the sibling group collapsed and shows only its own action.
	test.Tap(mw.catalogGroupHeaders[wasmHdrKey])
	drainUI()
	if _, ok := mw.catalogButtons["com.test.towncrier.wasm.bot_action"]; !ok {
		t.Fatalf("expected WASM action visible after expanding %q", wasmHdrKey)
	}
	if _, ok := mw.catalogButtons["com.test.towncrier.sd.action"]; ok {
		t.Fatalf("expected Stream Deck action to stay hidden while %q is collapsed", sdHdrKey)
	}
}
