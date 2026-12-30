# PoundControl Blood Rewrite Architecture (`v0.0.26`, Windows-First)

Complete package map, platform bridge design, and compatibility notes for rewriting PoundControl (`github.com/mrpoundsign/PoundControl`, Go `0.2.1`) in Blood `v0.0.26`.

> **Isolation Rule:** The existing Go (`cmd/`, `internal/`, `pkg/`) and Kotlin (`mobile/android/`) sources remain untouched. All Blood rewrite code lives under `blood/`.

## Reference Assets
- **Go PoundControl source**: `../../{cmd,internal,pkg}/`
- **Android / Wear OS companion**: `../../mobile/android/` (`:protocol`, `:app`, `:wear`)
- **App icon**: `../../assets/icon.png` (converted to multi-resolution `pc-desktop/icon.ico`)
- **Blood reference workspaces**: `CrowdDJ/blood/` and `TownCrier/blood/`

## Package DAG (15 Members)

| Blood Package | Internal Name | Go Source Equivalent | Dependencies (Path / `.Blood`) | Responsibility |
|---|---|---|---|---|
| `pc-deck` | `pc_deck` | `pkg/deck/` | `std` only | Core domain model: `GridSize`, `Coordinates`, `ControllerKind`, `Profile`, `Page`, `Folder`, `ActionBinding`, `DialBinding`, atomic JSON store (`std.json` + `std.sys.Fs`). |
| `pc-plugin` | `pc_plugin` | `pkg/plugin/` | `pc-deck` | Unified `Plugin`, `Provider`, `Action`, `ActionSchema`, runtime dispatch interfaces, and registry. |
| `pc-secrets` | `pc_secrets` | `pkg/secrets/` | FFI (stub -> Wave 1 C bridge) | OS credential storage (Windows Credential Manager / Linux `libsecret-1` dlopen) plus in-memory test store. |
| `pc-tls` | `pc_tls` | (adapted from `cdj-tls`/`tc-tls`) | FFI (stub -> Wave 1 C bridge) | OS-native TLS 1.2/1.3 (Windows Schannel, Linux OpenSSL 3 `dlopen`), HTTPS/1.1 client, and RFC 6455 WebSocket-over-TLS. |
| `pc-tile` | `pc_tile` | `pkg/tile/`, `pkg/iconpack/` | `pc-plugin`, `pc-deck`; `image`, `svg`, `zip`, `crypto` | Tile/button image, SVG (`<rect rx>` -> `ry` normalization), title/state compositor, full-bleed art rules, and signed icon pack catalog/archive manager. |
| `pc-audio` | `pc_audio` | `pkg/builtin/soundboard/` (audio layer) | `audio`, `flac` | Soundboard audio decoding/synthesis and playback primitives. |
| `pc-platform` | `pc_platform` | `internal/{hotkey,screenlock,singleinstance}/`, `internal/ui/{native_dialog,pi_viewer,tray}*.go`, `pkg/builtin/apps/` (OS bridge) | FFI (stub -> Wave 1 C bridge) | Global hotkeys, screen lock detection, single-instance lock, app/URL launcher, system tray, native file dialogs, and WebView2 Property Inspector bridge. |
| `pc-builtin` | `pc_builtin` | `pkg/builtin/{core,obs,apps,soundboard}/` | `pc-deck`, `pc-plugin`, `pc-tls`, `pc-tile`, `pc-audio`, `pc-platform`, `pc-secrets` | Built-in native actions: pages/folders/profiles/multi-actions (`core`), OBS WebSocket v5 (`obs`), app/URL/HTTP/macro/media (`apps`), and soundboard (`soundboard`). |
| `pc-wasm` | `pc_wasm` | `pkg/wasmplugin/` | `pc-deck`, `pc-plugin`, `pc-tls`; FFI (stub -> Wave 1 C bridge) | Sandboxed WebAssembly plugin runtime (`pc_on_start`, `pc_register_actions`, live action catalog refresh, fuel/deadline limits, compile caching). |
| `pc-sdplugin` | `pc_sdplugin` | `pkg/sdplugin/` | `pc-deck`, `pc-plugin`, `pc-tls`, `pc-tile`, `pc-platform`; `html`, `zip` | Elgato Stream Deck SDK v2/v3 `.sdPlugin` manifest loader, process supervisor, Node.js runtime helper, Marketplace catalogue, HTML schema extraction, and WebSocket host. |
| `pc-pluginmgr` | `pc_pluginmgr` | `pkg/pluginmgr/` | `pc-tls`, `pc-deck`, `pc-plugin`, `pc-wasm`, `pc-sdplugin`; `zip`, `crypto` | Curated plugin registry, signature verification, archive installation, and self/plugin updater. |
| `pc-webdeck` | `pc_webdeck` | `internal/webdeck/` | `pc-deck`, `pc-plugin`, `pc-tile`, `pc-platform`; `http` | LAN HTTP/WS touch deck server, pairing/auth (Ed25519/X25519/HMAC-SHA256), per-client independent viewports, and `.sdPlugin` Property Inspector HTTP bridge. |
| `pc-app` | `pc_app` | `internal/app/` | All 12 packages above | `Engine` controller, atomic config/profile persistence, viewport management, subscriptions, plugin lifecycle wiring, and action execution. |
| `pc-kit` | `pc_kit` | `internal/ui/theme.go`, `widgets.go`, `surface_helpers.go` | `ui`, `ui.tokens`, `image`, `motion` | Obsidian Slate (`#0A0A0C`), Chrome White (`#FFFFFF`), Electric Sky Blue (`#38BDF8`) design tokens, reusable controls, deck tiles, and dial widgets. |
| `pc-desktop` | `pc_desktop` | `cmd/poundcontrol/`, `internal/ui/*.go` | `pc-kit`, `pc-app`, all 12 core packages; `ui`, `ui.tokens`, `image`, `motion`, `http` | Main native desktop studio (`entry: "pc_desktop.main"`), inspector, multi-action editor, plugin/icon pack dialogs, settings, pop-out pad, and Windows PE metadata/icon. |

## Dependency Layering

```text
Layer 0 (leaf):      pc-deck, pc-secrets, pc-tls, pc-audio, pc-platform, pc-kit
Layer 1 (core):      pc-plugin, pc-tile, pc-wasm
Layer 2 (hosts):     pc-builtin, pc-sdplugin, pc-webdeck
Layer 3 (managers):  pc-pluginmgr
Layer 4 (engine):    pc-app
Layer 5 (app):       pc-desktop
```

## Key Architectural Requirements

### 1. WebView2 Property Inspector (PI) Feature Reduction
The Go implementation embeds `github.com/jchv/go-webview2` in `internal/ui/pi_viewer_windows.go` for rendering interactive HTML Property Inspector pages from `.sdPlugin` bundles and Marketplace detail pages.
In the Blood rewrite, `pc-platform` hosts the minimal C/WebView2 bridge (`WebView2Loader.dll` on Windows) strictly reduced to what PI pages require:
- Single managed PI window (`440x640`, centered, auto-focused, persistent cache dir under user cache `PoundControl/WebView2`).
- `Open(title, target_url)` (reuse existing window when running, dispatch title/navigation + bring-to-foreground) and `CloseAll()`.
- No general-purpose JS-to-Blood RPC framework or browser chrome; all plugin state flows through the local `pc-webdeck` PI HTTP/WebSocket bridge.
- Clean fallback to OS default browser (`open_url`) when WebView2 runtime is unavailable (and on Linux/macOS).

### 2. Pop-Out Pad Mode (`PopOutPad`)
Mirroring `internal/ui/popout_pad.go`, `pc-desktop` provides a distraction-free, always-live floating Run Mode deck window backed by an independent `pc-app` viewport:
- Own `viewport_id` registered with the engine (`FollowHost` toggleable via profile selector: "Follow Studio" or any pinned profile).
- Independent `PageIndex`, `FolderStack`, navigation (`← Back`, `Prev`, `Next`), and keypress/dial press/dial rotate dispatch.
- Renders keypad tiles and rotary encoder dials without edit-mode coordinate overlays.
- Cleanly unsubscribes and unregisters its viewport when closed.

### 3. Android & Wear OS Wire Compatibility (`mobile/android/`)
`pc-webdeck` MUST remain wire-compatible with the existing Kotlin companion apps (`:protocol`, `:app` phone deck, `:wear` Wear OS round watch) without requiring Kotlin changes:
- **Handshake & Signed Framing**:
  - `WSAuthHello` (`type`, `hostId`, `hostName`, `hostPublicKey`, `serverNonce`)
  - `WSAuthResponse` (`type`, `deviceId`, `clientNonce`, `clientEphPub`, `clientSig`)
  - `WSAuthOK` (`type`, `sessionId`, `serverEphPub`, `hostSig`)
  - `WSSignedFrame` (`seq`, `payload`, `mac` — monotonic sequence + HMAC-SHA256)
- **Server Messages**: `ServerMessage` (`type`, `snapshot`, `message`) with `ClientSnapshot` containing `activeProfileId`, `activeProfileName`, `followHost`, `profiles`, `grid`, `dials`, `pageIndex`, `pageCount`, `pageName`, `folderPath`, `inFolder`, `slots` (`ClientSlot`), and `dialSlots` (`ClientDial`).
- **Client Commands**: `ping`, `keyDown`, `keyUp`, `dialRotate`, `dialPress`, `prevPage`, `nextPage`, `closeFolder`, `switchProfile`, `setFollowHost`, `configureSession`, `unpair`.
- **Independent Client Viewports**: Paired devices persist their own `Profile`, `PageIndex`, and `FolderStack` across reconnects instead of snapping back to the desktop window's active view.
- **Sanitized Payload**: Action configuration settings and secrets are strictly omitted from `ClientSnapshot`, `ClientSlot`, and `ClientDial`.
- **Wear OS Expectations**: `feedback.label` / `feedback.sublabel` are populated cleanly on slots, and dial indicator percentages align with the watch's cubic volume curve.

## Workspace Grants
Transitive `.Blood` dependencies required by `http`:
- `Grant { via: ["http", "schedule"], caps: [.Clock] }`
- `Grant { via: ["http", "tls"], caps: [.Fs] }`
- `Grant { via: ["http", "tls.io"], caps: [.Fs, .Net] }`

## Build & Verification
```sh
export PATH="$HOME/.blood/bin:$PATH"
cd blood
BLOOD_DB=/tmp/pc-blood-db-<role> blood pkg fetch
BLOOD_DB=/tmp/pc-blood-db-<role> blood check
BLOOD_DB=/tmp/pc-blood-db-<role> blood test
```
