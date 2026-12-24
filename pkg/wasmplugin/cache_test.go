package wasmplugin

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"

	"github.com/mrpoundsign/PoundControl/pkg/deck"
	"github.com/mrpoundsign/PoundControl/pkg/plugin"
)

func TestCurrentWazeroCacheSubdirMatchesWazero(t *testing.T) {
	t.Parallel()

	cacheRoot := t.TempDir()
	primeWazeroOnce()
	cache, err := wazero.NewCompilationCacheWithDir(cacheRoot)
	if err != nil {
		t.Fatalf("NewCompilationCacheWithDir() error = %v", err)
	}
	defer func() { _ = cache.Close(context.Background()) }()

	subdir := currentWazeroCacheSubdir()
	if !strings.HasPrefix(subdir, "wazero-") {
		t.Fatalf("unexpected subdir name %q", subdir)
	}

	info, err := os.Stat(filepath.Join(cacheRoot, subdir))
	if err != nil {
		t.Fatalf("expected wazero to create cache subdir %q: %v", subdir, err)
	}
	if !info.IsDir() {
		t.Fatalf("expected %q to be a directory", subdir)
	}
}

func TestIsHexSHA256NameAndTmpName(t *testing.T) {
	t.Parallel()

	if !isHexSHA256Name(strings.Repeat("a", 64)) {
		t.Error("expected 64 lowercase hex chars to match")
	}
	if !isHexSHA256Name(strings.Repeat("0123456789abcdef", 4)) {
		t.Error("expected 64 mixed hex chars to match")
	}
	if !isHexSHA256Name(strings.Repeat("ABCDEF09", 8)) {
		t.Error("expected 64 uppercase hex chars to match")
	}
	if isHexSHA256Name(strings.Repeat("a", 63)) {
		t.Error("expected 63-char string not to match")
	}
	if isHexSHA256Name(strings.Repeat("a", 65)) {
		t.Error("expected 65-char string not to match")
	}
	if isHexSHA256Name(strings.Repeat("g", 64)) {
		t.Error("expected non-hex chars not to match")
	}
	if isHexSHA256Name(strings.Repeat("a", 60) + ".tmp") {
		t.Error("expected .tmp suffix not to match hex sha256")
	}

	if !isWazeroCacheTmpName(strings.Repeat("a", 64) + ".12345.tmp") {
		t.Error("expected wazero temp filename to match")
	}
	if isWazeroCacheTmpName("unrelated.tmp") {
		t.Error("expected unrelated .tmp file not to match")
	}
	if isWazeroCacheTmpName(strings.Repeat("a", 64) + ".bak") {
		t.Error("expected .bak suffix not to match")
	}
}

func TestPruneWasmCacheDir_StaleDirsOrphanTmpsAndEntryCap(t *testing.T) {
	t.Parallel()

	rootDir := t.TempDir()
	activeSubdir := "wazero-v1.12.0-amd64-linux"
	activePath := filepath.Join(rootDir, activeSubdir)
	if err := os.MkdirAll(activePath, 0o700); err != nil {
		t.Fatalf("MkdirAll error = %v", err)
	}

	// Stale version/platform cache directories that should be pruned.
	stale1 := filepath.Join(rootDir, "wazero-v1.11.0-amd64-linux")
	stale2 := filepath.Join(rootDir, "wazero-v1.10.0-arm64-darwin")
	for _, d := range []string{stale1, stale2} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("MkdirAll(%s) error = %v", d, err)
		}
	}
	if err := os.WriteFile(filepath.Join(stale1, strings.Repeat("f", 64)), make([]byte, 200), 0o600); err != nil {
		t.Fatalf("WriteFile error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(stale2, strings.Repeat("e", 64)), make([]byte, 300), 0o600); err != nil {
		t.Fatalf("WriteFile error = %v", err)
	}

	// Unrelated sibling directory and non-cache file should never be touched.
	unrelatedDir := filepath.Join(rootDir, "custom-keep")
	if err := os.MkdirAll(unrelatedDir, 0o700); err != nil {
		t.Fatalf("MkdirAll error = %v", err)
	}
	unrelatedFile := filepath.Join(activePath, "README.txt")
	if err := os.WriteFile(unrelatedFile, []byte("keep"), 0o600); err != nil {
		t.Fatalf("WriteFile error = %v", err)
	}

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	// Orphaned old wazero .tmp file should be removed; fresh .tmp and unrelated .tmp should be kept.
	oldTmp := filepath.Join(activePath, strings.Repeat("a", 64)+".123.tmp")
	freshTmp := filepath.Join(activePath, strings.Repeat("b", 64)+".456.tmp")
	unrelatedTmp := filepath.Join(activePath, "user-note.tmp")
	for _, tc := range []struct {
		path string
		age  time.Duration
	}{
		{oldTmp, 30 * time.Minute},
		{freshTmp, 1 * time.Minute},
		{unrelatedTmp, 30 * time.Minute},
	} {
		if err := os.WriteFile(tc.path, make([]byte, 50), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", tc.path, err)
		}
		ts := now.Add(-tc.age)
		if err := os.Chtimes(tc.path, ts, ts); err != nil {
			t.Fatalf("Chtimes(%s) error = %v", tc.path, err)
		}
	}

	// Create 4 cache entries with staggered mod times; policy allows at most 2.
	names := []string{
		strings.Repeat("1", 64),
		strings.Repeat("2", 64),
		strings.Repeat("3", 64),
		strings.Repeat("4", 64),
	}
	for i, name := range names {
		p := filepath.Join(activePath, name)
		if err := os.WriteFile(p, make([]byte, 100), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", p, err)
		}
		ts := now.Add(-time.Duration(len(names)-i) * time.Hour)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatalf("Chtimes(%s) error = %v", p, err)
		}
	}

	stats := pruneWasmCacheDir(rootDir, activeSubdir, wasmCachePrunePolicy{
		maxBytes:        1024,
		maxEntries:      2,
		orphanTmpMaxAge: 10 * time.Minute,
		now:             func() time.Time { return now },
	})

	if stats.staleDirsRemoved != 2 || stats.orphanTmpsRemoved != 1 || stats.entriesRemoved != 2 || stats.bytesFreed != 200+300+50+100+100 {
		t.Fatalf("unexpected prune stats: %+v", stats)
	}

	for _, removed := range []string{stale1, stale2, oldTmp, filepath.Join(activePath, names[0]), filepath.Join(activePath, names[1])} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Errorf("expected %s to be removed, stat err = %v", removed, err)
		}
	}
	for _, kept := range []string{unrelatedDir, unrelatedFile, freshTmp, unrelatedTmp, filepath.Join(activePath, names[2]), filepath.Join(activePath, names[3])} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("expected %s to be preserved, stat err = %v", kept, err)
		}
	}
}

func TestPruneWasmCacheDir_ByteCapEviction(t *testing.T) {
	t.Parallel()

	rootDir := t.TempDir()
	activeSubdir := "wazero-v1.12.0-amd64-linux"
	activePath := filepath.Join(rootDir, activeSubdir)
	if err := os.MkdirAll(activePath, 0o700); err != nil {
		t.Fatalf("MkdirAll error = %v", err)
	}

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	names := []string{
		strings.Repeat("a", 64),
		strings.Repeat("b", 64),
		strings.Repeat("c", 64),
	}
	for i, name := range names {
		p := filepath.Join(activePath, name)
		if err := os.WriteFile(p, make([]byte, 100), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", p, err)
		}
		ts := now.Add(-time.Duration(len(names)-i) * time.Minute)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatalf("Chtimes(%s) error = %v", p, err)
		}
	}

	stats := pruneWasmCacheDir(rootDir, activeSubdir, wasmCachePrunePolicy{
		maxBytes:        150,
		maxEntries:      10,
		orphanTmpMaxAge: 10 * time.Minute,
		now:             func() time.Time { return now },
	})

	if stats.entriesRemoved != 2 || stats.bytesFreed != 200 {
		t.Fatalf("unexpected byte-cap prune stats: %+v", stats)
	}
	for _, removed := range []string{filepath.Join(activePath, names[0]), filepath.Join(activePath, names[1])} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Errorf("expected %s to be evicted, stat err = %v", removed, err)
		}
	}
	if _, err := os.Stat(filepath.Join(activePath, names[2])); err != nil {
		t.Errorf("expected newest entry %s to remain: %v", names[2], err)
	}
}

func TestPruneWasmCacheDir_SkipsWhenActiveSubdirMissingOrInvalid(t *testing.T) {
	t.Parallel()

	rootDir := t.TempDir()
	staleDir := filepath.Join(rootDir, "wazero-v1.11.0-amd64-linux")
	if err := os.MkdirAll(staleDir, 0o700); err != nil {
		t.Fatalf("MkdirAll error = %v", err)
	}

	for _, badSubdir := range []string{"", ".", "..", "../other", "wazero-does-not-exist"} {
		stats := pruneWasmCacheDir(rootDir, badSubdir, defaultWasmCachePrunePolicy())
		if stats.staleDirsRemoved != 0 {
			t.Errorf("subdir=%q unexpectedly pruned %d stale dirs", badSubdir, stats.staleDirsRemoved)
		}
	}
	if _, err := os.Stat(staleDir); err != nil {
		t.Fatalf("must not prune sibling dirs when active subdir is missing or invalid: %v", err)
	}
}

func TestWasmCompilationCacheLifecycle_InMemoryWaitAndClosedProvider(t *testing.T) {
	t.Parallel()

	prov := NewProvider(Options{})
	if prov.WasmCacheDir() != "" {
		t.Fatalf("WasmCacheDir() = %q, want empty", prov.WasmCacheDir())
	}

	// Empty WasmCacheDir uses an in-memory cache and blocks Close until active refs drain.
	cache, release := prov.acquireWasmCompilationCache()
	if cache == nil || release == nil {
		t.Fatal("expected non-nil cache and release callback")
	}

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- prov.Close()
	}()

	select {
	case err := <-closeDone:
		t.Fatalf("expected Provider.Close to wait for active WASM cache reference, returned early: %v", err)
	case <-time.After(40 * time.Millisecond):
	}

	// Releasing twice must be idempotent.
	release()
	release()

	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Provider.Close() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Provider.Close after releasing WASM cache reference")
	}

	// Calling Close again must remain idempotent.
	if err := prov.Close(); err != nil {
		t.Fatalf("second Provider.Close() error = %v", err)
	}

	// Acquiring after Close returns nil without allocating a leaked cache.
	afterCache, afterRelease := prov.acquireWasmCompilationCache()
	if afterCache != nil || afterRelease != nil {
		t.Fatalf("expected nil cache/release after Close, got cache=%v releaseNonNil=%v", afterCache, afterRelease != nil)
	}
}

func TestCheckDirWritableAndReadOnlySubdirFallback(t *testing.T) {
	t.Parallel()

	okDir := t.TempDir()
	if err := checkDirWritable(okDir); err != nil {
		t.Fatalf("checkDirWritable(%s) error = %v", okDir, err)
	}

	blockingFile := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile error = %v", err)
	}
	if err := checkDirWritable(blockingFile); err == nil {
		t.Fatal("expected checkDirWritable on regular file to fail")
	}

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}

	// Simulate an existing read-only wazero-* cache subdir (where NewCompilationCacheWithDir
	// succeeds because it only checks existence, not write permissions).
	cacheRoot := t.TempDir()
	roSubdir := filepath.Join(cacheRoot, currentWazeroCacheSubdir())
	if err := os.MkdirAll(roSubdir, 0o700); err != nil {
		t.Fatalf("MkdirAll error = %v", err)
	}
	if err := os.Chmod(roSubdir, 0o500); err != nil {
		t.Fatalf("Chmod error = %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(roSubdir, 0o700) })

	if err := checkDirWritable(roSubdir); err == nil {
		t.Fatal("expected checkDirWritable on read-only subdir to fail")
	}

	prov := NewProvider(Options{WasmCacheDir: cacheRoot})
	defer func() { _ = prov.Close() }()

	cache, release := prov.acquireWasmCompilationCache()
	if cache == nil || release == nil {
		t.Fatal("expected fallback in-memory cache when subdir is read-only")
	}
	release()

	entries, err := os.ReadDir(roSubdir)
	if err != nil {
		t.Fatalf("ReadDir error = %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected read-only cache dir to remain untouched, got %d entries", len(entries))
	}
}

func TestWasmCompilationCachePersistenceReloadDisableInstallAndFallbackE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping Go compiler e2e plugin build in -short mode")
	}

	tmp := t.TempDir()
	defaultDir := filepath.Join(tmp, "wasm")
	if err := os.MkdirAll(defaultDir, 0o755); err != nil {
		t.Fatalf("MkdirAll error = %v", err)
	}

	pomodoroSrc := filepath.Join("..", "..", "examples", "wasm-pomodoro")
	pomodoroWasm := filepath.Join(defaultDir, "pomodoro.wasm")
	compileWasmFixture(t, pomodoroSrc, pomodoroWasm)

	extraSrc := filepath.Join(tmp, "extra.wasm")
	buildMinimalTestWasm(t, "com.test.wasm.cachedinstall", "Cached Install", "1.0.0", extraSrc)

	cacheDir := filepath.Join(t.TempDir(), "wasm-cache")
	staleDir := filepath.Join(cacheDir, "wazero-v0.0.1-legacy-os")
	if err := os.MkdirAll(staleDir, 0o700); err != nil {
		t.Fatalf("MkdirAll(staleDir) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(staleDir, strings.Repeat("d", 64)), []byte("stale"), 0o600); err != nil {
		t.Fatalf("WriteFile(stale) error = %v", err)
	}

	const (
		pomodoroUUID   = "com.poundcontrol.examples.pomodoro"
		pomodoroAction = "com.poundcontrol.examples.pomodoro"
	)

	dispatchKey := func(t *testing.T, prov *Provider, host *fakeHostAPI, ctxID string) {
		t.Helper()
		err := prov.Dispatch(context.Background(), plugin.ActionEvent{
			Type:       plugin.EventWillAppear,
			Context:    ctxID,
			ActionUUID: pomodoroAction,
			Controller: deck.ControllerKeypad,
		})
		if err != nil {
			t.Fatalf("Dispatch(WillAppear) error = %v", err)
		}
		if sub, ok := host.latestSubtitle(ctxID); !ok || sub == "" {
			t.Fatalf("expected pomodoro plugin to render visual subtitle for %s", ctxID)
		}
	}

	// 1. Cold Provider populates disk compilation cache and prunes stale wazero-* dirs.
	host1 := newFakeHostAPI()
	prov1 := NewProvider(Options{
		DefaultPluginsDir: defaultDir,
		WasmCacheDir:      cacheDir,
	})
	prov1.BindHost(host1)
	if prov1.WasmCacheDir() != cacheDir {
		t.Fatalf("WasmCacheDir() = %q, want %q", prov1.WasmCacheDir(), cacheDir)
	}
	if err := prov1.Start(); err != nil {
		t.Fatalf("prov1.Start() error = %v", err)
	}
	statuses := prov1.Plugins()
	if len(statuses) != 1 || statuses[0].State != StatusRunning {
		t.Fatalf("expected 1 running plugin on cold start, got %+v", statuses)
	}

	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale wazero-* dir to be pruned on cache init, stat err = %v", err)
	}

	activeSubdirPath := filepath.Join(cacheDir, currentWazeroCacheSubdir())
	cachedEntries := countHexCacheFiles(t, activeSubdirPath)
	if cachedEntries < 1 {
		t.Fatalf("expected at least 1 compiled WASM cache file in %s, got %d", activeSubdirPath, cachedEntries)
	}
	dispatchKey(t, prov1, host1, "slot-cold")

	// Hot reload inside the same Provider cleans up CompiledModule references & reuses cache.
	if err := prov1.Reload(); err != nil {
		t.Fatalf("prov1.Reload() error = %v", err)
	}
	if got := countHexCacheFiles(t, activeSubdirPath); got != cachedEntries {
		t.Fatalf("expected reload to reuse cache entries (%d), got %d", cachedEntries, got)
	}
	dispatchKey(t, prov1, host1, "slot-reload")

	// Disable -> re-enable unloads runtime/compiled module and reloads cleanly from cache.
	if err := prov1.SetPluginEnabled(context.Background(), pomodoroUUID, false); err != nil {
		t.Fatalf("SetPluginEnabled(false) error = %v", err)
	}
	if err := prov1.SetPluginEnabled(context.Background(), pomodoroUUID, true); err != nil {
		t.Fatalf("SetPluginEnabled(true) error = %v", err)
	}
	if got := countHexCacheFiles(t, activeSubdirPath); got != cachedEntries {
		t.Fatalf("expected re-enable to reuse cache entries (%d), got %d", cachedEntries, got)
	}
	dispatchKey(t, prov1, host1, "slot-reenable")

	if err := prov1.Close(); err != nil {
		t.Fatalf("prov1.Close() error = %v", err)
	}

	// 2. Fresh second Provider pointing at the same cacheDir loads cleanly from warm disk cache,
	//    and InstallFile shares the cache between validation probe and reload.
	host2 := newFakeHostAPI()
	prov2 := NewProvider(Options{
		DefaultPluginsDir: defaultDir,
		WasmCacheDir:      cacheDir,
	})
	prov2.BindHost(host2)
	if err := prov2.Start(); err != nil {
		t.Fatalf("prov2.Start() error = %v", err)
	}
	if got := countHexCacheFiles(t, activeSubdirPath); got != cachedEntries {
		t.Fatalf("warm start should reuse existing cache entries (%d), got %d", cachedEntries, got)
	}
	dispatchKey(t, prov2, host2, "slot-warm")

	installed, err := prov2.InstallFile(extraSrc, nil)
	if err != nil {
		t.Fatalf("InstallFile() error = %v", err)
	}
	if installed.State != StatusRunning {
		t.Fatalf("expected installed plugin running, got %+v", installed)
	}
	afterInstallEntries := countHexCacheFiles(t, activeSubdirPath)
	if afterInstallEntries <= cachedEntries {
		t.Fatalf("expected InstallFile to populate disk cache (>%d entries), got %d", cachedEntries, afterInstallEntries)
	}
	if err := prov2.Close(); err != nil {
		t.Fatalf("prov2.Close() error = %v", err)
	}

	// 3. Unusable WasmCacheDir (collides with a regular file) gracefully falls back to in-memory cache.
	blockingFile := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blockingFile, []byte("file"), 0o600); err != nil {
		t.Fatalf("WriteFile(blockingFile) error = %v", err)
	}
	host3 := newFakeHostAPI()
	prov3 := NewProvider(Options{
		DefaultPluginsDir: defaultDir,
		WasmCacheDir:      blockingFile,
	})
	prov3.BindHost(host3)
	if err := prov3.Start(); err != nil {
		t.Fatalf("prov3.Start() fallback error = %v", err)
	}
	statuses3 := prov3.Plugins()
	if len(statuses3) != 2 {
		t.Fatalf("expected 2 running plugins in fallback mode, got %+v", statuses3)
	}
	for _, st := range statuses3 {
		if st.State != StatusRunning {
			t.Fatalf("expected fallback plugin %s running, got %+v", st.UUID, st)
		}
	}
	if err := prov3.Close(); err != nil {
		t.Fatalf("prov3.Close() error = %v", err)
	}
}

func countHexCacheFiles(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s) error = %v", dir, err)
	}
	count := 0
	for _, ent := range entries {
		if !ent.IsDir() && isHexSHA256Name(ent.Name()) {
			count++
		}
	}
	return count
}
