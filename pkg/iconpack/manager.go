package iconpack

import (
	"archive/zip"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrpoundsign/PoundControl/pkg/tile"
)

const (
	maxArchiveEntries      = 25000
	maxArchiveUncompressed = 256 * 1024 * 1024
	maxArchiveFileBytes    = 16 * 1024 * 1024
)

// Manager indexes installed icon packs, performs tag search, materializes tinted button assets,
// installs/uninstalls packs from archives/folders/catalog, and exports user-created .pciconpack files.
type Manager struct {
	mu       sync.RWMutex
	packsDir string
	packs    map[string]InstalledPack
	order    []string
	subs     map[uint64]func()
	subSeq   uint64
}

// NewManager creates an icon pack manager rooted at packsDir and performs an initial scan.
func NewManager(packsDir string) *Manager {
	m := &Manager{
		packsDir: strings.TrimSpace(packsDir),
		packs:    make(map[string]InstalledPack),
		subs:     make(map[uint64]func()),
	}
	_ = m.Reload()
	return m
}

// PacksDir returns the directory where icon packs are installed.
func (m *Manager) PacksDir() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.packsDir
}

// Subscribe registers a callback invoked whenever installed packs change (install/uninstall/reload).
func (m *Manager) Subscribe(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	m.mu.Lock()
	m.subSeq++
	id := m.subSeq
	m.subs[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.subs, id)
		m.mu.Unlock()
	}
}

func (m *Manager) notify() {
	m.mu.RLock()
	fns := make([]func(), 0, len(m.subs))
	for _, fn := range m.subs {
		fns = append(fns, fn)
	}
	m.mu.RUnlock()
	for _, fn := range fns {
		fn()
	}
}

// Reload rescans packsDir and rebuilds the in-memory pack index.
func (m *Manager) Reload() error {
	m.mu.Lock()
	dir := m.packsDir
	m.mu.Unlock()

	next := make(map[string]InstalledPack)
	if dir != "" {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("read iconpacks dir %q: %w", dir, err)
			}
		} else {
			for _, ent := range entries {
				if !ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
					continue
				}
				packDir := filepath.Join(dir, ent.Name())
				loaded, loadErr := loadInstalledPack(packDir)
				if loadErr != nil {
					continue
				}
				next[loaded.Manifest.ID] = loaded
			}
		}
	}

	order := make([]string, 0, len(next))
	for id := range next {
		order = append(order, id)
	}
	slices.SortFunc(order, func(a, b string) int {
		pa, pb := next[a], next[b]
		if c := cmp.Compare(strings.ToLower(pa.Manifest.Name), strings.ToLower(pb.Manifest.Name)); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})

	m.mu.Lock()
	m.packs = next
	m.order = order
	m.mu.Unlock()
	return nil
}

// ListPacks returns all installed packs sorted deterministically by display name then ID.
func (m *Manager) ListPacks() []InstalledPack {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]InstalledPack, 0, len(m.order))
	for _, id := range m.order {
		if pk, ok := m.packs[id]; ok {
			cp := pk
			cp.Manifest = cloneManifest(pk.Manifest)
			out = append(out, cp)
		}
	}
	return out
}

// GetPack looks up an installed pack by ID.
func (m *Manager) GetPack(id string) (InstalledPack, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	pk, ok := m.packs[strings.TrimSpace(id)]
	if !ok {
		return InstalledPack{}, false
	}
	pk.Manifest = cloneManifest(pk.Manifest)
	return pk, true
}

// Categories returns sorted unique icon categories across packID (or all packs when packID is empty).
func (m *Manager) Categories(packID string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := make(map[string]struct{})
	addPack := func(pk InstalledPack) {
		for _, ic := range pk.Manifest.Icons {
			cat := strings.TrimSpace(ic.Category)
			if cat != "" {
				seen[cat] = struct{}{}
			}
		}
	}
	if pid := strings.TrimSpace(packID); pid != "" {
		if pk, ok := m.packs[pid]; ok {
			addPack(pk)
		}
	} else {
		for _, id := range m.order {
			addPack(m.packs[id])
		}
	}
	out := make([]string, 0, len(seen))
	for cat := range seen {
		out = append(out, cat)
	}
	slices.SortFunc(out, func(a, b string) int {
		return cmp.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	return out
}

// Search searches installed icon packs by query tokens (matching ID, Name, Category, Tags, Author, and PackName),
// optionally filtered by PackID and Category, and returns results ranked by relevance.
func (m *Manager) Search(opts SearchOptions) []IconRef {
	m.mu.RLock()
	defer m.mu.RUnlock()

	filterPack := strings.TrimSpace(opts.PackID)
	filterCat := strings.TrimSpace(opts.Category)
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(opts.Query)))

	type scoredRef struct {
		score int
		ref   IconRef
	}
	var matches []scoredRef

	for _, id := range m.order {
		if filterPack != "" && id != filterPack {
			continue
		}
		pk := m.packs[id]
		packTint := pk.Manifest.IsTintable()
		packNameLower := strings.ToLower(pk.Manifest.Name)

		for _, ic := range pk.Manifest.Icons {
			if filterCat != "" && !strings.EqualFold(strings.TrimSpace(ic.Category), filterCat) {
				continue
			}
			score := scoreIconMatch(ic, packNameLower, tokens)
			if score < 0 {
				continue
			}
			icCopy := ic
			icCopy.Tags = slices.Clone(ic.Tags)
			matches = append(matches, scoredRef{
				score: score,
				ref: IconRef{
					PackID:      pk.Manifest.ID,
					PackName:    pk.Manifest.Name,
					License:     pk.Manifest.License,
					Attribution: pk.Manifest.Attribution,
					PackTint:    packTint,
					Entry:       icCopy,
				},
			})
		}
	}

	if len(tokens) > 0 {
		slices.SortFunc(matches, func(a, b scoredRef) int {
			if c := cmp.Compare(b.score, a.score); c != 0 {
				return c
			}
			if c := cmp.Compare(a.ref.PackID, b.ref.PackID); c != 0 {
				return c
			}
			return cmp.Compare(a.ref.Entry.ID, b.ref.Entry.ID)
		})
	} else {
		slices.SortFunc(matches, func(a, b scoredRef) int {
			if c := cmp.Compare(strings.ToLower(a.ref.PackName), strings.ToLower(b.ref.PackName)); c != 0 {
				return c
			}
			return cmp.Compare(a.ref.Entry.ID, b.ref.Entry.ID)
		})
	}

	limit := opts.Limit
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]IconRef, len(matches))
	for i := range matches {
		out[i] = matches[i].ref
	}
	return out
}

func scoreIconMatch(ic IconEntry, packNameLower string, tokens []string) int {
	if len(tokens) == 0 {
		return 0
	}
	idLower := strings.ToLower(ic.ID)
	nameLower := strings.ToLower(ic.Name)
	catLower := strings.ToLower(ic.Category)
	authorLower := strings.ToLower(ic.Author)
	tagsLower := make([]string, len(ic.Tags))
	for i, t := range ic.Tags {
		tagsLower[i] = strings.ToLower(t)
	}

	totalScore := 0
	for _, tok := range tokens {
		tokScore := -1
		switch {
		case idLower == tok || nameLower == tok:
			tokScore = 100
		case strings.HasPrefix(idLower, tok) || strings.HasPrefix(nameLower, tok):
			tokScore = 70
		case slices.Contains(tagsLower, tok):
			tokScore = 60
		case strings.Contains(idLower, tok) || strings.Contains(nameLower, tok):
			tokScore = 40
		default:
			for _, tag := range tagsLower {
				if strings.HasPrefix(tag, tok) {
					tokScore = max(tokScore, 35)
				} else if strings.Contains(tag, tok) {
					tokScore = max(tokScore, 25)
				}
			}
			if tokScore < 0 && (strings.Contains(catLower, tok) || strings.Contains(authorLower, tok) || strings.Contains(packNameLower, tok)) {
				tokScore = 10
			}
		}
		if tokScore < 0 {
			return -1
		}
		totalScore += tokScore
	}
	return totalScore
}

// ReadIconBytes reads the raw file bytes, lowercase extension (e.g. ".svg"), and tintability of packID/iconID.
func (m *Manager) ReadIconBytes(packID, iconID string) (raw []byte, ext string, tintable bool, err error) {
	m.mu.RLock()
	pk, ok := m.packs[strings.TrimSpace(packID)]
	m.mu.RUnlock()
	if !ok {
		return nil, "", false, fmt.Errorf("icon pack %q is not installed", packID)
	}
	targetID := strings.TrimSpace(iconID)
	var found *IconEntry
	for i := range pk.Manifest.Icons {
		if pk.Manifest.Icons[i].ID == targetID {
			found = &pk.Manifest.Icons[i]
			break
		}
	}
	if found == nil {
		return nil, "", false, fmt.Errorf("icon %q not found in pack %q", iconID, packID)
	}

	resolved, err := resolveSafeSubpath(pk.Dir, found.File)
	if err != nil {
		return nil, "", false, err
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return nil, "", false, fmt.Errorf("read icon %q/%q: %w", packID, iconID, err)
	}
	return data, strings.ToLower(filepath.Ext(resolved)), found.IsTintable(pk.Manifest.IsTintable()), nil
}

// MaterializeIcon reads packID/iconID, optionally tints SVGs with tintHex, and writes it atomically into assetsDir.
// When assetsDir is empty, it returns a base64 data URI.
func (m *Manager) MaterializeIcon(packID, iconID, tintHex, assetsDir string) (string, error) {
	raw, ext, tintable, err := m.ReadIconBytes(packID, iconID)
	if err != nil {
		return "", err
	}
	if ext == ".svg" && tintable && strings.TrimSpace(tintHex) != "" {
		raw = tile.TintSVG(raw, tintHex)
	}
	return tile.ImportImageBytes(assetsDir, ext, raw)
}

// InstallFromCatalog downloads entry via client (verifying SHA-256) and installs it into packsDir.
func (m *Manager) InstallFromCatalog(ctx context.Context, client *CatalogClient, entry CatalogEntry) (InstalledPack, error) {
	if client == nil {
		return InstalledPack{}, errors.New("icon pack catalog client is unavailable")
	}
	packsDir := m.PacksDir()
	if packsDir == "" {
		return InstalledPack{}, errors.New("icon packs directory is not configured")
	}
	if err := os.MkdirAll(packsDir, 0o755); err != nil {
		return InstalledPack{}, fmt.Errorf("create iconpacks directory: %w", err)
	}
	tmpZip, err := os.CreateTemp(packsDir, ".catalog-*.pciconpack")
	if err != nil {
		return InstalledPack{}, fmt.Errorf("create temp download file: %w", err)
	}
	tmpPath := tmpZip.Name()
	_ = tmpZip.Close()
	defer func() { _ = os.Remove(tmpPath) }()

	if err := client.DownloadPack(ctx, entry, tmpPath); err != nil {
		return InstalledPack{}, err
	}
	return m.InstallFromArchive(tmpPath)
}

// InstallFromArchive installs a .pciconpack, .zip, or .streamDeckIconPack archive into packsDir.
func (m *Manager) InstallFromArchive(archivePath string) (InstalledPack, error) {
	cleaned := filepath.Clean(strings.TrimSpace(archivePath))
	if cleaned == "" || cleaned == "." {
		return InstalledPack{}, errors.New("archive path is required")
	}
	zr, err := zip.OpenReader(cleaned)
	if err != nil {
		return InstalledPack{}, fmt.Errorf("open icon pack archive %q: %w", cleaned, err)
	}
	defer func() { _ = zr.Close() }()

	if len(zr.File) == 0 {
		return InstalledPack{}, errors.New("icon pack archive is empty")
	}
	if len(zr.File) > maxArchiveEntries {
		return InstalledPack{}, fmt.Errorf("icon pack archive exceeds %d entries", maxArchiveEntries)
	}

	packsDir := m.PacksDir()
	if packsDir == "" {
		return InstalledPack{}, errors.New("icon packs directory is not configured")
	}
	if err := os.MkdirAll(packsDir, 0o755); err != nil {
		return InstalledPack{}, fmt.Errorf("create iconpacks directory: %w", err)
	}

	stageDir, err := os.MkdirTemp(packsDir, ".stage-*")
	if err != nil {
		return InstalledPack{}, fmt.Errorf("create staging directory: %w", err)
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	prefix := commonZipRootPrefix(zr.File)
	var totalUncompressed uint64
	for _, f := range zr.File {
		rel := strings.TrimPrefix(path.Clean(strings.ReplaceAll(f.Name, "\\", "/")), "/")
		if prefix != "" {
			rel = strings.TrimPrefix(rel, prefix)
		}
		if rel == "" || rel == "." {
			continue
		}
		if strings.HasPrefix(rel, "../") || rel == ".." || path.IsAbs(rel) {
			return InstalledPack{}, fmt.Errorf("unsafe archive entry path %q", f.Name)
		}
		// Skip macOS AppleDouble / metadata clutter.
		if strings.HasPrefix(rel, "__MACOSX/") || strings.HasSuffix(rel, "/.DS_Store") || rel == ".DS_Store" {
			continue
		}
		dstPath, safeErr := resolveSafeSubpath(stageDir, rel)
		if safeErr != nil {
			return InstalledPack{}, safeErr
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(dstPath, 0o755); err != nil {
				return InstalledPack{}, err
			}
			continue
		}
		if f.UncompressedSize64 > maxArchiveFileBytes {
			return InstalledPack{}, fmt.Errorf("archive entry %q exceeds per-file size limit", f.Name)
		}
		totalUncompressed += f.UncompressedSize64
		if totalUncompressed > maxArchiveUncompressed {
			return InstalledPack{}, errors.New("archive uncompressed size exceeds limit")
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return InstalledPack{}, err
		}
		if err := extractZipFileEntry(f, dstPath); err != nil {
			return InstalledPack{}, err
		}
	}

	fallbackName := strings.TrimSuffix(filepath.Base(cleaned), filepath.Ext(cleaned))
	installed, err := m.finalizeStagedPack(stageDir, fallbackName)
	if err != nil {
		return InstalledPack{}, err
	}
	cleanupStage = false
	return installed, nil
}

// InstallFromFolder installs an icon pack from a local folder (native pack.json, Elgato icons.json, or raw SVGs/PNGs).
func (m *Manager) InstallFromFolder(folderPath string) (InstalledPack, error) {
	srcDir := filepath.Clean(strings.TrimSpace(folderPath))
	if srcDir == "" || srcDir == "." {
		return InstalledPack{}, errors.New("folder path is required")
	}
	info, err := os.Stat(srcDir)
	if err != nil {
		return InstalledPack{}, fmt.Errorf("stat folder %q: %w", srcDir, err)
	}
	if !info.IsDir() {
		return InstalledPack{}, fmt.Errorf("path %q is not a directory", srcDir)
	}

	packsDir := m.PacksDir()
	if packsDir == "" {
		return InstalledPack{}, errors.New("icon packs directory is not configured")
	}
	if err := os.MkdirAll(packsDir, 0o755); err != nil {
		return InstalledPack{}, fmt.Errorf("create iconpacks directory: %w", err)
	}

	stageDir, err := os.MkdirTemp(packsDir, ".stage-*")
	if err != nil {
		return InstalledPack{}, fmt.Errorf("create staging directory: %w", err)
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	srcAbs, err := filepath.Abs(srcDir)
	if err != nil {
		srcAbs = srcDir
	}
	var totalBytes uint64
	if err := filepath.WalkDir(srcAbs, func(cur string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(srcAbs, cur)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		base := d.Name()
		if base == ".git" || base == ".DS_Store" || strings.HasPrefix(base, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		dst := filepath.Join(stageDir, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.Size() > maxArchiveFileBytes {
			return fmt.Errorf("file %q exceeds size limit", rel)
		}
		totalBytes += uint64(fi.Size())
		if totalBytes > maxArchiveUncompressed {
			return errors.New("folder total size exceeds limit")
		}
		return copyFileContents(cur, dst)
	}); err != nil {
		return InstalledPack{}, fmt.Errorf("copy folder %q: %w", srcDir, err)
	}

	installed, err := m.finalizeStagedPack(stageDir, filepath.Base(srcAbs))
	if err != nil {
		return InstalledPack{}, err
	}
	cleanupStage = false
	return installed, nil
}

// Uninstall removes an installed icon pack by ID from packsDir and refreshes the index.
func (m *Manager) Uninstall(packID string) error {
	pid := strings.TrimSpace(packID)
	if pid == "" {
		return errors.New("pack ID is required")
	}
	packsDir := m.PacksDir()
	if packsDir == "" {
		return errors.New("icon packs directory is not configured")
	}
	targetDir, err := resolveSafeSubpath(packsDir, Slugify(pid))
	if err != nil {
		return err
	}
	// Also check exact packID dir if its folder differs from Slugify(pid).
	if _, statErr := os.Stat(targetDir); errors.Is(statErr, os.ErrNotExist) {
		if exactDir, safeErr := resolveSafeSubpath(packsDir, pid); safeErr == nil {
			targetDir = exactDir
		}
	}
	if err := os.RemoveAll(targetDir); err != nil {
		return fmt.Errorf("remove icon pack %q: %w", pid, err)
	}
	if err := m.Reload(); err != nil {
		return err
	}
	m.notify()
	return nil
}

// ScanFolderForExport scans srcDir (up to 2 levels deep; immediate subfolders become categories)
// and returns normalized IconEntry metadata ready for editing and exporting as a .pciconpack.
func ScanFolderForExport(srcDir string) ([]IconEntry, error) {
	cleaned := filepath.Clean(strings.TrimSpace(srcDir))
	if cleaned == "" || cleaned == "." {
		return nil, errors.New("source folder path is required")
	}
	info, err := os.Stat(cleaned)
	if err != nil {
		return nil, fmt.Errorf("stat source folder %q: %w", cleaned, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("path %q is not a directory", cleaned)
	}

	type scannedFile struct {
		rel      string
		category string
		stem     string
	}
	var found []scannedFile
	if err := filepath.WalkDir(cleaned, func(cur string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(cleaned, cur)
		if err != nil || rel == "." {
			return err
		}
		slashRel := filepath.ToSlash(rel)
		parts := strings.Split(slashRel, "/")
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || len(parts) >= 2 {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext != ".svg" && ext != ".png" {
			return nil
		}
		cat := "General"
		if len(parts) == 2 {
			cat = TitleFromSlug(parts[0])
		}
		stem := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
		found = append(found, scannedFile{
			rel:      slashRel,
			category: cat,
			stem:     stem,
		})
		return nil
	}); err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, errors.New("no .svg or .png icons found in folder")
	}

	slices.SortFunc(found, func(a, b scannedFile) int {
		return cmp.Compare(strings.ToLower(a.rel), strings.ToLower(b.rel))
	})

	seen := make(map[string]struct{}, len(found))
	entries := make([]IconEntry, 0, len(found))
	for _, f := range found {
		id := uniqueIconSlug(f.stem, seen)
		entries = append(entries, IconEntry{
			ID:       id,
			Name:     TitleFromSlug(f.stem),
			File:     f.rel,
			Category: f.category,
			Tags:     NormalizeTags([]string{f.category}, id),
		})
	}
	return entries, nil
}

// ExportPack writes a valid, redistributable .pciconpack archive from srcDir and manifest to dstArchivePath.
func ExportPack(srcDir string, manifest Manifest, licenseText string, dstArchivePath string) error {
	cleanedSrc := filepath.Clean(strings.TrimSpace(srcDir))
	if cleanedSrc == "" || cleanedSrc == "." {
		return errors.New("source folder is required")
	}
	dst := filepath.Clean(strings.TrimSpace(dstArchivePath))
	if dst == "" || dst == "." {
		return errors.New("destination archive path is required")
	}

	normManifest, err := normalizeManifest(manifest, filepath.Base(cleanedSrc))
	if err != nil {
		return err
	}
	if len(normManifest.Icons) == 0 {
		return errors.New("pack must contain at least one icon")
	}

	// Copy icons under clean icons/<id><ext> paths inside the exported archive.
	archiveFiles := make(map[string][]byte, len(normManifest.Icons)+2)
	exportedIcons := make([]IconEntry, 0, len(normManifest.Icons))
	for _, ic := range normManifest.Icons {
		srcFile, safeErr := resolveSafeSubpath(cleanedSrc, ic.File)
		if safeErr != nil {
			return fmt.Errorf("icon %q: %w", ic.ID, safeErr)
		}
		raw, readErr := os.ReadFile(srcFile)
		if readErr != nil {
			return fmt.Errorf("read icon %q (%s): %w", ic.ID, ic.File, readErr)
		}
		ext := strings.ToLower(filepath.Ext(srcFile))
		if ext != ".svg" && ext != ".png" {
			return fmt.Errorf("icon %q has unsupported format %q", ic.ID, ext)
		}
		arcRel := "icons/" + ic.ID + ext
		archiveFiles[arcRel] = raw

		icOut := ic
		icOut.File = arcRel
		icOut.Tags = NormalizeTags(ic.Tags, ic.ID)
		exportedIcons = append(exportedIcons, icOut)
	}
	normManifest.Icons = exportedIcons

	manifestBytes, err := json.MarshalIndent(normManifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal pack.json: %w", err)
	}
	archiveFiles["pack.json"] = append(manifestBytes, '\n')

	if trimmedLic := strings.TrimSpace(licenseText); trimmedLic != "" {
		archiveFiles["LICENSE"] = []byte(trimmedLic + "\n")
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("create export directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".export-*.pciconpack")
	if err != nil {
		return fmt.Errorf("create temp export archive: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	zw := zip.NewWriter(tmp)
	names := make([]string, 0, len(archiveFiles))
	for name := range archiveFiles {
		names = append(names, name)
	}
	slices.Sort(names)

	fixedTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range names {
		hdr := &zip.FileHeader{
			Name:     name,
			Method:   zip.Deflate,
			Modified: fixedTime,
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			_ = tmp.Close()
			return fmt.Errorf("write archive entry %q: %w", name, err)
		}
		if _, err := w.Write(archiveFiles[name]); err != nil {
			_ = zw.Close()
			_ = tmp.Close()
			return fmt.Errorf("write archive payload %q: %w", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("finalize zip archive: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close export archive: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return fmt.Errorf("install exported archive %q: %w", dst, err)
	}
	cleanupTmp = false
	return nil
}

func (m *Manager) finalizeStagedPack(stageDir, fallbackName string) (InstalledPack, error) {
	if err := ensureNormalizedManifestInDir(stageDir, fallbackName); err != nil {
		return InstalledPack{}, err
	}
	loaded, err := loadInstalledPack(stageDir)
	if err != nil {
		return InstalledPack{}, err
	}

	targetDir, err := resolveSafeSubpath(m.PacksDir(), loaded.Manifest.ID)
	if err != nil {
		return InstalledPack{}, err
	}
	if _, statErr := os.Stat(targetDir); statErr == nil {
		if err := os.RemoveAll(targetDir); err != nil {
			return InstalledPack{}, fmt.Errorf("replace existing pack %q: %w", loaded.Manifest.ID, err)
		}
	}
	if err := os.Rename(stageDir, targetDir); err != nil {
		return InstalledPack{}, fmt.Errorf("install icon pack %q: %w", loaded.Manifest.ID, err)
	}
	if err := m.Reload(); err != nil {
		return InstalledPack{}, err
	}
	m.notify()
	installed, ok := m.GetPack(loaded.Manifest.ID)
	if !ok {
		return InstalledPack{}, fmt.Errorf("installed pack %q missing after reload", loaded.Manifest.ID)
	}
	return installed, nil
}

func ensureNormalizedManifestInDir(dir, fallbackName string) error {
	packJSONPath := filepath.Join(dir, "pack.json")
	if _, err := os.Stat(packJSONPath); err == nil {
		raw, err := os.ReadFile(packJSONPath)
		if err != nil {
			return fmt.Errorf("read pack.json: %w", err)
		}
		var man Manifest
		if err := json.Unmarshal(raw, &man); err != nil {
			return fmt.Errorf("parse pack.json: %w", err)
		}
		norm, err := normalizeManifest(man, fallbackName)
		if err != nil {
			return err
		}
		if len(norm.Icons) == 0 {
			return errors.New("pack.json contains no icons")
		}
		for _, ic := range norm.Icons {
			p, safeErr := resolveSafeSubpath(dir, ic.File)
			if safeErr != nil {
				return safeErr
			}
			if _, statErr := os.Stat(p); statErr != nil {
				return fmt.Errorf("pack.json references missing icon file %q", ic.File)
			}
		}
		out, err := json.MarshalIndent(norm, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(packJSONPath, append(out, '\n'), 0o600)
	}

	// Check Elgato .streamDeckIconPack (icons.json + optional manifest.json).
	if iconsJSON, err := os.ReadFile(filepath.Join(dir, "icons.json")); err == nil {
		man, convErr := convertElgatoIconPack(dir, iconsJSON, fallbackName)
		if convErr != nil {
			return convErr
		}
		out, err := json.MarshalIndent(man, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(packJSONPath, append(out, '\n'), 0o600)
	}

	// Fallback: auto-index raw SVG/PNG files in folder.
	entries, err := ScanFolderForExport(dir)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(fallbackName)
	if name == "" {
		name = "Custom Icons"
	}
	man := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		ID:            Slugify(name),
		Name:          name,
		Version:       "1.0.0",
		Author:        "Local Import",
		License:       "Custom",
		Attribution:   name,
		Tintable:      new(true),
		Icons:         entries,
	}
	out, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(packJSONPath, append(out, '\n'), 0o600)
}

func convertElgatoIconPack(dir string, iconsRaw []byte, fallbackName string) (Manifest, error) {
	var elgatoMeta struct {
		Name        string `json:"Name"`
		Author      string `json:"Author"`
		Version     string `json:"Version"`
		Description string `json:"Description"`
		URL         string `json:"URL"`
	}
	if mRaw, err := os.ReadFile(filepath.Join(dir, "manifest.json")); err == nil {
		_ = json.Unmarshal(mRaw, &elgatoMeta)
	}

	var rawIcons []struct {
		Path string   `json:"path"`
		Name string   `json:"name"`
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal(iconsRaw, &rawIcons); err != nil {
		return Manifest{}, fmt.Errorf("parse Stream Deck icons.json: %w", err)
	}

	seen := make(map[string]struct{}, len(rawIcons))
	icons := make([]IconEntry, 0, len(rawIcons))
	for _, ri := range rawIcons {
		rel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(ri.Path), "\\", "/"), "/")
		if rel == "" {
			continue
		}
		cand := rel
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(cand))); err != nil {
			iconsCand := "icons/" + rel
			if _, err2 := os.Stat(filepath.Join(dir, filepath.FromSlash(iconsCand))); err2 == nil {
				cand = iconsCand
			} else {
				continue
			}
		}
		ext := strings.ToLower(path.Ext(cand))
		if ext != ".svg" && ext != ".png" && ext != ".jpg" && ext != ".jpeg" {
			continue
		}
		stem := strings.TrimSuffix(path.Base(cand), ext)
		id := uniqueIconSlug(stem, seen)
		displayName := strings.TrimSpace(ri.Name)
		if displayName == "" {
			displayName = TitleFromSlug(stem)
		}
		icons = append(icons, IconEntry{
			ID:       id,
			Name:     displayName,
			File:     cand,
			Category: "Imported",
			Tags:     NormalizeTags(ri.Tags, id),
		})
	}
	if len(icons) == 0 {
		return Manifest{}, errors.New("stream deck icon pack contains no valid icons")
	}

	name := strings.TrimSpace(elgatoMeta.Name)
	if name == "" {
		name = strings.TrimSpace(fallbackName)
	}
	if name == "" {
		name = "Imported Stream Deck Pack"
	}
	author := strings.TrimSpace(elgatoMeta.Author)
	if author == "" {
		author = "Third-Party"
	}
	ver := strings.TrimSpace(elgatoMeta.Version)
	if ver == "" {
		ver = "1.0.0"
	}
	return normalizeManifest(Manifest{
		SchemaVersion: CurrentSchemaVersion,
		ID:            Slugify(name),
		Name:          name,
		Version:       ver,
		Author:        author,
		License:       "See bundled LICENSE / manifest",
		Homepage:      strings.TrimSpace(elgatoMeta.URL),
		Attribution:   fmt.Sprintf("%s by %s", name, author),
		Tintable:      new(true),
		Icons:         icons,
	}, name)
}

func normalizeManifest(m Manifest, fallbackName string) (Manifest, error) {
	if m.SchemaVersion == 0 {
		m.SchemaVersion = CurrentSchemaVersion
	}
	if m.SchemaVersion != CurrentSchemaVersion {
		return Manifest{}, fmt.Errorf("unsupported pack.json schemaVersion %d", m.SchemaVersion)
	}
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		m.Name = strings.TrimSpace(fallbackName)
	}
	if m.Name == "" {
		return Manifest{}, errors.New("pack name is required")
	}
	rawID := strings.TrimSpace(m.ID)
	if rawID == "" {
		rawID = m.Name
	}
	m.ID = Slugify(rawID)
	m.Version = strings.TrimSpace(m.Version)
	if m.Version == "" {
		m.Version = "1.0.0"
	}
	m.Author = strings.TrimSpace(m.Author)
	if m.Author == "" {
		m.Author = "Unknown"
	}
	m.License = strings.TrimSpace(m.License)
	if m.License == "" {
		m.License = "Custom"
	}
	m.Attribution = strings.TrimSpace(m.Attribution)
	if m.Attribution == "" {
		m.Attribution = fmt.Sprintf("%s by %s (%s)", m.Name, m.Author, m.License)
	}

	seen := make(map[string]struct{}, len(m.Icons))
	normIcons := make([]IconEntry, 0, len(m.Icons))
	for _, ic := range m.Icons {
		fileRel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(ic.File), "\\", "/"), "/")
		if fileRel == "" {
			continue
		}
		rawIconID := strings.TrimSpace(ic.ID)
		if rawIconID == "" {
			rawIconID = strings.TrimSuffix(path.Base(fileRel), path.Ext(fileRel))
		}
		iconID := uniqueIconSlug(rawIconID, seen)
		iconName := strings.TrimSpace(ic.Name)
		if iconName == "" {
			iconName = TitleFromSlug(iconID)
		}
		cat := strings.TrimSpace(ic.Category)
		if cat == "" {
			cat = "General"
		}
		icOut := ic
		icOut.ID = iconID
		icOut.Name = iconName
		icOut.File = fileRel
		icOut.Category = cat
		icOut.Author = strings.TrimSpace(ic.Author)
		icOut.DefaultColor = strings.TrimSpace(ic.DefaultColor)
		icOut.Tags = NormalizeTags(ic.Tags, iconID)
		normIcons = append(normIcons, icOut)
	}
	m.Icons = normIcons
	return m, nil
}

func loadInstalledPack(packDir string) (InstalledPack, error) {
	raw, err := os.ReadFile(filepath.Join(packDir, "pack.json"))
	if err != nil {
		return InstalledPack{}, err
	}
	var man Manifest
	if err := json.Unmarshal(raw, &man); err != nil {
		return InstalledPack{}, err
	}
	norm, err := normalizeManifest(man, filepath.Base(packDir))
	if err != nil {
		return InstalledPack{}, err
	}
	return InstalledPack{
		Manifest:        norm,
		Dir:             packDir,
		LicenseText:     readOptionalText(filepath.Join(packDir, "LICENSE")),
		NoticeText:      readOptionalText(filepath.Join(packDir, "NOTICE")),
		AttributionText: readOptionalText(filepath.Join(packDir, "ATTRIBUTION.txt")),
	}, nil
}

func readOptionalText(p string) string {
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func resolveSafeSubpath(baseDir, relPath string) (string, error) {
	cleanBase := filepath.Clean(baseDir)
	joined := filepath.Clean(filepath.Join(cleanBase, filepath.FromSlash(relPath)))
	rel, err := filepath.Rel(cleanBase, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %q escapes base directory", relPath)
	}
	return joined, nil
}

func commonZipRootPrefix(files []*zip.File) string {
	var candidate string
	for _, f := range files {
		clean := strings.TrimPrefix(path.Clean(strings.ReplaceAll(f.Name, "\\", "/")), "/")
		if clean == "" || clean == "." || strings.HasPrefix(clean, "__MACOSX/") {
			continue
		}
		if !strings.Contains(clean, "/") {
			return ""
		}
		first, _, _ := strings.Cut(clean, "/")
		if candidate == "" {
			candidate = first + "/"
		} else if !strings.HasPrefix(clean, candidate) {
			return ""
		}
	}
	if candidate == "icons/" {
		return ""
	}
	return candidate
}

func extractZipFileEntry(f *zip.File, dstPath string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, io.LimitReader(rc, maxArchiveFileBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func copyFileContents(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, io.LimitReader(in, maxArchiveFileBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func uniqueIconSlug(raw string, seen map[string]struct{}) string {
	base := Slugify(raw)
	if _, exists := seen[base]; !exists {
		seen[base] = struct{}{}
		return base
	}
	idx := 2
	for {
		cand := fmt.Sprintf("%s-%d", base, idx)
		if _, exists := seen[cand]; !exists {
			seen[cand] = struct{}{}
			return cand
		}
		idx++
	}
}
