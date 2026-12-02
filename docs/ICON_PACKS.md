# PoundControl Icon Packs (`.pciconpack`)

PoundControl supports open, redistributable button icon packs with searchable tags, dynamic SVG tinting, license/attribution tracking, and a built-in pack creator.

## Installing Icon Packs

Open **Settings → Icon Packs** (or click **Pick... → Get / Manage Packs...** on any button's **Button Icon** field in the Action Inspector):

![Settings Icon Packs Catalog](screenshots/settings-icon-packs.png)

- **Curated Catalog**: One-click install/uninstall of license-compatible SVG icon packs hosted in [`mrpoundsign/PoundControl-Plugins`](https://github.com/mrpoundsign/PoundControl-Plugins) (`iconpacks.json`), verified via SHA-256 checksums.
- **Import Local Pack...**: Install `.pciconpack` or `.zip` packs, or Elgato `.streamDeckIconPack` archives (`manifest.json` + `icons.json`).
- **Import Folder...**: Import any folder of `.svg` / `.png` files (immediate subfolders become categories, filenames become display names and search tags).

## Searching, Tinting & Applying Button Icons

Click **Pick...** next to **Button Icon** in the Action Inspector to search across installed packs by icon name, category, or search tags, preview dynamic foreground tinting (or original brand/emoji colors), and view license attribution:

![Searchable Icon Picker](screenshots/icon-picker-dialog.png)

Buttons store a content-hashed copy of their selected (and tinted) icon inside `<configDir>/assets/`, so buttons keep working even if you later uninstall the icon pack. By default, live dynamic plugin images (such as timers or toggle states) still take precedence; enable **Override live plugin icon** when you want your custom icon to stay fixed.

## Creating & Distributing Your Own `.pciconpack`

You can build a `.pciconpack` archive either inside **Settings → Icon Packs → Create / Export Pack...** or directly as a standard `.zip` archive with UTF-8 paths:

![Create and Export Icon Pack](screenshots/create-icon-pack-dialog.png)

```text
my-pack.pciconpack
├── pack.json           # Required pack manifest and searchable icon index
├── LICENSE             # Recommended license text (CC0-1.0, MIT, ISC, Apache-2.0, CC-BY-3.0/4.0)
├── NOTICE              # Optional trademark or legal notices
├── ATTRIBUTION.txt     # Optional contributor list
└── icons/
    ├── mic-off.svg
    └── ...
```

### `pack.json` Schema (`schemaVersion: 1`)

```json
{
  "schemaVersion": 1,
  "id": "my-pack",
  "name": "My Stream Icons",
  "version": "1.0.0",
  "author": "Your Name",
  "license": "CC0-1.0",
  "homepage": "https://example.com/my-pack",
  "attribution": "Your Name (CC0 1.0 Public Domain)",
  "tintable": true,
  "icons": [
    {
      "id": "mic-off",
      "name": "Mic Off",
      "file": "icons/mic-off.svg",
      "category": "Audio",
      "tags": ["mic", "mute", "audio", "off"],
      "tintable": true,
      "defaultColor": "#FFFFFF"
    }
  ]
}
```

### SVG Tips for Clean Rendering & Tinting

- For monochrome packs that users can recolor dynamically in the Icon Picker, use `currentColor` on `stroke` or `fill` (for example `stroke="currentColor" fill="none"` or `fill="currentColor"`).
- For multi-color packs (such as flat emoji or full-color illustrations), set `"tintable": false` at the pack or icon level so original colors are preserved.
- Keep SVGs self-contained with explicit `viewBox` attributes and standard vector primitives (`<path>`, `<circle>`, `<rect>`, `<line>`, `<polygon>`, `<polyline>`), avoiding CSS `<style>` blocks or `<filter>` effects.
