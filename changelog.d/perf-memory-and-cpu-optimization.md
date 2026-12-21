### Changed
- Set a default Go garbage collector target of `GOGC=50` when the `GOGC` environment variable is unset to reduce idle heap headroom.
- Skipped redundant tile and dial `Refresh()` calls in `deckTileWidget.ApplySlot` and `dialFaceWidget.ApplySlot` when rendered state and selection are unchanged.

### Fixed
- Unloaded `wazero.Runtime` instances for disabled WebAssembly plugins (both at startup and when toggled off in Settings → Plugins) while preserving manifest metadata so disabled plugins remain visible and reload cleanly when re-enabled.
- Paused active tile shimmer animations while PoundControl is hidden in the system tray or launched with `--minimized`, resuming automatically when the window is restored.
