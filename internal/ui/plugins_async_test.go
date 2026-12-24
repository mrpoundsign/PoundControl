package ui

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"

	"github.com/mrpoundsign/PoundControl/internal/app"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/core"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/obs"
	"github.com/mrpoundsign/PoundControl/pkg/deck"
	"github.com/mrpoundsign/PoundControl/pkg/plugin"
	"github.com/mrpoundsign/PoundControl/pkg/secrets"
	"github.com/mrpoundsign/PoundControl/pkg/wasmplugin"
)

type asyncTestWasmCtrl struct {
	fakeWasmPluginCtrl
	mu            sync.Mutex
	plugins       []wasmplugin.PluginStatus
	uninstallHit  chan string
	uninstallGate chan struct{}
	uninstallErr  error
}

func (a *asyncTestWasmCtrl) Plugins() []wasmplugin.PluginStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]wasmplugin.PluginStatus, len(a.plugins))
	copy(out, a.plugins)
	return out
}

func (a *asyncTestWasmCtrl) setPlugins(ps []wasmplugin.PluginStatus) {
	a.mu.Lock()
	a.plugins = ps
	a.mu.Unlock()
}

func (a *asyncTestWasmCtrl) UninstallPlugin(uuid string) error {
	if a.uninstallHit != nil {
		a.uninstallHit <- uuid
	}
	if a.uninstallGate != nil {
		<-a.uninstallGate
	}
	return a.uninstallErr
}

func TestPluginsTabAsyncReloadPanicRecoveryAndCloseSafety(t *testing.T) {
	a := test.NewApp()
	t.Cleanup(a.Quit)
	win := a.NewWindow("Async Reload Test")
	t.Cleanup(win.Close)

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core) error = %v", err)
	}
	if err := reg.RegisterProvider(obs.New(secrets.NewMemoryStore())); err != nil {
		t.Fatalf("RegisterProvider(obs) error = %v", err)
	}
	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	wasmCtrl := &asyncTestWasmCtrl{
		defaultDir: t.TempDir(),
	}

	var (
		mu          sync.Mutex
		reloadGate  = make(chan struct{})
		reloadStart = make(chan struct{}, 4)
		shouldPanic bool
		reloadErr   error
		syncCalls   atomic.Int32
		statuses    []string
	)
	onReloadProviders := func() error {
		reloadStart <- struct{}{}
		mu.Lock()
		gate := reloadGate
		panicNow := shouldPanic
		retErr := reloadErr
		mu.Unlock()
		if gate != nil {
			<-gate
		}
		if panicNow {
			panic("boom reload")
		}
		return retErr
	}
	onSyncPlugins := func() error {
		syncCalls.Add(1)
		return nil
	}
	onStatus := func(msg string) {
		mu.Lock()
		statuses = append(statuses, msg)
		mu.Unlock()
	}
	latestStatus := func() string {
		mu.Lock()
		defer mu.Unlock()
		if len(statuses) == 0 {
			return ""
		}
		return statuses[len(statuses)-1]
	}

	tabObj, cleanup := buildPluginsSettingsTab(
		win,
		eng,
		nil,
		wasmCtrl,
		nil,
		nil,
		nil,
		onReloadProviders,
		onSyncPlugins,
		nil,
		nil,
		nil,
		onStatus,
	)
	t.Cleanup(cleanup)

	reloadBtn := findUIButton(tabObj, "Reload Plugins")
	if reloadBtn == nil {
		t.Fatal("expected Reload Plugins button")
	}

	// 1. Tap Reload Plugins: must return immediately off-thread and disable the button while blocked.
	test.Tap(reloadBtn)
	select {
	case <-reloadStart:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async onReloadProviders start")
	}
	if !reloadBtn.Disabled() {
		t.Fatal("expected Reload Plugins button disabled while async reload is in-flight")
	}
	if got := latestStatus(); !strings.Contains(got, "Reloading") {
		t.Fatalf("expected Reloading status, got %q", got)
	}

	// Unblock reload -> sync runs on UI thread and button re-enables.
	close(reloadGate)
	waitForCondition(t, 2*time.Second, func() bool {
		return !reloadBtn.Disabled() && syncCalls.Load() == 1 && latestStatus() == "Reloaded external plugins"
	})

	// 2. Panic inside onReloadProviders must be recovered cleanly without crashing or leaving UI stuck.
	mu.Lock()
	reloadGate = nil
	shouldPanic = true
	mu.Unlock()

	test.Tap(reloadBtn)
	waitForCondition(t, 2*time.Second, func() bool {
		return !reloadBtn.Disabled() && strings.Contains(latestStatus(), "recovered panic: boom reload")
	})
	if syncCalls.Load() != 1 {
		t.Fatalf("expected onSyncPlugins not called after panicked reload, got %d", syncCalls.Load())
	}

	// 3. Closing the tab while a reload is in-flight still completes onSyncPlugins safely without panic.
	nextGate := make(chan struct{})
	mu.Lock()
	reloadGate = nextGate
	shouldPanic = false
	reloadErr = nil
	mu.Unlock()

	test.Tap(reloadBtn)
	select {
	case <-reloadStart:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for third async reload start")
	}
	cleanup()
	close(nextGate)

	waitForCondition(t, 2*time.Second, func() bool {
		return syncCalls.Load() == 2
	})
}

func TestPluginsTabAsyncToggleAndWasmUninstall(t *testing.T) {
	a := test.NewApp()
	t.Cleanup(a.Quit)
	win := a.NewWindow("Async Toggle & Uninstall Test")
	t.Cleanup(win.Close)

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core) error = %v", err)
	}
	obsProv := obs.New(secrets.NewMemoryStore())
	if err := reg.RegisterProvider(obsProv); err != nil {
		t.Fatalf("RegisterProvider(obs) error = %v", err)
	}
	obsName := obsProv.Manifests()[0].Name
	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	wasmCtrl := &asyncTestWasmCtrl{
		defaultDir: t.TempDir(),
		plugins: []wasmplugin.PluginStatus{
			{
				UUID:    "com.test.wasm.async",
				Name:    "Async Wasm",
				Version: "1.0.0",
				Path:    "async.wasm",
				State:   wasmplugin.StatusRunning,
			},
		},
		uninstallHit:  make(chan string, 1),
		uninstallGate: make(chan struct{}),
	}

	var (
		mu          sync.Mutex
		toggleStart = make(chan bool, 2)
		toggleGate  = make(chan struct{})
		toggleErr   error
		uiEnabled   atomic.Int32
		syncCalls   atomic.Int32
		statuses    []string
	)
	onSetPluginEnabled := func(pid string, enabled bool) error {
		toggleStart <- enabled
		mu.Lock()
		gate := toggleGate
		retErr := toggleErr
		mu.Unlock()
		if gate != nil {
			<-gate
		}
		if retErr != nil {
			return retErr
		}
		return eng.SetPluginEnabled(pid, enabled)
	}
	onPluginEnabledUI := func(_ string, _ bool) {
		uiEnabled.Add(1)
	}
	onSyncPlugins := func() error {
		syncCalls.Add(1)
		return nil
	}
	onStatus := func(msg string) {
		mu.Lock()
		statuses = append(statuses, msg)
		mu.Unlock()
	}

	tabObj, cleanup := buildPluginsSettingsTab(
		win,
		eng,
		nil,
		wasmCtrl,
		nil,
		nil,
		nil,
		nil,
		onSyncPlugins,
		nil,
		onSetPluginEnabled,
		onPluginEnabledUI,
		onStatus,
	)
	t.Cleanup(cleanup)

	// 1. Toggle OBS checkbox off asynchronously.
	obsChk := findUICheck(tabObj, obsName)
	if obsChk == nil {
		t.Fatalf("expected %q plugin checkbox", obsName)
	}
	obsChk.SetChecked(false)
	select {
	case got := <-toggleStart:
		if got {
			t.Fatal("expected toggleStart=false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async SetPluginEnabled")
	}
	if !obsChk.Disabled() {
		t.Fatal("expected plugin checkbox disabled while toggle is in-flight")
	}
	close(toggleGate)
	waitForCondition(t, 2*time.Second, func() bool {
		return uiEnabled.Load() == 1 && !eng.IsPluginEnabled(obs.PluginUUID)
	})

	// 2. Error when toggling back on reverts checkbox state cleanly.
	mu.Lock()
	toggleGate = nil
	toggleErr = errors.New("toggle boom")
	mu.Unlock()
	obsChk = findUICheck(tabObj, obsName)
	if obsChk == nil {
		t.Fatalf("expected %q checkbox after rebuild", obsName)
	}
	obsChk.SetChecked(true)
	waitForCondition(t, 2*time.Second, func() bool {
		cur := findUICheck(tabObj, obsName)
		return cur != nil && !cur.Checked && !cur.Disabled()
	})

	// 3. Uninstall WASM plugin runs asynchronously off UI thread.
	uninstBtn := findUIButton(tabObj, "Uninstall")
	if uninstBtn == nil {
		t.Fatal("expected Uninstall button for managed WASM plugin")
	}
	test.Tap(uninstBtn)
	select {
	case gotUUID := <-wasmCtrl.uninstallHit:
		if gotUUID != "com.test.wasm.async" {
			t.Fatalf("UninstallPlugin(%q), want com.test.wasm.async", gotUUID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async UninstallPlugin")
	}
	if !uninstBtn.Disabled() {
		t.Fatal("expected Uninstall button disabled while uninstall is in-flight")
	}
	wasmCtrl.setPlugins(nil)
	close(wasmCtrl.uninstallGate)

	waitForCondition(t, 2*time.Second, func() bool {
		return syncCalls.Load() == 1 && findUIButton(tabObj, "Uninstall") == nil
	})
}
