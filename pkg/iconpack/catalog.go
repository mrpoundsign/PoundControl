package iconpack

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// DefaultCuratedCatalogURL is the signed curated icon pack catalog published in mrpoundsign/PoundControl-Plugins releases.
const DefaultCuratedCatalogURL = "https://github.com/mrpoundsign/PoundControl-Plugins/releases/latest/download/iconpacks.json"

const (
	maxCatalogBytes  = 4 * 1024 * 1024
	maxIconBytes     = 2 * 1024 * 1024
	maxDownloadBytes = 64 * 1024 * 1024
	catalogCacheTTL  = 5 * time.Minute
)

//go:embed public.key
var embeddedCatalogPublicKey string

//go:embed curated_fallback.json
var curatedFallbackJSON []byte

type cachedIcon struct {
	data        []byte
	contentType string
}

// CatalogClient fetches, caches, and downloads verified curated icon packs from iconpacks.json.
type CatalogClient struct {
	CatalogURL         string
	PublicKey          string
	HTTPClient         *http.Client
	AllowInsecureTests bool

	mu        sync.Mutex
	cached    []CatalogEntry
	fetchedAt time.Time
	iconCache map[string]cachedIcon
}

// NewCatalogClient constructs a CatalogClient targeting the official PoundControl-Plugins icon pack catalog.
func NewCatalogClient() *CatalogClient {
	return &CatalogClient{
		CatalogURL: DefaultCuratedCatalogURL,
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *CatalogClient) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (c *CatalogClient) catalogURL() string {
	if c != nil && strings.TrimSpace(c.CatalogURL) != "" {
		return strings.TrimSpace(c.CatalogURL)
	}
	return DefaultCuratedCatalogURL
}

func (c *CatalogClient) publicKey() string {
	if c != nil && strings.TrimSpace(c.PublicKey) != "" {
		return strings.TrimSpace(c.PublicKey)
	}
	return embeddedCatalogPublicKey
}

// Fetch retrieves and parses iconpacks.json, falling back to the embedded snapshot when offline.
func (c *CatalogClient) Fetch(ctx context.Context, forceRefresh bool) (entries []CatalogEntry, fromFallback bool, err error) {
	c.mu.Lock()
	if !forceRefresh && len(c.cached) > 0 && time.Since(c.fetchedAt) < catalogCacheTTL {
		out := slices.Clone(c.cached)
		c.mu.Unlock()
		return out, false, nil
	}
	c.mu.Unlock()

	if raw, ok, remErr := c.fetchRemote(ctx); remErr == nil && ok {
		payload, sigErr := verifySignedCatalog(raw, c.publicKey())
		if sigErr != nil {
			return nil, false, sigErr
		}
		remote, parseErr := parseCatalogJSON(payload)
		if parseErr != nil {
			return nil, false, parseErr
		}
		c.mu.Lock()
		c.cached = slices.Clone(remote)
		c.fetchedAt = time.Now()
		c.mu.Unlock()
		return remote, false, nil
	}

	payload, sigErr := verifySignedCatalog(curatedFallbackJSON, embeddedCatalogPublicKey)
	if sigErr != nil {
		return nil, true, fmt.Errorf("verify embedded fallback icon pack catalog: %w", sigErr)
	}
	fallback, fbErr := parseCatalogJSON(payload)
	if fbErr != nil {
		return nil, true, fmt.Errorf("parse embedded fallback icon pack catalog: %w", fbErr)
	}
	return fallback, true, nil
}

func (c *CatalogClient) fetchRemote(ctx context.Context) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.catalogURL(), nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", "PoundControl-IconPack-Client")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("icon pack catalog returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(raw) > maxCatalogBytes {
		return nil, false, errors.New("icon pack catalog exceeds size limit")
	}
	return raw, true, nil
}

func verifySignedCatalog(raw []byte, pubKeyB64 string) ([]byte, error) {
	var env struct {
		Payload   []byte `json:"payload"`
		Signature []byte `json:"signature"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, errors.New("invalid icon pack catalog signature")
	}
	key, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(pubKeyB64))
	if err != nil || len(key) != ed25519.PublicKeySize || len(env.Payload) == 0 || !ed25519.Verify(key, env.Payload, env.Signature) {
		return nil, errors.New("invalid icon pack catalog signature")
	}
	return env.Payload, nil
}

// FetchIcon downloads and caches the preview icon for a curated pack entry.
func (c *CatalogClient) FetchIcon(ctx context.Context, entry CatalogEntry) ([]byte, string, error) {
	iconURL := strings.TrimSpace(entry.IconURL)
	if iconURL == "" {
		return nil, "", errors.New("curated icon pack has no preview icon URL")
	}
	if err := c.validateURL(iconURL); err != nil {
		return nil, "", err
	}

	c.mu.Lock()
	if cached, ok := c.iconCache[iconURL]; ok {
		c.mu.Unlock()
		return slices.Clone(cached.data), cached.contentType, nil
	}
	c.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, iconURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "PoundControl-IconPack-Client")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("preview icon returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxIconBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxIconBytes {
		return nil, "", errors.New("preview icon exceeds 2 MiB limit")
	}
	ctype := strings.TrimSpace(resp.Header.Get("Content-Type"))

	c.mu.Lock()
	if c.iconCache == nil {
		c.iconCache = make(map[string]cachedIcon)
	}
	c.iconCache[iconURL] = cachedIcon{
		data:        slices.Clone(data),
		contentType: ctype,
	}
	c.mu.Unlock()
	return data, ctype, nil
}

// DownloadPack downloads entry.DownloadURL to dstPath, strictly verifying entry.SHA256 before moving into place.
func (c *CatalogClient) DownloadPack(ctx context.Context, entry CatalogEntry, dstPath string) error {
	dlURL := strings.TrimSpace(entry.DownloadURL)
	if dlURL == "" {
		return errors.New("curated icon pack has no download_url")
	}
	if err := c.validateURL(dlURL); err != nil {
		return err
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(entry.SHA256))
	if len(expectedSHA) != 64 {
		return errors.New("curated icon pack is missing a valid 64-char sha256 digest")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "PoundControl-IconPack-Client")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download icon pack returned HTTP %d", resp.StatusCode)
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return fmt.Errorf("create download directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".packdl-*")
	if err != nil {
		return fmt.Errorf("create temp download file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	limited := io.LimitReader(resp.Body, maxDownloadBytes+1)
	n, err := io.Copy(io.MultiWriter(tmp, h), limited)
	if closeErr := tmp.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("download icon pack: %w", err)
	}
	if n > maxDownloadBytes {
		return fmt.Errorf("icon pack download exceeds %d MiB limit", maxDownloadBytes/(1024*1024))
	}

	actualSHA := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(actualSHA, expectedSHA) {
		return fmt.Errorf("sha256 mismatch for %s: got %s, want %s", entry.ID, actualSHA, expectedSHA)
	}

	if err := os.Rename(tmpPath, dstPath); err != nil {
		return fmt.Errorf("finalize downloaded pack: %w", err)
	}
	cleanupTmp = false
	return nil
}

func (c *CatalogClient) validateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL %q: %w", raw, err)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		host := strings.ToLower(u.Hostname())
		if c != nil && c.AllowInsecureTests && (host == "127.0.0.1" || host == "localhost" || host == "::1") {
			return nil
		}
		return fmt.Errorf("insecure http:// URL not allowed: %s", raw)
	default:
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
}

// FilterCatalog filters catalog entries by query across Name, ID, Author, Category, Description, and License.
func FilterCatalog(entries []CatalogEntry, query string) []CatalogEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return slices.Clone(entries)
	}
	out := make([]CatalogEntry, 0, len(entries))
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.Name), q) ||
			strings.Contains(strings.ToLower(e.ID), q) ||
			strings.Contains(strings.ToLower(e.Author), q) ||
			strings.Contains(strings.ToLower(e.Category), q) ||
			strings.Contains(strings.ToLower(e.Description), q) ||
			strings.Contains(strings.ToLower(e.License), q) {
			out = append(out, e)
		}
	}
	return out
}

func parseCatalogJSON(raw []byte) ([]CatalogEntry, error) {
	var doc struct {
		Version int            `json:"version"`
		Packs   []CatalogEntry `json:"packs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse icon pack catalog JSON: %w", err)
	}
	seen := make(map[string]struct{}, len(doc.Packs))
	out := make([]CatalogEntry, 0, len(doc.Packs))
	for _, e := range doc.Packs {
		e.ID = strings.TrimSpace(e.ID)
		e.Name = strings.TrimSpace(e.Name)
		e.Version = strings.TrimSpace(e.Version)
		e.Author = strings.TrimSpace(e.Author)
		e.License = strings.TrimSpace(e.License)
		e.Attribution = strings.TrimSpace(e.Attribution)
		e.Category = strings.TrimSpace(e.Category)
		e.Description = strings.TrimSpace(e.Description)
		e.Homepage = strings.TrimSpace(e.Homepage)
		e.IconURL = strings.TrimSpace(e.IconURL)
		e.DownloadURL = strings.TrimSpace(e.DownloadURL)
		e.SHA256 = strings.ToLower(strings.TrimSpace(e.SHA256))
		if e.ID == "" {
			continue
		}
		key := strings.ToLower(e.ID)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if e.Name == "" {
			e.Name = e.ID
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b CatalogEntry) int {
		if a.Featured != b.Featured {
			if a.Featured {
				return -1
			}
			return 1
		}
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}
