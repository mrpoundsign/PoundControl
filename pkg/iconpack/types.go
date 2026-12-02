// Package iconpack manages redistributable SVG/PNG icon packs (.pciconpack, Elgato .streamDeckIconPack,
// and raw icon folders), tag-ranked search, SVG tint materialization, pack creation, and the curated catalog.
package iconpack

import (
	"slices"
	"strings"
)

// CurrentSchemaVersion is the supported pack.json schema version.
const CurrentSchemaVersion = 1

// Manifest describes a single icon pack's metadata and indexed icons (pack.json).
type Manifest struct {
	SchemaVersion int         `json:"schemaVersion"`
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Version       string      `json:"version"`
	Author        string      `json:"author"`
	License       string      `json:"license"`
	Homepage      string      `json:"homepage,omitempty"`
	Attribution   string      `json:"attribution"`
	Tintable      *bool       `json:"tintable,omitempty"`
	Icons         []IconEntry `json:"icons"`
}

// IsTintable reports whether icons in this pack default to supporting foreground tinting.
func (m Manifest) IsTintable() bool {
	if m.Tintable == nil {
		return true
	}
	return *m.Tintable
}

// IconEntry describes a single icon inside a pack.json manifest.
type IconEntry struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	File         string   `json:"file"`
	Category     string   `json:"category,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	Author       string   `json:"author,omitempty"`
	Tintable     *bool    `json:"tintable,omitempty"`
	DefaultColor string   `json:"defaultColor,omitempty"`
}

// IsTintable reports whether this icon supports foreground color tinting, falling back to packDefault.
func (e IconEntry) IsTintable(packDefault bool) bool {
	if e.Tintable == nil {
		return packDefault
	}
	return *e.Tintable
}

// InstalledPack represents an icon pack installed on disk inside the packs directory.
type InstalledPack struct {
	Manifest        Manifest
	Dir             string
	LicenseText     string
	NoticeText      string
	AttributionText string
}

// IconRef represents a search result referencing an icon within an installed pack.
type IconRef struct {
	PackID      string
	PackName    string
	License     string
	Attribution string
	PackTint    bool
	Entry       IconEntry
}

// CatalogEntry describes a curated icon pack listed in iconpacks.json.
type CatalogEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Author      string `json:"author"`
	License     string `json:"license"`
	Attribution string `json:"attribution"`
	Category    string `json:"category"`
	Description string `json:"description"`
	Homepage    string `json:"homepage,omitempty"`
	IconURL     string `json:"icon,omitempty"`
	Tintable    bool   `json:"tintable"`
	Featured    bool   `json:"featured,omitempty"`
	IconCount   int    `json:"iconCount"`
	SizeBytes   int64  `json:"sizeBytes"`
	DownloadURL string `json:"download_url"`
	SHA256      string `json:"sha256"`
}

// SearchOptions filters and limits Manager.Search results.
type SearchOptions struct {
	Query    string
	PackID   string
	Category string
	Limit    int
}

// Slugify converts an arbitrary name or identifier into a lowercase [a-z0-9-] slug.
func Slugify(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	b.Grow(len(s))
	lastDash := true
	for i := range len(s) {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "pack"
	}
	return out
}

// TitleFromSlug converts a hyphen/underscore slug like "mic-off" into "Mic Off".
func TitleFromSlug(slug string) string {
	fields := strings.FieldsFunc(strings.TrimSpace(slug), func(r rune) bool {
		return r == '-' || r == '_' || r == ' '
	})
	if len(fields) == 0 {
		return slug
	}
	out := make([]string, 0, len(fields))
	for _, w := range fields {
		lower := strings.ToLower(w)
		if len(lower) > 1 {
			out = append(out, strings.ToUpper(lower[:1])+lower[1:])
		} else {
			out = append(out, strings.ToUpper(lower))
		}
	}
	return strings.Join(out, " ")
}

// NormalizeTags lowercases, trims, deduplicates tags and ensures iconID words are included.
func NormalizeTags(rawTags []string, iconID string) []string {
	seen := make(map[string]struct{}, len(rawTags)+4)
	out := make([]string, 0, len(rawTags)+4)
	add := func(v string) {
		cleaned := strings.Join(strings.Fields(strings.ToLower(v)), " ")
		if cleaned == "" || cleaned == "-" || cleaned == "_" || cleaned == "/" {
			return
		}
		if _, dup := seen[cleaned]; dup {
			return
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	for _, t := range rawTags {
		add(t)
	}
	for part := range strings.FieldsFuncSeq(strings.ToLower(iconID), func(r rune) bool {
		return r == '-' || r == '_' || r == ' '
	}) {
		add(part)
	}
	return out
}

func cloneManifest(m Manifest) Manifest {
	out := m
	if m.Tintable != nil {
		v := *m.Tintable
		out.Tintable = &v
	}
	out.Icons = make([]IconEntry, len(m.Icons))
	for i, ic := range m.Icons {
		icCopy := ic
		icCopy.Tags = slices.Clone(ic.Tags)
		if ic.Tintable != nil {
			v := *ic.Tintable
			icCopy.Tintable = &v
		}
		out.Icons[i] = icCopy
	}
	return out
}
