# PoundControl — Agent & Project Knowledge Base (AGENTS.md)

## 1. User Preferences & Working Rules

> [!IMPORTANT]
> Always adhere strictly to these core working preferences:
> 1. **True Pair Programming Assistant (No "Vibe Coding")**: The user is an experienced, knowledgeable developer and lead. Never act like an autonomous black box. When investigating an issue or unexpected behavior, always communicate technical findings, underlying root causes, and mechanics to the user *first*. Discuss and align before creating GitHub issues or making code changes.
> 2. **Feedback & Explicit Approval on Decisions**: Always present clear options, findings, and proposed designs, then wait for user approval before moving forward. Never jump ahead to file tickets, create branches, or write code based on assumptions. Once a specific plan is approved, executing that agreed plan autonomously is expected, but any new findings, deviations, or decisions must pause for communication and approval.
> 3. **One ticket at a time**: We work on exactly one issue/ticket at a time unless explicitly directed otherwise. Exactly **1 commit per issue** (aspirational goal; multiple commits or tickets on a branch only when aligned).
> 4. **Pre-Commit Quality Gate**: Before every single commit, ALWAYS run:
>    - Blood (`blood/`): `blood check`, `blood lint` (0 errors, 0 warnings), and `blood test --timeout 60` (all tests must pass)
>    - Go installer (`cmd/installer`, `internal/version`, `assets`):
>      - `go fix -diff ./cmd/installer/... ./internal/version/... ./assets/...` (must report 0 diff)
>      - `go vet ./cmd/installer/... ./internal/version/... ./assets/...`
>      - `golangci-lint-v2 run ./cmd/installer/... ./internal/version/... ./assets/...` (must report 0 issues)
>      - `go test -race -count=1 ./cmd/installer/... ./internal/version/... ./assets/...` (all tests must pass)
>    *(Note: Do NOT pass bare `./...` to Go tools in WSL after Gradle builds — it traverses `mobile/android/.gradle/` and `mobile/android/*/build/` over 9P and hangs.)*
> 5. **User tests GUI before committing**: Always stop and let the user manually test the GUI binary (`build/bin/PoundControl-blood.exe` / `build/bin/poundcontrol`) before any changes are committed to git. Never launch GUI binaries interactively in agent subshells.
> 6. **Prioritize Built-in Agent Tools Over Shelling Out**: Always use built-in tools (`read_file`, `write_file`, `edit_file`) for inspecting and editing files. Only shell out via `run_command` when strictly necessary (e.g., git operations, building/running tests, linting, or `gh` CLI).
> 7. **In-Place Build Outputs & Windows Staging**: Keep compiled binaries, installers, and runtime artifacts in `build/bin/` (gitignored), and stage Windows `.exe` outputs into `C:\Users\mrpou\Documents\Projects\Builds\PoundControl\<branch>\` when building from WSL.
> 8. **Planning Repository Independence**: `planning/` is its own local-only git repository (`main`, no remote) ignored by the root `.gitignore`. Planning commits happen independently inside `planning/` referencing ticket/milestone IDs.
> 9. **Always Link PRs, Issues, and CI Runs**: Whenever creating or referencing GitHub Pull Requests, Issues, or Actions CI runs, always include clickable Markdown links.
> 10. **GitHub CLI Issue & PR Bodies via Files**: PowerShell mangles markdown backticks and escapes when passing strings inline to `gh`. Always write multiline issue or PR bodies to a temporary file in `build/` and pass `--body-file`, then clean up the temporary file.
> 11. **Strict Test Configuration & Directory Isolation**: NEVER write tests that read or write real user configuration locations (`%APPDATA%`, `~/.config`, etc.). Tests MUST always use in-memory stores or temp directories.
> 12. **Explicit Approval for Pull Requests**: Never open a Pull Request without explicit user approval. Release merges from `dev` to `main` occur via GitHub PR listing `Closes #<id>` for completed issues.

---

## 2. Project Overview & Mission

**PoundControl** is a cross-platform (Windows, Linux, macOS), open-source programmable macro & stream deck application written natively in **Blood** (`v0.0.26`, `pkg/ui`). It pairs a **Native Virtual Desktop Deck** (with global hotkeys, system tray, and a floating Pop-Out Pad OS window) and a **LAN Web / Mobile / Tablet / Wear OS Touch Deck** with a unified three-pillar plugin architecture:

- **Primary Repository**: `github.com/mrpoundsign/PoundControl`
- **License**: GNU Affero General Public License v3.0 (AGPL-3.0)
- **Visual Identity**: Obsidian Slate (`#0A0A0C`), Chrome White (`#FFFFFF`), and Electric Sky Blue (`#38BDF8`).
- **Core Stack**:
  - **Desktop Studio**: Native **Blood `v0.0.26`** (`blood/`, 15 workspace packages, GPU-accelerated `pkg/ui` — D3D12/DirectWrite on Windows, Vulkan on Linux, Metal on macOS)
  - **Windows Guided Setup Installer**: Slim Go 1.27 + `github.com/mrpoundsign/appinstaller` (`cmd/installer/`) packaging `PoundControl-blood.exe` as `poundcontrol.exe`
  - **Mobile / Wear OS Companion**: Kotlin multi-module Android + Wear OS app (`mobile/android/`)
  - **Built-in Plugins**: `core` (pages/folders/profiles/multi-actions), `obs` (OBS WebSocket v5), `apps` (app/script launch, URLs, HTTP/WS webhooks, hotkeys/macros, media controls, clipboard), `soundboard` (WAV/MP3/OGG/FLAC mixer)
  - **External Plugins**: Elgato Stream Deck SDK v2/v3 `.sdPlugin` WebSocket host (with WebView2 / browser Property Inspector bridge) and WebAssembly WASI reactor plugins (supporting Go, TinyGo, Rust, Zig, C/C++)

---

## 3. Architecture & Codebase Map

```text
PoundControl/
├── assets/               # Application icon (SVG/PNG) & Go embed resource for cmd/installer
├── blood/                # Native Blood v0.0.26 workspace (primary desktop studio & core)
│   ├── workspace.blood   # Pinned toolchain & 15 member packages
│   ├── pc-deck/          # Core domain types (GridSize, Coordinates, Profile, Page, Store)
│   ├── pc-plugin/        # Unified Plugin/Provider/Action abstractions & registry
│   ├── pc-secrets/       # OS credential store (Windows CredMan / Linux libsecret) & memory store
│   ├── pc-tls/           # TLS/HTTPS client bridge
│   ├── pc-tile/          # Tile/SVG compositor, <rect rx>->ry normalization, icon pack catalog
│   ├── pc-audio/         # Soundboard decoder & multi-voice mixer
│   ├── pc-platform/      # Native OS bridge (hotkeys, tray, screenlock, dialogs, WebView2, LAN IPv4)
│   ├── pc-builtin/       # Built-in providers (core, OBS WebSocket v5, apps, soundboard)
│   ├── pc-wasm/          # Sandboxed WebAssembly plugin runtime & cache
│   ├── pc-sdplugin/      # Elgato .sdPlugin manifest loader, supervisor, HTML schema & WS host
│   ├── pc-pluginmgr/     # Curated plugin catalog, signature verification & updater
│   ├── pc-webdeck/       # LAN HTTP/WS touch deck (SPAKE2 + Ed25519), embedded PWA & viewports
│   ├── pc-app/           # AppController, atomic config store, undo/redo, live dispatch
│   ├── pc-kit/           # Obsidian Slate design tokens, deck tiles, dials & QR renderer
│   ├── pc-desktop/       # Main Studio GUI, Pop-Out Pad window, docshots & --smoke harness
│   └── scripts/          # Windows cross-build wrappers (build-windows.sh / build-windows.ps1)
├── build/
│   └── bin/              # Local compiled binaries & installers (gitignored)
├── cmd/
│   └── installer/        # Slim Go/appinstaller Windows Guided Setup Installer
├── docs/                 # WASM_PLUGIN_ABI.md specification & GitHub Pages site
├── examples/             # Reference WASM plugin examples (Go/TinyGo)
├── internal/
│   └── version/          # Shared AppName/AppID/Version constants for cmd/installer & build scripts
├── mobile/
│   └── android/          # Kotlin multi-module companion (:protocol, :app phone deck, :wear Wear OS)
├── planning/             # Local-only git repo (PRDs & task lists per milestone/ticket)
├── build.ps1             # Windows PowerShell Blood + installer + Android build script
├── build.sh              # Linux/macOS/WSL Blood + installer + packaging script
└── .golangci.yml         # golangci-lint v2 configuration (for cmd/installer)
```

---

## 4. Testing, Builds & Runtime Patterns

1. **Cross-Platform Builds**:
   - **Linux / macOS / WSL Bash (`./build.sh`)**:
     - `./build.sh lint` (`go fix -diff`, `go vet`, `golangci-lint-v2` on installer packages + `blood lint`)
     - `./build.sh test` (`go test -race` on installer packages + `blood check && blood test --timeout 60`)
     - `./build.sh gui` (native Blood release build -> `build/bin/poundcontrol`)
     - `./build.sh gui-win` (Windows Blood release build via `blood/scripts/build-windows.sh` -> `build/bin/PoundControl-blood.exe` & `poundcontrol.exe`)
     - `./build.sh installer` (packs Blood Windows exe into `build/bin/PoundControl-Setup.exe`)
     - `./build.sh screenshots` (headless Blood docshots -> `docs/screenshots/`)
   - **Windows PowerShell (`.\build.ps1`)**:
     - `.\build.ps1` (lint + test + Blood GUI build)
     - `.\build.ps1 -Target gui` / `-Target installer` / `-Target lint` / `-Target test` / `-Target android`
2. **Android & Wear OS Companion (`mobile/android/`)**:
   - Build and run unit tests with `.\gradlew.bat :protocol:testDebugUnitTest :app:testDebugUnitTest :wear:testDebugUnitTest :app:assembleDebug :wear:assembleDebug` inside `mobile\android\`.
   - Deploy APKs with `adb -s <serial> install -r ...`.
3. **Config & Test Isolation**:
   - Any persistent configuration or plugin data store must accept an explicit base directory or memory store so unit tests never touch real user config directories.
4. **Key Runtime Patterns**:
   - **Dynamic WASM Action Registration**: `blood/pc-wasm` supports `pc_on_start` and `pc_register_actions` with live catalog refresh (`sync_external_plugins`) and multi-viewport `WillAppear` notifications.
   - **Independent Client Viewports Across Reconnects**: `blood/pc-webdeck` + `blood/pc-app` (`PairedDevice`) pin unpinned initial profiles on first connect, capture Studio's viewport when toggling Follow Studio Off, and persist each paired phone/watch/web client's independent `profileId`, `pageIndex`, `folderStack`, and `followHost` to disk.
   - **Borderless Full-Art Tiles & Rounded SVG Rects**: Full-bleed `.sdPlugin` / hidden-title tiles render in framed full-art mode; `blood/pc-tile` normalizes `<rect rx>` → `ry` and composites SVG `<text>` runs via Windows GDI at 2× supersampling.
   - **Wear OS Round Watch UI (`WearMainActivity.kt`)**: Omits the top profile banner, places `Menu` at top center and a single `⇄ Dials` / `⇄ Keys` toggle at bottom center, displays `feedback.label` / `feedback.sublabel` before falling back to `"Key"`, and drives the cubic 0–100% OBS dial volume curve.
