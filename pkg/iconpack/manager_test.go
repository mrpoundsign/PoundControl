package iconpack

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v", p, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", p, err)
	}
}

func readTestBytes(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", p, err)
	}
	return b
}

func TestManagerInstallSearchTintMaterializeAndUninstall(t *testing.T) {
	tmp := t.TempDir()
	packsDir := filepath.Join(tmp, "iconpacks")
	assetsDir := filepath.Join(tmp, "assets")
	mgr := NewManager(packsDir)

	var changes atomic.Int32
	unsub := mgr.Subscribe(func() { changes.Add(1) })
	defer unsub()

	// Build a local pack folder with native pack.json + LICENSE.
	srcPack := filepath.Join(tmp, "src-lucide")
	writeTestFile(t, filepath.Join(srcPack, "LICENSE"), "ISC License")
	writeTestFile(t, filepath.Join(srcPack, "icons", "mic-off.svg"),
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M2 2l20 20"/></svg>`)
	writeTestFile(t, filepath.Join(srcPack, "icons", "volume-2.svg"),
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="4" y="6" width="8" height="12"/></svg>`)
	manifest := Manifest{
		SchemaVersion: 1,
		ID:            "demo-icons",
		Name:          "Demo Icons",
		Version:       "1.0.0",
		Author:        "Demo",
		License:       "ISC",
		Attribution:   "Demo (ISC)",
		Icons: []IconEntry{
			{ID: "mic-off", Name: "Mic Off", File: "icons/mic-off.svg", Category: "Audio", Tags: []string{"mute", "microphone", "silence"}},
			{ID: "volume-2", Name: "Volume High", File: "icons/volume-2.svg", Category: "Audio", Tags: []string{"speaker", "sound"}},
		},
	}
	manBytes, _ := json.MarshalIndent(manifest, "", "  ")
	writeTestFile(t, filepath.Join(srcPack, "pack.json"), string(manBytes))

	installed, err := mgr.InstallFromFolder(srcPack)
	if err != nil {
		t.Fatalf("InstallFromFolder() error = %v", err)
	}
	if installed.Manifest.ID != "demo-icons" || installed.LicenseText != "ISC License" {
		t.Fatalf("unexpected installed pack: %+v", installed)
	}
	if changes.Load() != 1 {
		t.Fatalf("expected 1 subscriber notification, got %d", changes.Load())
	}

	// Tag search finds mic-off for "mute".
	results := mgr.Search(SearchOptions{Query: "mute"})
	if len(results) != 1 || results[0].Entry.ID != "mic-off" {
		t.Fatalf("Search('mute') = %+v, want [mic-off]", results)
	}

	// Categories lists Audio.
	cats := mgr.Categories("demo-icons")
	if len(cats) != 1 || cats[0] != "Audio" {
		t.Fatalf("Categories() = %+v, want [Audio]", cats)
	}

	// Materialize with Sky Blue tint into assetsDir.
	matPath, err := mgr.MaterializeIcon("demo-icons", "mic-off", "#38BDF8", assetsDir)
	if err != nil {
		t.Fatalf("MaterializeIcon() error = %v", err)
	}
	matSVG := string(readTestBytes(t, matPath))
	if !strings.Contains(matSVG, `stroke="#38BDF8"`) {
		t.Fatalf("expected tinted stroke #38BDF8 in materialized SVG, got %s", matSVG)
	}

	// Uninstalling the pack leaves already-materialized asset file intact on disk.
	if err := mgr.Uninstall("demo-icons"); err != nil {
		t.Fatalf("Uninstall() error = %v", err)
	}
	if len(mgr.ListPacks()) != 0 {
		t.Fatal("expected 0 packs after uninstall")
	}
	if _, err := os.Stat(matPath); err != nil {
		t.Fatalf("expected materialized button asset %q to survive pack uninstall: %v", matPath, err)
	}
}

func TestInstallElgatoAndRawPacksPlusZipSlipRejection(t *testing.T) {
	tmp := t.TempDir()
	mgr := NewManager(filepath.Join(tmp, "iconpacks"))

	// 1. Elgato .streamDeckIconPack archive (nested under root folder).
	elgatoZip := filepath.Join(tmp, "sample.streamDeckIconPack")
	zwf, err := os.Create(elgatoZip)
	if err != nil {
		t.Fatalf("Create(elgatoZip) error = %v", err)
	}
	zw := zip.NewWriter(zwf)
	writeZipEntry := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create(%q) error = %v", name, err)
		}
		_, _ = w.Write([]byte(body))
	}
	writeZipEntry("com.example.pack.sdIconPack/manifest.json", `{"Name":"Example SD Pack","Author":"ElgatoUser","Version":"1.2"}`)
	writeZipEntry("com.example.pack.sdIconPack/icons.json", `[{"path":"live.svg","name":"Go Live","tags":["stream","broadcast"]}]`)
	writeZipEntry("com.example.pack.sdIconPack/icons/live.svg", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><circle cx="12" cy="12" r="8"/></svg>`)
	_ = zw.Close()
	_ = zwf.Close()

	sdPack, err := mgr.InstallFromArchive(elgatoZip)
	if err != nil {
		t.Fatalf("InstallFromArchive(.streamDeckIconPack) error = %v", err)
	}
	if sdPack.Manifest.Name != "Example SD Pack" || len(sdPack.Manifest.Icons) != 1 {
		t.Fatalf("unexpected converted Elgato pack: %+v", sdPack.Manifest)
	}
	if got := mgr.Search(SearchOptions{Query: "broadcast"}); len(got) != 1 || got[0].PackID != sdPack.Manifest.ID {
		t.Fatalf("expected tag 'broadcast' searchable from Elgato icons.json, got %+v", got)
	}

	// 2. Raw folder of SVGs (subfolders become categories) -> ScanFolderForExport + ExportPack + InstallFromArchive.
	rawFolder := filepath.Join(tmp, "My Custom Icons")
	writeTestFile(t, filepath.Join(rawFolder, "Media", "play-clip.svg"),
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><polygon points="6,4 20,12 6,20"/></svg>`)
	scanned, err := ScanFolderForExport(rawFolder)
	if err != nil {
		t.Fatalf("ScanFolderForExport() error = %v", err)
	}
	if len(scanned) != 1 || scanned[0].Category != "Media" || scanned[0].ID != "play-clip" {
		t.Fatalf("unexpected scanned entries: %+v", scanned)
	}

	exportedZip := filepath.Join(tmp, "my-custom.pciconpack")
	if err := ExportPack(rawFolder, Manifest{
		ID:          "my-custom",
		Name:        "My Custom",
		Version:     "1.0.0",
		Author:      "Creator",
		License:     "CC0-1.0",
		Attribution: "Creator (CC0)",
		Icons:       scanned,
	}, "CC0 1.0", exportedZip); err != nil {
		t.Fatalf("ExportPack() error = %v", err)
	}
	reimported, err := mgr.InstallFromArchive(exportedZip)
	if err != nil {
		t.Fatalf("InstallFromArchive(exported) error = %v", err)
	}
	if reimported.Manifest.ID != "my-custom" || reimported.LicenseText != "CC0 1.0" {
		t.Fatalf("unexpected reimported pack: %+v", reimported)
	}

	// 3. Zip-slip traversal must be rejected.
	evilZip := filepath.Join(tmp, "evil.zip")
	ef, _ := os.Create(evilZip)
	ez := zip.NewWriter(ef)
	w, _ := ez.Create("../../evil.svg")
	_, _ = w.Write([]byte(`<svg/>`))
	_ = ez.Close()
	_ = ef.Close()
	if _, err := mgr.InstallFromArchive(evilZip); err == nil {
		t.Fatal("expected zip-slip traversal archive to be rejected")
	}
}
