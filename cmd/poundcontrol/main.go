package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"fyne.io/fyne/v2"
	fyneapp "fyne.io/fyne/v2/app"

	"github.com/mrpoundsign/PoundControl/assets"
	"github.com/mrpoundsign/PoundControl/internal/app"
	"github.com/mrpoundsign/PoundControl/internal/hotkey"
	"github.com/mrpoundsign/PoundControl/internal/screenlock"
	"github.com/mrpoundsign/PoundControl/internal/singleinstance"
	"github.com/mrpoundsign/PoundControl/internal/ui"
	"github.com/mrpoundsign/PoundControl/internal/version"
	"github.com/mrpoundsign/PoundControl/internal/webdeck"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/apps"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/core"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/obs"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/soundboard"
	"github.com/mrpoundsign/PoundControl/pkg/deck"
	"github.com/mrpoundsign/PoundControl/pkg/iconpack"
	"github.com/mrpoundsign/PoundControl/pkg/plugin"
	"github.com/mrpoundsign/PoundControl/pkg/pluginmgr"
	"github.com/mrpoundsign/PoundControl/pkg/sdplugin"
	"github.com/mrpoundsign/PoundControl/pkg/secrets"
	"github.com/mrpoundsign/PoundControl/pkg/wasmplugin"
)

func main() {
	configureRuntimeGC()
	startMinimized := flag.Bool("minimized", false, "Start PoundControl minimized to the system tray")
	flag.Parse()

	if err := run(*startMinimized); err != nil {
		log.Fatalf("%v", err)
	}
}

func configureRuntimeGC() {
	if strings.TrimSpace(os.Getenv("GOGC")) == "" {
		debug.SetGCPercent(50)
	}
}

func run(startMinimized bool) error {
	cfgPath, err := deck.DefaultConfigPath()
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}
	instGuard, err := singleinstance.Acquire(filepath.Dir(cfgPath), startMinimized)
	if err != nil {
		return fmt.Errorf("acquire single-instance lock: %w", err)
	}
	if !instGuard.IsPrimary() {
		return nil
	}
	defer func() {
		if closeErr := instGuard.Close(); closeErr != nil {
			log.Printf("close single-instance guard: %v", closeErr)
		}
	}()

	logPath := filepath.Join(filepath.Dir(cfgPath), "logs", "poundcontrol.log")
	closeLog := setupAppLogging(logPath)
	defer closeLog()
	log.Printf("=== PoundControl v%s Started (Log: %s) ===", version.Version, logPath)
	fail := func(prefix string, cause error) error {
		log.Printf("%s: %v", prefix, cause)
		return fmt.Errorf("%s: %w", prefix, cause)
	}

	store := deck.NewFileStore(cfgPath)
	secretStore := secrets.NewKeyringStore(secrets.ServiceName)

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		return fail("register built-in core plugin", err)
	}
	obsProvider := obs.New(secretStore)
	if err := reg.RegisterProvider(obsProvider); err != nil {
		return fail("register built-in obs plugin", err)
	}
	if err := reg.RegisterProvider(apps.New(nil)); err != nil {
		return fail("register built-in apps plugin", err)
	}
	sbProvider := soundboard.New(nil)
	if err := reg.RegisterProvider(sbProvider); err != nil {
		return fail("register built-in soundboard plugin", err)
	}
	sdHost := sdplugin.NewProvider(sdplugin.Options{
		DefaultPluginsDir: filepath.Join(filepath.Dir(cfgPath), "plugins"),
		ManagedNodeDir:    filepath.Join(filepath.Dir(cfgPath), "runtimes", "node"),
	})
	if err := reg.RegisterProvider(sdHost); err != nil {
		return fail("register sdplugin host", err)
	}
	wasmCacheDir := ""
	if cacheDir := deck.DefaultCacheDir(cfgPath); cacheDir != "" {
		wasmCacheDir = filepath.Join(cacheDir, "wasm")
	}
	wasmHost := wasmplugin.NewProvider(wasmplugin.Options{
		DefaultPluginsDir: filepath.Join(filepath.Dir(cfgPath), "wasm"),
		WasmCacheDir:      wasmCacheDir,
	})
	if err := reg.RegisterProvider(wasmHost); err != nil {
		return fail("register wasmplugin host", err)
	}

	eng, err := app.NewEngine(store, reg)
	if err != nil {
		return fail("initialize deck engine", err)
	}
	eng.SetSecretStore(secretStore)
	eng.SetLockStateChecker(screenlock.IsLocked)
	defer func() {
		if closeErr := eng.Close(); closeErr != nil {
			log.Printf("close engine: %v", closeErr)
		}
	}()
	defer func() {
		if closeErr := sdHost.Close(); closeErr != nil {
			log.Printf("close sdplugin host: %v", closeErr)
		}
	}()
	if startErr := sdHost.Start(); startErr != nil {
		log.Printf("start sdplugin host: %v", startErr)
	} else {
		if refErr := reg.RefreshProvider(sdHost); refErr != nil {
			log.Printf("refresh sdplugin actions: %v", refErr)
		}
		eng.ReloadVisibleActions()
	}
	defer func() {
		if closeErr := wasmHost.Close(); closeErr != nil {
			log.Printf("close wasmplugin host: %v", closeErr)
		}
	}()
	wasmHost.SetDisabledPlugins(eng.DisabledPlugins())
	if startErr := wasmHost.Start(); startErr != nil {
		log.Printf("start wasmplugin host: %v", startErr)
	} else {
		if refErr := reg.RefreshProvider(wasmHost); refErr != nil {
			log.Printf("refresh wasmplugin actions: %v", refErr)
		}
		eng.ReloadVisibleActions()
	}

	hkMgr := hotkey.NewManager(func(c deck.Coordinates) {
		if pressErr := eng.PressKey(context.Background(), c); pressErr != nil {
			log.Printf("[Hotkey] slot (%d,%d) failed: %v", c.Row, c.Col, pressErr)
		}
	})
	defer hkMgr.Close()

	syncHotkeys := func(snap app.Snapshot) {
		bindings := collectHotkeyBindings(snap)
		hkMgr.SyncBindings(bindings)
	}
	syncHotkeys(eng.Snapshot())
	unsubHotkeys := eng.Subscribe(syncHotkeys)
	defer unsubHotkeys()

	myApp := fyneapp.NewWithID(version.AppID)
	myApp.SetIcon(assets.AppIcon)
	myApp.Settings().SetTheme(&ui.StudioTheme{})

	win := ui.NewMainWindow(myApp, eng)
	win.SetupSystemTray(assets.AppIcon)
	instGuard.SetOnShow(func() {
		fyne.Do(win.ShowAndFocus)
	})
	win.SetConfigPath(cfgPath)
	win.SetHotkeyCountProvider(hkMgr.ActiveCount)
	win.SetHotkeySuspender(hkMgr.SetSuspended)
	win.SetOBSController(obsProvider)
	win.SetSDPluginController(sdHost)
	win.SetWasmPluginController(wasmHost)
	wasmHost.SetOnActionsChanged(func() {
		fyne.Do(func() {
			_ = win.SyncExternalPlugins()
		})
	})
	wasmHost.SetOnDynamicOptionsChanged(func() {
		fyne.Do(func() {
			win.RefreshDynamicOptions()
		})
	})
	fyne.Do(func() {
		_ = win.SyncExternalPlugins()
	})
	win.SetPIViewer(ui.NewDefaultPIViewer())

	oaClient := sdplugin.NewCatalogueClient()
	curatedClient := pluginmgr.NewCuratedClient()
	pluginMgr := pluginmgr.NewManager(curatedClient, oaClient, wasmHost, sdHost)
	win.SetCatalogueClient(oaClient)
	win.SetPluginManager(pluginMgr)

	iconPackMgr := iconpack.NewManager(filepath.Join(filepath.Dir(cfgPath), "iconpacks"))
	iconPackCatalog := iconpack.NewCatalogClient()
	win.SetIconPackManager(iconPackMgr, iconPackCatalog)

	webSrv := webdeck.NewServer(eng, secretStore)
	defer func() {
		if closeErr := webSrv.Close(); closeErr != nil {
			log.Printf("close web deck server: %v", closeErr)
		}
	}()
	win.SetWebDeckController(webSrv)
	if webErr := webSrv.StartFromConfig(); webErr != nil {
		log.Printf("start web deck server: %v", webErr)
	}

	if eng.IsPluginEnabled(obs.PluginUUID) {
		obsProvider.StartFromGlobalSettings()
	}
	if eng.IsPluginEnabled(soundboard.PluginUUID) {
		sbProvider.StartFromGlobalSettings()
	}

	ui.CheckStartupUpdate(win.Window(), version.Version)
	win.CheckStartupPluginUpdates()

	if startMinimized || win.StartMinimizedToTray() {
		win.RunMinimized()
	} else {
		win.ShowAndRun()
	}
	return nil
}

func collectHotkeyBindings(snap app.Snapshot) []hotkey.Binding {
	bindings := make([]hotkey.Binding, 0, len(snap.Slots))
	for row := range snap.Grid.Rows {
		for col := range snap.Grid.Cols {
			c := deck.Coordinates{Row: row, Col: col}
			r, ok := snap.Slots[c.SlotKey()]
			if !ok || r.Config == nil || r.Config.Hotkey == "" || r.Disabled || r.Unavailable {
				continue
			}
			bindings = append(bindings, hotkey.Binding{
				Coords: c,
				Hotkey: r.Config.Hotkey,
			})
		}
	}
	return bindings
}
