### Added
- **Lock-Screen Action Gating (`internal/screenlock`, `pkg/deck`, `internal/app`, `internal/ui`)**:
  - Added an **Allow actions while OS screen is locked** setting (default **off**) under **Settings → General** (in **System Tray, Startup & Security**), persisted in `deck.Config.AllowActionsWhileLocked`.
  - Added cross-platform OS session lock detection (`internal/screenlock`) using `WTSQuerySessionInformationW` / `OpenInputDesktop` on Windows, CoreGraphics `CGSessionCopyCurrentDictionary` on macOS, and `org.freedesktop.login1` / screensaver D-Bus queries on Linux (failing open when unavailable).
  - Blocked keypad press/release, dial rotate/press, and `TriggerAction` execution with `app.ErrScreenLocked` while the OS screen is locked and the setting is off, while still allowing AutoBack and viewport navigation commands.
