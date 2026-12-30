### Added

- Native Blood (`v0.0.26`, pinned via `blood/workspace.blood`) rewrite of PoundControl under `blood/` with 15 member packages (`pc-deck`, `pc-plugin`, `pc-secrets`, `pc-tls`, `pc-tile`, `pc-audio`, `pc-platform`, `pc-builtin`, `pc-wasm`, `pc-sdplugin`, `pc-pluginmgr`, `pc-webdeck`, `pc-app`, `pc-kit`, `pc-desktop`) alongside the existing Go and Android/Wear OS codebases.
- Obsidian Slate desktop Studio (`pc-desktop`) with a separate floating Pop-Out Pad OS window, custom plugin/catalog/action/tile GPU icon textures, SVG `<text>` overlay compositing via Windows GDI, framed full-tile artwork mode for hidden-title/WASM tiles, declarative Plugin Config master-detail forms, redesigned `Settings -> General` (with custom color palette swatches and tray options), and `Plugins` overview parity.
- Windows system tray icon, titlebar/taskbar icon (embedded from `assets/icon.png`), close-to-tray interception, and `--minimized` startup support.
- Live OBS WebSocket v5 slot visual hydration (`GetSceneItemList`, `GetInputVolume`, `GetInputMute`), live color and `hideTitle` precedence parity, multi-viewport WASM `WillAppear` notifications (including WebDeck clients on non-desktop profiles such as Tablet), and OS keyring secret hydration.
- Non-blocking LAN Web Deck HTTP/WS server (`SPAKE2 + Ed25519`) with embedded base64 PWA assets, `HEAD` support, outbound-route LAN IPv4 discovery, persistent Ed25519 host identity, and independent per-device viewports.

### Changed

- Updated `build.sh` and `build.ps1` installer targets to package the native Blood Windows binary (`PoundControl-blood.exe`) as `poundcontrol.exe` inside `PoundControl-Setup.exe` by default (while preserving `INSTALLER_SOURCE=go` / `-InstallerSource go`).
