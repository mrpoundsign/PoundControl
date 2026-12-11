package pluginmgr

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mrpoundsign/PoundControl/pkg/plugin"
)

func signTestCuratedDoc(t *testing.T, priv ed25519.PrivateKey, doc any) []byte {
	t.Helper()
	payload, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("Marshal(payload) error = %v", err)
	}
	sig := ed25519.Sign(priv, payload)
	out, err := json.Marshal(map[string]any{
		"payload":   payload,
		"signature": sig,
	})
	if err != nil {
		t.Fatalf("Marshal(envelope) error = %v", err)
	}
	return out
}

func TestCuratedClientFetchCacheAndFallback(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	var (
		catalogHits atomic.Int32
		failMode    atomic.Bool
	)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			catalogHits.Add(1)
			if failMode.Load() {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(signTestCuratedDoc(t, priv, map[string]any{
				"version": 1,
				"plugins": []map[string]any{
					{
						"id":          "com.example.zeta",
						"name":        "Zeta Tool",
						"kind":        "sdplugin",
						"author":      "DevZ",
						"category":    "Utilities",
						"description": "Utility tool",
						"repository":  "https://github.com/example/zeta",
						"featured":    false,
					},
					{
						"id":           "com.github.mrpoundsign.poundcontrol.twitch",
						"name":         "Twitch",
						"kind":         "wasm",
						"author":       "PoundControl",
						"category":     "Streaming",
						"description":  "Twitch controls",
						"repository":   "https://github.com/mrpoundsign/PoundControl-Twitch",
						"assetName":    "poundcontrol-twitch.wasm",
						"icon":         srvURL + "/logo.svg",
						"allowedHosts": []string{"id.twitch.tv", "api.twitch.tv"},
						"featured":     true,
					},
					{
						"id":   "com.example.invalidkind",
						"name": "Bad Kind",
						"kind": "python",
					},
					{
						"id":   "COM.EXAMPLE.ZETA",
						"name": "Duplicate Zeta",
						"kind": "wasm",
					},
				},
			}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	client := &CuratedClient{
		CatalogURL: srv.URL + "/catalog.json",
		PublicKey:  base64.RawURLEncoding.EncodeToString(pub),
		HTTPClient: srv.Client(),
	}

	entries, fromFallback, err := client.Fetch(context.Background(), false)
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if fromFallback {
		t.Fatal("expected remote fetch, got fallback")
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 valid unique entries, got %d (%+v)", len(entries), entries)
	}
	// Featured entry sorts first.
	if entries[0].ID != "com.github.mrpoundsign.poundcontrol.twitch" || !entries[0].Featured {
		t.Fatalf("expected featured Twitch entry first, got %+v", entries)
	}

	// Second call within TTL uses cache.
	_, _, err = client.Fetch(context.Background(), false)
	if err != nil {
		t.Fatalf("cached Fetch() error = %v", err)
	}
	if hits := catalogHits.Load(); hits != 1 {
		t.Fatalf("expected 1 remote hit due to TTL cache, got %d", hits)
	}

	// Force refresh with failing upstream falls back to embedded curated_fallback.json.
	failMode.Store(true)
	fbEntries, fbUsed, err := client.Fetch(context.Background(), true)
	if err != nil {
		t.Fatalf("fallback Fetch() error = %v", err)
	}
	if !fbUsed {
		t.Fatal("expected fromFallback=true when remote fails")
	}
	if len(fbEntries) < 2 {
		t.Fatalf("expected at least 2 embedded fallback entries, got %+v", fbEntries)
	}
	foundByID := make(map[string]CuratedEntry, len(fbEntries))
	for _, e := range fbEntries {
		foundByID[e.ID] = e
	}
	for _, wantID := range []string{
		"com.github.mrpoundsign.poundcontrol.nvidiabroadcast",
		"com.github.mrpoundsign.towncrier.wasm",
		"com.github.mrpoundsign.poundcontrol.twitch",
	} {
		e, ok := foundByID[wantID]
		if !ok || !e.Featured {
			t.Fatalf("expected featured fallback entry %q, got %+v", wantID, fbEntries)
		}
	}
}

func TestCuratedClientRejectsInvalidSignatures(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey(other) error = %v", err)
	}

	validDoc := map[string]any{
		"version": 1,
		"plugins": []map[string]any{
			{
				"id":         "com.github.mrpoundsign.poundcontrol.twitch",
				"name":       "Twitch",
				"kind":       "wasm",
				"repository": "https://github.com/mrpoundsign/PoundControl-Twitch",
				"assetName":  "poundcontrol-twitch.wasm",
			},
		},
	}

	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch mode.Load() {
		case 0:
			// Unsigned raw JSON
			_ = json.NewEncoder(w).Encode(validDoc)
		case 1:
			// Tampered payload
			payload, _ := json.Marshal(validDoc)
			sig := ed25519.Sign(priv, payload)
			payload = append(payload, ' ')
			_ = json.NewEncoder(w).Encode(map[string]any{
				"payload":   payload,
				"signature": sig,
			})
		case 2:
			// Signed by wrong private key
			_, _ = w.Write(signTestCuratedDoc(t, otherPriv, validDoc))
		}
	}))
	defer srv.Close()

	client := &CuratedClient{
		CatalogURL: srv.URL + "/catalog.json",
		PublicKey:  base64.RawURLEncoding.EncodeToString(pub),
		HTTPClient: srv.Client(),
	}

	for tc := range int32(3) {
		mode.Store(tc)
		entries, fromFallback, fetchErr := client.Fetch(context.Background(), true)
		if fetchErr == nil || !strings.Contains(fetchErr.Error(), "signature") {
			t.Fatalf("case %d: expected signature error, got entries=%d err=%v", tc, len(entries), fetchErr)
		}
		if fromFallback {
			t.Fatalf("case %d: must fail closed rather than falling back on invalid remote signature", tc)
		}
	}
}

func TestCuratedClientFetchIconDetailsAndFilter(t *testing.T) {
	var iconHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/logo.svg":
			iconHits.Add(1)
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24"/></svg>`))
		case "/repos/mrpoundsign/PoundControl-Twitch":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"stargazers_count": 42,
				"default_branch":   "main",
				"license":          map[string]any{"spdx_id": "MIT"},
			})
		case "/repos/mrpoundsign/PoundControl-Twitch/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.1.0",
				"body":     "Initial release",
			})
		case "/repos/mrpoundsign/PoundControl-Twitch/readme":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<p>Twitch README</p>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &CuratedClient{
		GitHubAPIBaseURL: srv.URL,
		HTTPClient:       srv.Client(),
	}

	entry := CuratedEntry{
		ID:          "com.github.mrpoundsign.poundcontrol.twitch",
		Name:        "Twitch",
		Kind:        plugin.ProviderWasm,
		Author:      "PoundControl",
		Category:    "Streaming",
		Description: "Twitch controls",
		Repository:  "https://github.com/mrpoundsign/PoundControl-Twitch",
		IconURL:     srv.URL + "/logo.svg",
	}

	raw, ctype, err := client.FetchIcon(context.Background(), entry)
	if err != nil {
		t.Fatalf("FetchIcon() error = %v", err)
	}
	if !strings.Contains(ctype, "svg") || !strings.Contains(string(raw), "<svg") {
		t.Fatalf("unexpected icon response: ctype=%q body=%q", ctype, string(raw))
	}
	// Cached hit
	if _, _, err := client.FetchIcon(context.Background(), entry); err != nil {
		t.Fatalf("cached FetchIcon() error = %v", err)
	}
	if iconHits.Load() != 1 {
		t.Fatalf("expected 1 icon fetch due to cache, got %d", iconHits.Load())
	}

	// Reject javascript:/file: icon URLs.
	if _, _, err := client.FetchIcon(context.Background(), CuratedEntry{IconURL: "file:///etc/passwd"}); err == nil {
		t.Fatal("expected unsupported icon scheme error")
	}

	details := client.FetchPluginDetails(context.Background(), entry)
	if details.Stars != 42 || details.License != "MIT" || details.LatestVersion != "0.1.0" || !strings.Contains(details.ReadmeHTML, "Twitch README") {
		t.Fatalf("unexpected plugin details: %+v", details)
	}

	entries := []CuratedEntry{
		entry,
		{ID: "com.example.obs", Name: "OBS Helper", Kind: plugin.ProviderStreamDeck, Author: "Someone", Category: "Video"},
	}
	if got := FilterCurated(entries, "wasm"); len(got) != 1 || got[0].ID != entry.ID {
		t.Fatalf("FilterCurated('wasm') = %+v", got)
	}
	if got := FilterCurated(entries, "video"); len(got) != 1 || got[0].ID != "com.example.obs" {
		t.Fatalf("FilterCurated('video') = %+v", got)
	}
}
