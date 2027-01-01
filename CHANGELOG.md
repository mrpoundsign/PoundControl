# Changelog

## [Unreleased]

## v0.3.0 — 2026-12-31

### Added
- **Native Blood Desktop Rewrite (`blood/`)**: Rewrote the PoundControl Desktop Studio and core runtime natively in Blood (`v0.0.26`, pinned in `blood/workspace.blood`) across 15 workspace packages (`pc-deck`, `pc-plugin`, `pc-secrets`, `pc-tls`, `pc-tile`, `pc-audio`, `pc-platform`, `pc-builtin`, `pc-wasm`, `pc-sdplugin`, `pc-pluginmgr`, `pc-webdeck`, `pc-app`, `pc-kit`, `pc-desktop`) with GPU-accelerated `pkg/ui` rendering (D3D12/DirectWrite on Windows, Vulkan on Linux, Metal on macOS).
- **Obsidian Slate Studio & Floating Pop-Out Pad (`pc-desktop`, `pc-kit`)**: Added a dedicated floating OS Pop-Out Pad window, GPU-backed custom plugin/catalog/action/tile icon textures, 2× supersampled Windows GDI SVG `<text>` overlay compositing, framed full-tile artwork mode for hidden-title/WASM tiles, master-detail declarative Plugin Config forms, and a redesigned `Settings -> General` layout with custom color palette swatches.
- **Windows Tray, Icons & Minimized Startup (`pc-platform`, `pc-desktop`)**: Embedded `assets/icon.png` for the Windows system tray, titlebar, and taskbar icons, with close-to-tray interception and `--minimized` startup support.
- **OBS Hydration, Multi-Viewport WASM & Keyring Secrets (`pc-builtin`, `pc-wasm`, `pc-app`)**: Added live OBS WebSocket v5 slot visual hydration (`GetSceneItemList`, `GetInputVolume`, `GetInputMute`), live color/`hideTitle` precedence parity, multi-viewport WASM `WillAppear` notifications (including WebDeck clients on non-desktop profiles), and OS keyring secret hydration.
- **LAN Web Deck Server (`pc-webdeck`)**: Added a non-blocking HTTP/WebSocket touch deck server (`SPAKE2 + Ed25519`) with embedded PWA assets, `HEAD` support, outbound-route LAN IPv4 discovery, persistent Ed25519 host identity, and independent per-device viewports.

### Changed
- **Cut Over Build, Installer & CI/Release Pipelines to Blood**: Removed the legacy Go/Fyne desktop packages (`cmd/poundcontrol/`, `pkg/`, legacy `internal/*`), slimmed `go.mod` down to the Windows Guided Setup Installer (`cmd/installer/`) and WASI example plugin (`examples/wasm-pomodoro/`), and updated `build.sh`, `build.ps1`, `.githooks/pre-commit`, and GitHub Actions (`ci.yml`, `release.yml`) to build, test, smoke-test, and package the native Blood binaries across Linux, Windows, and macOS alongside `PoundControl-Setup.exe` and the Android/Wear OS APKs.

### Fixed
- **WebDeck & Android Independent Viewport / Follow Studio Persistence (`pc-webdeck`, `pc-app`)**: Pinned empty or deleted `PairedDevice.profileId` values on first connect/snapshot so `Follow Studio: Off` clients no longer track Studio profile switches, captured Studio's active profile/page/folder when toggling Follow Studio from On to Off, fixed double-popping nested folders on `closeFolder`, and flushed remote viewport mutations to disk across restarts.

## v0.2.1 — 2026-12-24

### Added
- **Hidden / Legacy Action Support (`pkg/plugin`, `pkg/wasmplugin`, `internal/ui`)**: Added `hidden` (`json:"hidden,omitempty"`) on `ActionDescriptor` and WASM `GuestAction` so legacy or internal actions stay registered for rendering and dispatch on existing deck slots while being omitted from the Action Catalog palette, search, and Plugins tab action counts.
- **Conditional Inspector Fields (`pkg/plugin`, `pkg/wasmplugin`, `internal/ui`)**: Added `visibleWhen` (`{"key", "equals", "in"}`) on `SettingField` so inspector rows dynamically show or hide based on other field values (including searchable `optionsKey` dropdowns) and hidden fields are omitted from collected and validated settings.
- **Static Options Fallback for Dynamic Selects (`internal/ui`)**: Searchable `select` fields using `optionsKey` now fall back to static `options` when dynamic options have not yet been pushed by the plugin.

### Fixed
- **Per-Plugin Action Catalog Grouping (`internal/ui`)**: Plugins that share the same category name (for example, a WASM plugin and a legacy `.sdPlugin` both declaring `TownCrier`) now appear in separate, disambiguated Action Catalog groups (such as `TownCrier (WASM)` and `TownCrier (Stream Deck)`) with independent expand/collapse state.

## v0.2.0 — 2026-12-24

### Added
- **System Tray Support, Start Minimized & Single-Instance Lock (`cmd/poundcontrol`, `internal/singleinstance`, `internal/ui`)**:
  - Added desktop system tray icon and menu (`Show PoundControl`, `Open Pop-Out Pad`, `Quit`, plus left-click restore) keeping global hotkeys, plugins, and the LAN Web/Mobile Deck running when the Studio window is closed.
  - Added **Keep in system tray on close** (enabled by default) and **Start minimized to system tray** settings under **Settings → General**, plus a `--minimized` CLI flag.
  - Added OS-enforced single-instance locking (`internal/singleinstance`) so re-launching PoundControl restores and focuses the existing Studio window (whether hidden in the tray or minimized to the taskbar) instead of starting a duplicate instance or tray icon.
- **Lock-Screen Action Gating (`internal/screenlock`, `pkg/deck`, `internal/app`, `internal/ui`) (#12)**:
  - Added an **Allow actions while OS screen is locked** setting (default **off**) under **Settings → General** (in **System Tray, Startup & Security**), persisted in `deck.Config.AllowActionsWhileLocked`.
  - Added cross-platform OS session lock detection (`internal/screenlock`) using `WTSQuerySessionInformationW` / `OpenInputDesktop` on Windows, CoreGraphics `CGSessionCopyCurrentDictionary` on macOS, and `org.freedesktop.login1` / screensaver D-Bus queries on Linux (failing open when unavailable).
  - Blocked keypad press/release, dial rotate/press, and `TriggerAction` execution with `app.ErrScreenLocked` while the OS screen is locked and the setting is off, while still allowing AutoBack and viewport navigation commands.
- **Persistent `wazero` WebAssembly Compilation Cache & Automatic Pruning (`pkg/wasmplugin`, `pkg/deck`, `cmd/poundcontrol`, `cmd/installer`) (#15, #16)**:
  - Wired a shared `wazero.NewCompilationCacheWithDir` into `wasmplugin.Provider` backed by the machine-local cache directory (`%LOCALAPPDATA%\PoundControl\cache\wasm` on Windows, `~/.cache/PoundControl/cache/wasm` on Linux, `~/Library/Caches/PoundControl/cache/wasm` on macOS, falling back to `<configDir>/cache/wasm` or in-memory when unavailable).
  - Eliminates redundant WASM-to-native recompilation across restarts, hot reloads, disable/enable cycles, auto-restarts, and plugin install probes, tracks and releases `CompiledModule` references cleanly on unload/shutdown, automatically prunes stale `wazero-*` version directories, orphaned wazero `*.tmp` files, and oldest entries over 256 MiB / 64 entries, and includes `<UserCacheDir>/PoundControl` in the installer's uninstall purge list.
- **WebAssembly WebSocket Client, User-Approved Extra Hosts & Dynamic Inspector Options (`pkg/wasmplugin`, `internal/ui`)**:
  - Added sandboxed outbound `ws://`/`wss://` WebSocket client host imports (`pc_ws_connect`, `pc_ws_send`, `pc_ws_close`) and guest event callback (`pc_on_ws_event`) to the WebAssembly plugin ABI, capped at 4 connections and 1 MiB frames per plugin with automatic teardown on reload, failure, or disable.
  - Added per-plugin user-approved network host overrides (`HostConfig.ExtraPluginHosts` and **Settings → Plugins → Allowed Hosts**) applied live across both `pc_http_request` and `pc_ws_connect` for dual-PC / LAN setups.
  - Added `pc_set_dynamic_options` host import and `plugin.DynamicOptionsProvider` / `plugin.PluginLifecycleListener` (`SetPluginEnabled`) implementations on `wasmplugin.Provider`, wired to live Action Inspector combobox refreshes (`MainWindow.RefreshDynamicOptions`).
  - Documented the new exports, imports, limits, and host approval workflow in [docs/WASM_PLUGIN_ABI.md](docs/WASM_PLUGIN_ABI.md) and `docs/wasm-abi.html`.
  - Synced the `Streamer.bot` WebAssembly plugin entry into the embedded curated catalog fallback (`pkg/pluginmgr/curated_fallback.json`).
- **Searchable Dynamic Select Picker (`internal/ui`) (#13)**:
  - Upgraded `OptionsKey`-backed `FieldSelect` fields in the Action Inspector (`dynamicSelectControl`) with multi-word live filtering across option labels and values, plus a magnifying-glass button opening a searchable modal list picker.

### Changed
- **Async UI Plugin Reloads, Toggles & Uninstalls (`internal/ui`)**:
  - Moved Plugins tab reloads, enable/disable toggles (including Action Inspector re-enable buttons), and `.sdPlugin`/`.wasm` uninstalls off the Fyne UI thread with panic recovery, busy-state button/checkbox locking, and main-thread UI synchronization so reloading or toggling plugins never freezes the Studio UI.
- **Action Catalog Starts Collapsed (`internal/ui`)**:
  - Collapsed all Action Catalog plugin/action categories by default on startup (and for newly discovered categories) so large plugin sets stay clean and scannable while searching continues to auto-expand matching categories.
- **Human-Readable Dynamic Select Labels (`internal/ui`)**:
  - `OptionsKey` dropdowns now display `Label` (e.g., `Group / Name`) while persisting `Value` (action ID), and automatically upgrade raw saved IDs to labels when `RefreshDynamicOptions()` runs.
- **Memory & Idle Render Optimizations (`cmd/poundcontrol`, `internal/ui`)**:
  - Set a default Go garbage collector target of `GOGC=50` when the `GOGC` environment variable is unset to reduce idle heap headroom.
  - Skipped redundant tile and dial `Refresh()` calls in `deckTileWidget.ApplySlot` and `dialFaceWidget.ApplySlot` when rendered state and selection are unchanged.

### Fixed
- **Disabled WebAssembly Runtime Unloading & Tray Shimmer Pausing (`pkg/wasmplugin`, `internal/ui`)**:
  - Unloaded `wazero.Runtime` instances for disabled WebAssembly plugins (both at startup and when toggled off in Settings → Plugins) while preserving manifest metadata so disabled plugins remain visible and reload cleanly when re-enabled.
  - Paused active tile shimmer animations while PoundControl is hidden in the system tray or launched with `--minimized`, resuming automatically when the window is restored.
- **System Tray Hover Tooltip & Left-Click Restore (`internal/ui`)**:
  - Explicitly set the system tray icon tooltip to `PoundControl` via `systray.SetTooltip` (working around Fyne's desktop driver leaving Windows/macOS tray hover tooltips blank) and wired tray left-click through `ShowAndFocus` so restoring from the tray also resumes tile shimmer and focuses minimized windows.

### Security
- **Ed25519 Signed Curated Plugin & Icon Pack Catalogs (`pkg/pluginmgr`, `pkg/iconpack`)**:
  - Updated `CuratedClient` and `iconpack.CatalogClient` to fetch approved signed catalogs from `mrpoundsign/PoundControl-Plugins` `releases/latest/download/{catalog,iconpacks}.json` and fail closed unless the Ed25519 signature verifies against the embedded `public.key`.
  - Updated the embedded offline `curated_fallback.json` snapshots to signed envelopes (including the curated **NVIDIA Broadcast** Wasm plugin).

---

## v0.1.6 — 2026-12-02

### Added
- **Curated License-Compatible SVG Icon Packs (`pkg/iconpack`, `internal/ui`)**:
  - Added SHA-256 verified **Settings → Icon Packs** catalog client and manager supporting 10 curated SVG icon packs (`Lucide`, `Tabler`, `Game-Icons.net`, `Fluent UI Emoji`, `Simple Icons`, `Remix Icon`, `Bootstrap Icons`, `Phosphor`, `Material Symbols`, `Feather`) with full license & attribution viewer (`LICENSE`, `NOTICE`, `ATTRIBUTION.txt`).
  - Added searchable, tag-ranked, category-filtered **Pick Button Icon** modal (`internal/ui/icon_picker_dialog.go`) with custom monochrome SVG tinting (`pkg/tile/render.go` `TintSVG`, `currentColor` fallback, negative-origin `viewBox` normalization) and Action Inspector foreground `SlotConfig.Icon` + **Override live plugin icon** controls (`pkg/deck/model.go`, `internal/app/engine.go`).
  - Added **Create & Export Icon Pack (`.pciconpack`)** wizard (`internal/ui/icon_packs_dialog.go`) and local ZIP / `.pciconpack` / Elgato `.streamDeckIconPack` / folder importer with per-icon tags & cross-platform native save dialogs (`internal/ui/native_dialog*.go`), documented in [docs/ICON_PACKS.md](docs/ICON_PACKS.md).
- **Persistent Application & Plugin File Logging (`cmd/poundcontrol/logging.go`, `internal/app`)**:
  - Mirrored standard Go logs and Wasm `pc_log` messages to `%APPDATA%\PoundControl\logs\poundcontrol.log` with 5 MiB size rotation (`.1`) and Windows-GUI-safe stderr handling.

### Changed
- **Deterministic Zero-Churn Documentation Screenshots (`internal/ui/docshots_test.go`)**:
  - Updated `captureWindowPNG` to skip unchanged writes via RGBA pixel comparison, pinned Web Deck pairing countdown clocks and mock OBS port (`4455`), and eliminated temporary/user-specific paths from captured fixtures.

### Fixed
- **Default Plugin Title Preservation on Custom Icon Override (`internal/app/engine.go`, `internal/ui/widgets.go`, `internal/webdeck/protocol.go`)**:
  - Tracked `SlotVisual.UserIcon` so overriding an action's artwork with a custom `SlotConfig.Icon` no longer triggers plugin-level `ActionDescriptor.HideTitle` suppression or `.sdPlugin` edge-to-edge canvas framing when the title matches the plugin's default.
- **WebAssembly Plugin Resilience & Auto-Recovery (`pkg/wasmplugin`)**:
  - Raised `defaultCallTimeout` from `5s` to `20s` (above `maxHTTPTimeout = 15s`) and clamped `pc_http_request` deadlines inside the outer call budget so slow HTTP responses return a clean JSON error to guest code rather than tripping the `wazero` module-kill deadline.
  - Surfaced non-zero `pc_handle_event` return codes from `Dispatch` and added automatic plugin restart with exponential backoff (`2s`, `5s`, `15s`, `30s`) and action catalog re-sync (`OnActionsChanged` / `OnStatusChange`).

---

## v0.1.5 — 2026-11-29

### Added
- **Built-In SVG Action Iconography (`pkg/tile/icons.go`)**:
  - Added 29 crisp vector SVG action icons wired across **OBS Studio**, **App & System Control**, **Core Navigation & Actions**, and **Soundboard**, rendered across the Action Catalog, Virtual Deck keypad, Pop-Out Pad, Multi-Action Sequence Editor, and LAN Web / Android Touch Deck.
- **Automated Documentation Screenshot Generators (`//go:build docshots`)**:
  - Added isolated headless desktop and mobile/companion screenshot test suites (`build.sh screenshots`, `build.ps1 -Target screenshots`) and refreshed all documentation screenshots in `docs/screenshots/`.

### Changed
- **Obsidian Slate Desktop Studio UI Polish (`internal/ui`)**:
  - Elevated card surfaces and subtle slate borders across Settings, Plugins, Curated Plugins catalog, Multi-Action Sequence Editor, OBS Studio, and Web Deck pairing views, with clickable live OBS and Web Deck header status pills and accessible high-contrast labels.
  - Reorganized **Settings → General** with side-by-side **Studio Overview** and **Application & Plugin Updates** cards and a compact 2-column **Custom Color Palette** grid, and surfaced **Install Archive...** plus live **Node.js runtime readiness** in **Plugins**.
  - Pinned the Action Inspector bottom action bar (`Move...`/`Copy` + `Save`/`Trigger`/`Clear`) with inline swatch `Presets` strips and clean scroll clearance.
- **Pop-Out Pad ↔ LAN Web / Android Touch Deck Visual Parity (`internal/ui`, `internal/webdeck`)**:
  - Unified Pop-Out Pad and LAN Web / Android Touch Deck around matching `1:1` square glowing keypad tiles, rounded Obsidian stage & encoder dial cards, semantic dial push labels (`Mute`, `100%`, `Reset`, `Push`), and crisp SVG tile rendering.

### Fixed
- **OBS Studio Source Visibility Hydration Race**:
  - Guarded asynchronous `refreshSceneItems` (`GetSceneItemList`) updates in `pkg/builtin/obs` with connection epoch tracking and per-source mutation sequence counters so background `warmSlotState` reads cannot overwrite newer `SetSceneItemEnabled` toggles or live `SceneItemEnableStateChanged` events.

## v0.1.4 — 2026-11-27

### Changed
- **Compressed Windows Setup Installer (`appinstaller@v0.2.0`) & Fyne v2.8.3**:
  - Switched `PoundControl-Setup.exe` to build-time zstd-compressed embedded payloads via `appinstaller@v0.2.0` (reducing installer size from ~57.1 MB to ~37.1 MB) and upgraded the Fyne GUI toolkit to `v2.8.3`.

---

## v0.1.3 — 2026-11-26

### Fixed
- **OBS Studio Audio Volume & Mute Hydration Race**:
  - Guarded asynchronous `warmSlotState` and `ensureInputVolumePct` RPC reads in the built-in OBS Studio provider (`pkg/builtin/obs`) with monotonic per-input mutation counters and connection epoch tracking so late `GetInputVolume` / `GetInputMute` responses cannot overwrite newer dial rotations, keypad volume changes, or live OBS events.
- **Release Publishing Reliability**:
  - Added `GH_REPO` to the `Publish GitHub Release` step in `.github/workflows/release.yml` so GitHub Actions release creation succeeds cleanly when artifacts are published from a checkoutless release job.

### Changed
- **Documentation (`mrpoundsign.com/PoundControl`)**:
  - Expanded GitHub Pages guides with step-by-step configuration instructions for OBS WebSocket v5 0–100% cubic faders, Curated WebAssembly plugins, and dynamic **TownCrier & Plugins** actions, and synced the HTML Wasm ABI reference with `pc_on_start`, `pc_register_actions`, borderless SVG tiles, and Wear OS feedback fields.

---

## v0.1.2 — 2026-11-26

### Added
- **Curated TownCrier & Plugins Integration (`com.github.mrpoundsign.towncrier.wasm`)**:
  - Added **TownCrier & Plugins** to the curated Wasm Plugin Catalog with SHA-256 verified installs from `TownCrier` GitHub Releases.
  - Added runtime dynamic action registration to the WebAssembly plugin ABI (`pc_on_start` export and `pc_register_actions` host import) so plugins can discover and expose live actions at startup and push real-time tile updates (`hideTitle: true` borderless 144×144 SVG tiles and Wear OS watch `feedback.label` / `feedback.sublabel` fields).
- **Round Wear OS Watch Deck UI**:
  - Updated the Wear OS companion deck with round-screen layout refinements and rotary bezel / crown dial input support.

### Changed
- **OBS 0–100% Cubic Perceptual Volume Fader**:
  - Switched the built-in OBS Studio Audio Volume action from raw decibels to OBS Studio's 0–100% cubic perceptual fader scale (`0.5%` step precision, dial push mute toggle or reset-to-100%, clean `-inf dB` / `null` handling, and automatic fallback compatibility for legacy `stepDb` / `targetDb` slot configs).
- **LAN & Mobile Reconnect Viewport Persistence**:
  - Preserved each browser/Android/Wear touch deck's active page/folder viewport cleanly across reconnects.
- **Guided Installer & Release Pipeline**:
  - Upgraded `cmd/installer` to `appinstaller@v0.1.0` for component-preserving silent self-updates and clean uninstalls, and standardized artifact filenames and SLSA OIDC attestation in GitHub Actions.

---

## v0.1.1 — 2026-11-25

### Added
- **Wear OS Companion App & Bluetooth Relay**:
  - Added the Wear OS smartwatch deck (`mobile/android/wear`) communicating with Desktop Studio via the Android companion phone relay over Wearable Data Layer, complete with a watch face complication.
- **Documentation Site (`mrpoundsign.com/PoundControl`)**:
  - Added GitHub Pages documentation covering features, installation across all desktop/mobile targets, SHA-256 + SLSA verification, and the full WebAssembly Plugin ABI specification.

### Changed
- **Licensing & Provenance**:
  - Switched repository license to GNU Affero General Public License v3.0 (AGPL-3.0) and added Wear OS APK builds and keyless SLSA Build Provenance attestations to releases.

---

## v0.1.0 — 2026-11-24

### Added
- **Initial Release of PoundControl**:
  - Cross-platform open-source macro deck and studio built with Go and Fyne for Windows, macOS, and Linux, plus an Android companion app and zero-install encrypted LAN Web Touch Deck (Ed25519 + SPAKE2 + HMAC pairing).
  - Multi-action sequences with delays/reordering, floating Virtual Desktop Deck pop-out, and global hotkeys.
  - Built-in **Core**, **OBS Studio (WebSocket v5)**, **Soundboard**, and **Apps & System Control** plugins alongside an **Elgato `.sdPlugin`** host and pure-Go **`wazero` WebAssembly** plugin sandbox with OS Keyring secret storage.
