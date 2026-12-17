### Added
- **Searchable Dynamic Select Picker (`internal/ui`)**: Upgraded `OptionsKey`-backed `FieldSelect` fields in the Action Inspector (`dynamicSelectControl`) with multi-word live filtering across option labels and values, plus a magnifying-glass button opening a searchable modal list picker.

### Changed
- **Human-Readable Dynamic Select Labels (`internal/ui`)**: `OptionsKey` dropdowns now display `Label` (e.g., `Group / Name`) while persisting `Value` (action ID), and automatically upgrade raw saved IDs to labels when `RefreshDynamicOptions()` runs.
