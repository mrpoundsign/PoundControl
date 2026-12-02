package tile

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecodeTownCrierSVGWithText(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="144" height="144" viewBox="0 0 144 144">
		<rect x="4" y="4" width="136" height="136" rx="22" fill="#0F172A" stroke="#38BDF8" stroke-width="4"/>
		<circle cx="72" cy="46" r="17" stroke="#38BDF8" stroke-width="5" fill="none"/>
		<text x="72" y="96" font-family="Segoe UI, Arial, sans-serif" font-size="17" font-weight="700" fill="#F8FAFC" text-anchor="middle">TTS MODE</text>
		<text x="72" y="120" font-family="Segoe UI, Arial, sans-serif" font-size="15" font-weight="700" fill="#38BDF8" text-anchor="middle">ALWAYS ON</text>
	</svg>`

	uri := "data:image/svg+xml;utf8," + url.PathEscape(svg)
	img, err := DecodeImage(uri, 144)
	if err != nil {
		t.Fatalf("DecodeImage() error = %v", err)
	}
	if b := img.Bounds(); b.Dx() != 144 || b.Dy() != 144 {
		t.Fatalf("unexpected decoded bounds: %+v", b)
	}

	// Background shape interior (dark slate #0F172A).
	bgPx := color.RGBAModel.Convert(img.At(20, 20)).(color.RGBA)
	if bgPx.A == 0 || bgPx.B < bgPx.R {
		t.Fatalf("expected non-transparent slate background pixel at (20,20), got %+v", bgPx)
	}

	// Verify bright text pixels were rasterized inside the lower text band (y around 82..100, centered x around 40..104).
	brightTextPixels := 0
	for y := 80; y <= 102; y++ {
		for x := 35; x <= 109; x++ {
			c := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
			if c.R > 180 && c.G > 180 && c.B > 180 {
				brightTextPixels++
			}
		}
	}
	if brightTextPixels < 20 {
		t.Fatalf("expected rasterized white <text> pixels in label region, found only %d", brightTextPixels)
	}
}

func TestDecodeBase64AndBundleStemLookup(t *testing.T) {
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 72 72"><rect x="4" y="4" width="64" height="64" fill="#22C55E"/></svg>`)
	b64URI := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(svgBytes)
	img, err := DecodeImage(b64URI, 72)
	if err != nil {
		t.Fatalf("DecodeImage(base64 svg) error = %v", err)
	}
	c := color.RGBAModel.Convert(img.At(36, 36)).(color.RGBA)
	if c.G < 180 || c.A == 0 {
		t.Fatalf("expected emerald fill at center of base64 svg, got %+v", c)
	}

	// Base64 PNG decoding.
	srcImg := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			srcImg.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, srcImg); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}
	pngURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBuf.Bytes())
	decodedPNG, err := DecodeImage(pngURI, 72)
	if err != nil {
		t.Fatalf("DecodeImage(base64 png) error = %v", err)
	}
	if decodedPNG.Bounds().Dx() != 8 || decodedPNG.Bounds().Dy() != 8 {
		t.Fatalf("unexpected decoded PNG bounds: %+v", decodedPNG.Bounds())
	}

	// Stream Deck stem resolution preferring @2x.png over base extension.
	dir := t.TempDir()
	imgsDir := filepath.Join(dir, "imgs")
	if err := os.MkdirAll(imgsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	hiImg := image.NewRGBA(image.Rect(0, 0, 16, 16))
	var hiBuf bytes.Buffer
	_ = png.Encode(&hiBuf, hiImg)
	if err := os.WriteFile(filepath.Join(imgsDir, "mode@2x.png"), hiBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile(mode@2x.png) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(imgsDir, "mode.png"), pngBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile(mode.png) error = %v", err)
	}

	stemImg, err := DecodeImage(filepath.Join(imgsDir, "mode"), 144)
	if err != nil {
		t.Fatalf("DecodeImage(stem) error = %v", err)
	}
	if stemImg.Bounds().Dx() != 16 {
		t.Fatalf("expected @2x.png (width 16) preferred for stem lookup, got width %d", stemImg.Bounds().Dx())
	}

	resolvedPath, mimeType, ok := ResolveImageFile(filepath.Join(imgsDir, "mode"))
	if !ok || mimeType != "image/png" || filepath.Base(resolvedPath) != "mode@2x.png" {
		t.Fatalf("ResolveImageFile() = (%q, %q, %v), want mode@2x.png / image/png / true", resolvedPath, mimeType, ok)
	}
}

func TestCacheHitAndBoundedEviction(t *testing.T) {
	cache := NewCache(2)
	uri1 := "data:image/svg+xml;utf8," + url.PathEscape(`<svg viewBox="0 0 24 24"><rect width="24" height="24" fill="#111111"/></svg>`)
	uri2 := "data:image/svg+xml;utf8," + url.PathEscape(`<svg viewBox="0 0 24 24"><rect width="24" height="24" fill="#222222"/></svg>`)
	uri3 := "data:image/svg+xml;utf8," + url.PathEscape(`<svg viewBox="0 0 24 24"><rect width="24" height="24" fill="#333333"/></svg>`)

	im1a, err := cache.GetOrDecode(uri1, 64)
	if err != nil {
		t.Fatalf("GetOrDecode(uri1) error = %v", err)
	}
	im1b, err := cache.GetOrDecode(uri1, 64)
	if err != nil {
		t.Fatalf("GetOrDecode(uri1 cached) error = %v", err)
	}
	if im1a != im1b {
		t.Fatal("expected exact cached image instance on second GetOrDecode call")
	}

	_, _ = cache.GetOrDecode(uri2, 64)
	_, _ = cache.GetOrDecode(uri3, 64)
	if len(cache.order) != 2 || len(cache.items) != 2 {
		t.Fatalf("expected cache bounded to 2 entries, got order=%d items=%d", len(cache.order), len(cache.items))
	}
}

func TestImportImageAssetAndCropSquare(t *testing.T) {
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	assetsDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}

	// Rectangular PNG (20x10) -> ImportImageAsset copies by content hash & dedupes; CropSquare yields 10x10.
	rectImg := image.NewRGBA(image.Rect(0, 0, 20, 10))
	for y := range 10 {
		for x := range 20 {
			rectImg.SetRGBA(x, y, color.RGBA{R: 56, G: 189, B: 248, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, rectImg); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}
	srcPNG := filepath.Join(srcDir, "wide.png")
	if err := os.WriteFile(srcPNG, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile(srcPNG) error = %v", err)
	}

	imported1, err := ImportImageAsset(assetsDir, srcPNG)
	if err != nil {
		t.Fatalf("ImportImageAsset() error = %v", err)
	}
	if filepath.Dir(imported1) != assetsDir {
		t.Fatalf("expected imported path inside %q, got %q", assetsDir, imported1)
	}
	// Identical file imported under a different name reuses the same SHA-256 asset file.
	srcPNG2 := filepath.Join(srcDir, "wide-copy.png")
	if err := os.WriteFile(srcPNG2, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile(srcPNG2) error = %v", err)
	}
	imported2, err := ImportImageAsset(assetsDir, srcPNG2)
	if err != nil {
		t.Fatalf("ImportImageAsset(dup) error = %v", err)
	}
	if imported1 != imported2 {
		t.Fatalf("expected identical content hash reuse: %q != %q", imported1, imported2)
	}

	// Empty assetsDir validates & returns source path directly (memory-store test isolation).
	direct, err := ImportImageAsset("", srcPNG)
	if err != nil || direct != srcPNG {
		t.Fatalf("ImportImageAsset(\"\") = (%q, %v), want (%q, nil)", direct, err, srcPNG)
	}

	// Reject unsupported extension and corrupt image payload.
	badExt := filepath.Join(srcDir, "notes.txt")
	_ = os.WriteFile(badExt, []byte("hello"), 0o600)
	if _, err := ImportImageAsset(assetsDir, badExt); err == nil {
		t.Fatal("expected error for unsupported .txt image format")
	}
	badPNG := filepath.Join(srcDir, "corrupt.png")
	_ = os.WriteFile(badPNG, []byte("not a png"), 0o600)
	if _, err := ImportImageAsset(assetsDir, badPNG); err == nil {
		t.Fatal("expected error for corrupt .png payload")
	}

	// CropSquare center-crops rectangular image to 10x10.
	cropped := CropSquare(rectImg)
	if b := cropped.Bounds(); b.Dx() != 10 || b.Dy() != 10 {
		t.Fatalf("CropSquare(20x10) bounds = %+v, want 10x10", b)
	}
}

func TestRenderSVGRoundedRectCopiesRxToRy(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="144" height="144" viewBox="0 0 144 144"><rect x="4" y="4" width="136" height="136" rx="22" fill="#0F172A" stroke="#22C55E" stroke-width="4"/></svg>`
	uri := "data:image/svg+xml;utf8," + url.PathEscape(svg)
	img, err := DecodeImage(uri, 144)
	if err != nil {
		t.Fatalf("DecodeImage() error = %v", err)
	}

	// Pixel inside the top-left 22px corner radius cutaway must remain transparent.
	_, _, _, cornerAlpha := img.At(5, 5).RGBA()
	if cornerAlpha != 0 {
		t.Fatalf("expected transparent curved corner at (5,5), got alpha=%d", cornerAlpha)
	}

	// Center pixel must be opaque #0F172A.
	r, g, b, a := img.At(72, 72).RGBA()
	if a == 0 || uint8(r>>8) != 0x0F || uint8(g>>8) != 0x17 || uint8(b>>8) != 0x2A {
		t.Fatalf("expected opaque #0F172A at center (72,72), got rgba=(%d,%d,%d,%d)", r>>8, g>>8, b>>8, a>>8)
	}
}

func TestBuiltInIconSVGsDecodeCleanly(t *testing.T) {
	icons := []struct {
		name string
		uri  string
	}{
		{"IconScene", IconScene},
		{"IconWebcam", IconWebcam},
		{"IconMic", IconMic},
		{"IconMicOff", IconMicOff},
		{"IconVolume", IconVolume},
		{"IconBroadcast", IconBroadcast},
		{"IconRecord", IconRecord},
		{"IconReplay", IconReplay},
		{"IconStudioMode", IconStudioMode},
		{"IconCustomOBS", IconCustomOBS},
		{"IconPlayApp", IconPlayApp},
		{"IconExternalLink", IconExternalLink},
		{"IconWebhook", IconWebhook},
		{"IconWebSocket", IconWebSocket},
		{"IconKeyboard", IconKeyboard},
		{"IconTypeText", IconTypeText},
		{"IconMediaPlay", IconMediaPlay},
		{"IconPageNext", IconPageNext},
		{"IconPagePrev", IconPagePrev},
		{"IconPageGrid", IconPageGrid},
		{"IconProfile", IconProfile},
		{"IconFolder", IconFolder},
		{"IconFolderBack", IconFolderBack},
		{"IconMultiAction", IconMultiAction},
		{"IconClock", IconClock},
		{"IconCounter", IconCounter},
		{"IconSoundwave", IconSoundwave},
		{"IconStopCircle", IconStopCircle},
		{"IconClip", IconClip},
	}

	for _, tc := range icons {
		img, err := DecodeImage(tc.uri, 64)
		if err != nil {
			t.Fatalf("DecodeImage(%s) error = %v", tc.name, err)
		}
		b := img.Bounds()
		if b.Dx() != 64 || b.Dy() != 64 {
			t.Fatalf("%s bounds = %+v, want 64x64", tc.name, b)
		}
		nonTransparent := 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if _, _, _, a := img.At(x, y).RGBA(); a > 0 {
					nonTransparent++
				}
			}
		}
		if nonTransparent < 20 {
			t.Fatalf("%s rendered only %d non-transparent pixels", tc.name, nonTransparent)
		}
	}
}

func TestTintSVGAndImportImageBytes(t *testing.T) {
	strokeSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M4 12h16"/></svg>`)
	tintedStroke := TintSVG(strokeSVG, "#38bdf8")
	if !strings.Contains(string(tintedStroke), `stroke="#38BDF8"`) || !strings.Contains(string(tintedStroke), `fill="none"`) {
		t.Fatalf("expected stroke=#38BDF8 with fill=none preserved, got %s", tintedStroke)
	}

	fillSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="CURRENTCOLOR"><rect x="4" y="4" width="16" height="16"/></svg>`)
	tintedFill := TintSVG(fillSVG, "0f0")
	if !strings.Contains(string(tintedFill), `fill="#00FF00"`) {
		t.Fatalf("expected 3-digit hex expansion to #00FF00, got %s", tintedFill)
	}

	noAttrSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="4" y="4" width="16" height="16"/></svg>`)
	injected := TintSVG(noAttrSVG, "#EF4444")
	if !strings.Contains(string(injected), `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="#EF4444">`) {
		t.Fatalf("expected root fill injection on attr-less svg, got %s", injected)
	}

	// Untinted currentColor renders visibly in white (#FFFFFF) via DecodeImage.
	uri := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(fillSVG)
	img, err := DecodeImage(uri, 48)
	if err != nil {
		t.Fatalf("DecodeImage(currentColor) error = %v", err)
	}
	r, g, b, a := img.At(24, 24).RGBA()
	if a == 0 || uint8(r>>8) < 240 || uint8(g>>8) < 240 || uint8(b>>8) < 240 {
		t.Fatalf("expected white fallback pixel for untinted currentColor SVG, got rgba=(%d,%d,%d,%d)", r>>8, g>>8, b>>8, a>>8)
	}

	// ImportImageBytes deduplicates on disk and returns data URI when assetsDir is empty.
	assetsDir := filepath.Join(t.TempDir(), "assets")
	p1, err := ImportImageBytes(assetsDir, ".svg", tintedFill)
	if err != nil {
		t.Fatalf("ImportImageBytes(disk) error = %v", err)
	}
	p2, err := ImportImageBytes(assetsDir, "svg", tintedFill)
	if err != nil {
		t.Fatalf("ImportImageBytes(disk dup) error = %v", err)
	}
	if p1 != p2 {
		t.Fatalf("expected deduplicated asset path %q == %q", p1, p2)
	}
	dataURI, err := ImportImageBytes("", ".svg", tintedFill)
	if err != nil {
		t.Fatalf("ImportImageBytes(memory) error = %v", err)
	}
	if !strings.HasPrefix(dataURI, "data:image/svg+xml;base64,") {
		t.Fatalf("expected data:image/svg+xml;base64 URI, got %q", dataURI)
	}
}

func TestDecodeCuratedPackSVGPatterns(t *testing.T) {
	cases := []struct {
		name string
		svg  string
	}{
		{
			name: "lucide stroke currentColor",
			svg:  `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12h20"/></svg>`,
		},
		{
			name: "tabler leading comment",
			svg:  "<!--\ntags: [mic, mute]\ncategory: Media\n-->\n<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"24\" height=\"24\" viewBox=\"0 0 24 24\" fill=\"none\" stroke=\"currentColor\" stroke-width=\"2\"><path d=\"M3 3l18 18\"/></svg>",
		},
		{
			name: "phosphor duotone opacity",
			svg:  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 256 256" fill="currentColor"><rect x="32" y="32" width="192" height="192" opacity="0.2"/><path d="M40 128h176v16H40z"/></svg>`,
		},
		{
			name: "simple icons fill currentColor",
			svg:  `<svg role="img" viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg" fill="currentColor"><title>Test</title><rect x="2" y="2" width="20" height="20"/></svg>`,
		},
		{
			name: "material symbols negative viewBox",
			svg:  `<svg xmlns="http://www.w3.org/2000/svg" width="48" height="48" viewBox="0 -960 960 960" fill="currentColor"><path d="M160-640h640v320H160z"/></svg>`,
		},
		{
			name: "game-icons 512x512",
			svg:  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512"><path fill="currentColor" d="M64 64h384v384H64z"/></svg>`,
		},
		{
			name: "fluent emoji multi-color",
			svg:  `<svg width="32" height="32" viewBox="0 0 32 32" fill="none" xmlns="http://www.w3.org/2000/svg"><circle cx="16" cy="16" r="12" fill="#FFB02E"/><circle cx="16" cy="16" r="6" fill="#FFFFFF"/></svg>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uri := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(tc.svg))
			img, err := DecodeImage(uri, 64)
			if err != nil {
				t.Fatalf("DecodeImage(%s) error = %v", tc.name, err)
			}
			b := img.Bounds()
			nonZero := 0
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					_, _, _, a := img.At(x, y).RGBA()
					if a > 0 {
						nonZero++
					}
				}
			}
			if nonZero == 0 {
				t.Fatalf("expected non-transparent pixels for %s", tc.name)
			}
		})
	}
}
