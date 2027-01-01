### Added

- Native Blood (`v0.0.26`, pinned via `blood/workspace.blood`) rewrite of PoundControl under `blood/` with 15 member packages (`pc-deck`, `pc-plugin`, `pc-secrets`, `pc-tls`, `pc-tile`, `pc-audio`, `pc-platform`, `pc-builtin`, `pc-wasm`, `pc-sdplugin`, `pc-pluginmgr`, `pc-webdeck`, `pc-app`, `pc-kit`, `pc-desktop`).
- Obsidian Slate desktop Studio (`pc-desktop`) with a separate floating Pop-Out Pad OS window, custom plugin/catalog/action/tile GPU icon textures, SVG `<text>` overlay compositing via Windows GDI, framed full-tile artwork mode for hidden-title/WASM tiles, declarative Plugin Config master-detail forms, redesigned `Settings -> General` (with custom color palette swatches and tray options), and `Plugins` overview parity.
- Windows system tray icon, titlebar/taskbar icon (embedded from `assets/icon.png`), close-to-tray interception, and `--minimized` startup support.
- Live OBS WebSocket v5 slot visual hydration (`GetSceneItemList`, `GetInputVolume`, `GetInputMute`), live color and `hideTitle` precedence parity, multi-viewport WASM `WillAppear` notifications (including WebDeck clients on non-desktop profiles such as Tablet), and OS keyring secret hydration.
- Non-blocking LAN Web Deck HTTP/WS server (`SPAKE2 + Ed25519`) with embedded base64 PWA assets, `HEAD` support, outbound-route LAN IPv4 discovery, persistent Ed25519 host identity, and independent per-device viewports.

### Changed

- Removed the legacy Go/Fyne desktop implementation (`cmd/poundcontrol/`, `pkg/`, and legacy `internal/*` packages) and slimmed `go.mod` down to the Windows Guided Setup Installer (`cmd/installer/`) and example WASI plugin (`examples/wasm-pomodoro/`).
- Cut over `build.sh`, `build.ps1`, `.githooks/pre-commit`, and GitHub Actions CI/Release workflows (`ci.yml`, `release.yml`) to build, lint, test, smoke-test, and package the native Blood desktop binaries across Linux, Windows, and macOS alongside `PoundControl-Setup.exe` and the Android/Wear OS APKs.

### Fixed

- Fixed WebDeck/Android clients with `Follow Studio: Off` still tracking Studio profile switches when their persisted `profileId` was empty or deleted: initial profiles are now pinned on first connect/snapshot, toggling `Follow Studio` from On to Off captures Studio's active profile/page/folder, `closeFolder` no longer double-pops nested folders, and client viewport changes are persisted to disk.
