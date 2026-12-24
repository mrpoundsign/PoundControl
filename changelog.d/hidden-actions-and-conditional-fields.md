### Added
- **Hidden / Legacy Action Support (`pkg/plugin`, `pkg/wasmplugin`, `internal/ui`)**: Added `hidden` (`json:"hidden,omitempty"`) on `ActionDescriptor` and WASM `GuestAction` so legacy or internal actions stay registered for rendering and dispatch on existing deck slots while being omitted from the Action Catalog palette, search, and Plugins tab action counts.
- **Conditional Inspector Fields (`pkg/plugin`, `internal/ui`)**: Added `visibleWhen` (`{"key", "equals", "in"}`) on `SettingField` so inspector rows dynamically show or hide based on other field values (including searchable `optionsKey` dropdowns) and hidden fields are omitted from collected and validated settings.
- **Static Options Fallback for Dynamic Selects (`internal/ui`)**: Searchable `select` fields using `optionsKey` now fall back to static `options` when dynamic options have not yet been pushed by the plugin.

### Fixed
- **Per-Plugin Action Catalog Grouping (`internal/ui`)**: Plugins that share the same category name (for example, a WASM plugin and a legacy `.sdPlugin` both declaring `TownCrier`) now appear in separate, disambiguated Action Catalog groups (such as `TownCrier (WASM)` and `TownCrier (Stream Deck)`) with independent expand/collapse state.

