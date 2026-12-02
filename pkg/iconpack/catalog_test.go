package iconpack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestCatalogFetchRemoteAndFallback(t *testing.T) {
	ctx := context.Background()

	// Offline / HTTP 500 falls back cleanly to embedded curated_fallback.json.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer errSrv.Close()

	client := &CatalogClient{
		CatalogURL:         errSrv.URL + "/iconpacks.json",
		HTTPClient:         errSrv.Client(),
		AllowInsecureTests: true,
	}
	entries, fromFallback, err := client.Fetch(ctx, true)
	if err != nil {
		t.Fatalf("Fetch(fallback) error = %v", err)
	}
	if !fromFallback || len(entries) != 10 {
		t.Fatalf("expected fromFallback=true and 10 curated fallback entries, got fallback=%v len=%d", fromFallback, len(entries))
	}

	// Remote catalog returns live entries and caches them.
	payload := map[string]any{
		"version": 1,
		"packs": []CatalogEntry{
			{
				ID:          "beta-pack",
				Name:        "Beta Pack",
				Version:     "1.0.0",
				Author:      "Test",
				License:     "MIT",
				Attribution: "Test (MIT)",
				Category:    "UI",
				Description: "Beta",
				IconCount:   5,
				SizeBytes:   123,
				DownloadURL: "https://example.com/beta.pciconpack",
				SHA256:      strings.Repeat("a", 64),
			},
			{
				ID:          "alpha-pack",
				Name:        "Alpha Pack",
				Version:     "1.0.0",
				Author:      "Test",
				License:     "CC0-1.0",
				Attribution: "Test (CC0)",
				Category:    "UI",
				Description: "Alpha",
				Featured:    true,
				IconCount:   10,
				SizeBytes:   456,
				DownloadURL: "https://example.com/alpha.pciconpack",
				SHA256:      strings.Repeat("b", 64),
			},
		},
	}
	rawJSON, _ := json.Marshal(payload)

	hits := 0
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write(rawJSON)
	}))
	defer okSrv.Close()

	liveClient := &CatalogClient{
		CatalogURL:         okSrv.URL + "/iconpacks.json",
		HTTPClient:         okSrv.Client(),
		AllowInsecureTests: true,
	}
	liveEntries, fromFB, err := liveClient.Fetch(ctx, false)
	if err != nil || fromFB || len(liveEntries) != 2 {
		t.Fatalf("Fetch(live) = (len=%d, fb=%v, err=%v)", len(liveEntries), fromFB, err)
	}
	if liveEntries[0].ID != "alpha-pack" {
		t.Fatalf("expected featured alpha-pack sorted first, got %q", liveEntries[0].ID)
	}
	// Cached hit should not hit server again.
	if _, _, err := liveClient.Fetch(ctx, false); err != nil || hits != 1 {
		t.Fatalf("expected cached hit without extra HTTP request, hits=%d err=%v", hits, err)
	}
}

func TestCatalogDownloadAndSHA256Verification(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	srcDir := filepath.Join(tmp, "src")
	writeTestFile(t, filepath.Join(srcDir, "spark.svg"), `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><rect x="4" y="4" width="16" height="16"/></svg>`)
	zipPath := filepath.Join(tmp, "test-pack.pciconpack")
	if err := ExportPack(srcDir, Manifest{
		ID:          "test-pack",
		Name:        "Test Pack",
		Version:     "1.0.0",
		Author:      "Tester",
		License:     "CC0-1.0",
		Attribution: "Tester (CC0)",
		Icons: []IconEntry{
			{ID: "spark", Name: "Spark", File: "spark.svg", Category: "General", Tags: []string{"zap"}},
		},
	}, "CC0 Public Domain", zipPath); err != nil {
		t.Fatalf("ExportPack() error = %v", err)
	}
	zipBytes := readTestBytes(t, zipPath)
	sum := sha256.Sum256(zipBytes)
	goodSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pack.pciconpack":
			_, _ = w.Write(zipBytes)
		case "/icon.svg":
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="8"/></svg>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &CatalogClient{
		HTTPClient:         srv.Client(),
		AllowInsecureTests: true,
	}

	packsDir := filepath.Join(tmp, "iconpacks")
	mgr := NewManager(packsDir)

	// Mismatched SHA-256 must fail cleanly and not install.
	badEntry := CatalogEntry{
		ID:          "test-pack",
		Name:        "Test Pack",
		DownloadURL: srv.URL + "/pack.pciconpack",
		SHA256:      strings.Repeat("0", 64),
	}
	if _, err := mgr.InstallFromCatalog(ctx, client, badEntry); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected sha256 mismatch error, got %v", err)
	}
	if len(mgr.ListPacks()) != 0 {
		t.Fatal("expected zero packs installed after sha256 mismatch")
	}

	// Valid SHA-256 installs cleanly.
	goodEntry := badEntry
	goodEntry.SHA256 = goodSHA
	goodEntry.IconURL = srv.URL + "/icon.svg"
	installed, err := mgr.InstallFromCatalog(ctx, client, goodEntry)
	if err != nil {
		t.Fatalf("InstallFromCatalog(good) error = %v", err)
	}
	if installed.Manifest.ID != "test-pack" || len(installed.Manifest.Icons) != 1 {
		t.Fatalf("unexpected installed pack: %+v", installed.Manifest)
	}
	iconBytes, _, err := client.FetchIcon(ctx, goodEntry)
	if err != nil || !strings.Contains(string(iconBytes), "<svg") {
		t.Fatalf("FetchIcon() failed: len=%d err=%v", len(iconBytes), err)
	}
}
