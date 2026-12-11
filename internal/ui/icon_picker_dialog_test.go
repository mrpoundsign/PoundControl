package ui

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2/test"

	"github.com/mrpoundsign/PoundControl/pkg/builtin/core"
	"github.com/mrpoundsign/PoundControl/pkg/deck"
	"github.com/mrpoundsign/PoundControl/pkg/iconpack"
)

func TestInspectorButtonIconAndOverridePersistence(t *testing.T) {
	eng, _, mw := newTestStudio(t)
	tmp := t.TempDir()
	packsDir := filepath.Join(tmp, "iconpacks")
	assetsDir := filepath.Join(tmp, "assets")
	mgr := iconpack.NewManager(packsDir)
	mw.SetIconPackManager(mgr, iconpack.NewCatalogClient())
	mw.inspector.SetAssetsDir(assetsDir)

	c := deck.Coordinates{Row: 0, Col: 0}
	if _, err := eng.AssignKeypadAction(c, core.ActionDelay); err != nil {
		t.Fatalf("AssignKeypadAction() error = %v", err)
	}
	drainUI()
	mw.handleKeyTap(c)
	drainUI()

	if mw.inspector.iconCtrl == nil || mw.inspector.overridePluginIconCheck == nil {
		t.Fatal("expected iconCtrl and overridePluginIconCheck to be initialized for keypad slot")
	}
	if mw.inspector.iconCtrl.pickBtn == nil || mw.inspector.iconCtrl.pickBtn.Hidden {
		t.Fatal("expected Pick... button visible when iconPackMgr is attached")
	}
	if mw.inspector.HasUnsavedSlotChanges() {
		t.Fatal("expected no unsaved changes initially")
	}

	const sampleURI = "data:image/svg+xml;base64,PHN2Zy8+"
	mw.inspector.iconCtrl.SetValue(sampleURI)
	mw.inspector.overridePluginIconCheck.SetChecked(true)
	if !mw.inspector.HasUnsavedSlotChanges() {
		t.Fatal("expected HasUnsavedSlotChanges()=true after editing icon and override flag")
	}

	if !mw.inspector.SaveCurrent() {
		t.Fatal("expected SaveCurrent() to succeed")
	}
	if mw.inspector.HasUnsavedSlotChanges() {
		t.Fatal("expected HasUnsavedSlotChanges()=false immediately after save")
	}

	snap := eng.Snapshot()
	slot := snap.Slots[c.SlotKey()]
	if slot.Config == nil || slot.Config.Icon != sampleURI || !slot.Config.OverridePluginIcon {
		t.Fatalf("unexpected persisted slot icon config: %+v", slot.Config)
	}
}

func TestIconPickerViewSearchTintAndMaterialize(t *testing.T) {
	testApp := test.NewApp()
	t.Cleanup(func() {
		drainUI()
		testApp.Quit()
	})
	win := testApp.NewWindow("Icon Picker Test")
	defer win.Close()

	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src-pack")
	if err := os.MkdirAll(filepath.Join(srcDir, "icons"), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	_ = os.WriteFile(filepath.Join(srcDir, "LICENSE"), []byte("MIT"), 0o600)
	_ = os.WriteFile(filepath.Join(srcDir, "icons", "mic-off.svg"),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M2 2l20 20"/></svg>`), 0o600)
	_ = os.WriteFile(filepath.Join(srcDir, "icons", "bell.svg"),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="6"/></svg>`), 0o600)

	manBytes, _ := json.Marshal(iconpack.Manifest{
		SchemaVersion: 1,
		ID:            "test-ui-pack",
		Name:          "Test UI Pack",
		Version:       "1.0.0",
		Author:        "Tester",
		License:       "MIT",
		Attribution:   "Tester (MIT)",
		Icons: []iconpack.IconEntry{
			{ID: "mic-off", Name: "Mic Off", File: "icons/mic-off.svg", Category: "Media", Tags: []string{"mute", "audio"}},
			{ID: "bell", Name: "Bell", File: "icons/bell.svg", Category: "Alerts", Tags: []string{"notify"}},
		},
	})
	_ = os.WriteFile(filepath.Join(srcDir, "pack.json"), manBytes, 0o600)

	mgr := iconpack.NewManager(filepath.Join(tmp, "iconpacks"))
	if _, err := mgr.InstallFromFolder(srcDir); err != nil {
		t.Fatalf("InstallFromFolder() error = %v", err)
	}

	assetsDir := filepath.Join(tmp, "assets")
	var selectedPath string
	pv := newIconPickerView(iconPickerOptions{
		win:       win,
		mgr:       mgr,
		catalog:   iconpack.NewCatalogClient(),
		assetsDir: func() string { return assetsDir },
		onSelect:  func(p string) { selectedPath = p },
	})
	defer pv.cleanup()

	if len(pv.results) != 2 {
		t.Fatalf("expected 2 initial icons, got %d", len(pv.results))
	}

	pv.searchEntry.SetText("mute")
	if len(pv.results) != 1 || pv.results[0].Entry.ID != "mic-off" {
		t.Fatalf("expected search('mute') -> [mic-off], got %+v", pv.results)
	}

	pv.tintSelect.SetSelected(tintModeCustom)
	pv.tintColorCtrl.SetValue("#38BDF8")
	pv.tiles[0].Tapped(nil)
	if pv.useBtn.Disabled() {
		t.Fatal("expected Use Icon button enabled after selecting a tile")
	}

	pv.applySelection()
	if selectedPath == "" || filepath.Dir(selectedPath) != assetsDir {
		t.Fatalf("expected materialized asset inside %q, got %q", assetsDir, selectedPath)
	}
	raw, err := os.ReadFile(selectedPath)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", selectedPath, err)
	}
	if !strings.Contains(string(raw), `stroke="#38BDF8"`) {
		t.Fatalf("expected tinted stroke #38BDF8 in materialized SVG, got %s", raw)
	}
}

func TestIconPacksViewBuildsAndCleansUp(t *testing.T) {
	testApp := test.NewApp()
	t.Cleanup(func() {
		drainUI()
		testApp.Quit()
	})
	win := testApp.NewWindow("Icon Packs Test")
	defer win.Close()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(signTestUIEnvelope(t, priv, map[string]any{
			"version": 1,
			"packs":   []any{},
		}))
	}))
	defer srv.Close()

	mgr := iconpack.NewManager(filepath.Join(t.TempDir(), "iconpacks"))
	cat := &iconpack.CatalogClient{
		CatalogURL:         srv.URL + "/iconpacks.json",
		PublicKey:          base64.RawURLEncoding.EncodeToString(pub),
		HTTPClient:         srv.Client(),
		AllowInsecureTests: true,
	}

	view, cleanup := buildIconPacksView(win, mgr, cat, nil)
	if view == nil {
		t.Fatal("expected non-nil icon packs view")
	}
	drainUI()
	cleanup()
}
