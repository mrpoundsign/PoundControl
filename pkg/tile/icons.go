package tile

import (
	"encoding/base64"
	"strings"
)

// svgIconDataURI encodes a 24x24 vector icon body into a base64 SVG data URI
// compatible with both oksvg desktop rasterization and Web Touch Deck <img> tags.
func svgIconDataURI(body string) string {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64" viewBox="0 0 24 24">` + strings.TrimSpace(body) + `</svg>`
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
}

func strokePath(d, col string) string {
	return `<path d="` + d + `" fill="none" stroke="` + col + `" stroke-width="2.35" stroke-linecap="round" stroke-linejoin="round"/>`
}

func fillPath(d, col string) string {
	return `<path d="` + d + `" fill="` + col + `"/>`
}

func strokeRect(x, y, w, h, r, col string) string {
	return `<rect x="` + x + `" y="` + y + `" width="` + w + `" height="` + h + `" rx="` + r + `" ry="` + r + `" fill="none" stroke="` + col + `" stroke-width="2.35" stroke-linecap="round" stroke-linejoin="round"/>`
}

func strokeCircle(cx, cy, r, col string) string {
	return `<circle cx="` + cx + `" cy="` + cy + `" r="` + r + `" fill="none" stroke="` + col + `" stroke-width="2.35"/>`
}

func fillCircle(cx, cy, r, col string) string {
	return `<circle cx="` + cx + `" cy="` + cy + `" r="` + r + `" fill="` + col + `"/>`
}

const (
	iconInkLight   = "#FFFFFF"
	iconInkSky     = "#7DD3FC"
	iconInkGreen   = "#4ADE80"
	iconInkRed     = "#FB7185"
	iconInkRedFill = "#EF4444"
	iconInkAmber   = "#FCD34D"
	iconInkPurp    = "#D8B4FE"
	iconInkTeal    = "#5EEAD4"
)

// Built-in action SVG icon data URIs shared by native Go providers, Action Catalog, and Web Deck.
var (
	// OBS Studio icons
	IconScene = svgIconDataURI(
		strokeRect("2", "4", "20", "13", "2.5", iconInkSky) +
			strokePath("M8 21h8M12 17v4", iconInkLight),
	)
	IconWebcam = svgIconDataURI(
		strokeRect("2", "6", "14", "12", "2.5", iconInkSky) +
			strokePath("M22 8l-6 4 6 4V8z", iconInkLight),
	)
	IconMic = svgIconDataURI(
		strokeRect("9", "2", "6", "11", "3", iconInkLight) +
			strokePath("M5 10a7 7 0 0 0 14 0M12 17v5M8 22h8", iconInkGreen),
	)
	IconMicOff = svgIconDataURI(
		strokeRect("9", "2", "6", "11", "3", iconInkLight) +
			strokePath("M5 10a7 7 0 0 0 10.7 5.9M12 17v5M8 22h8M3 3l18 18", iconInkRed),
	)
	IconVolume = svgIconDataURI(
		strokePath("M11 5L6 9H2v6h4l5 4V5z", iconInkLight) +
			strokePath("M15.5 8.5a5 5 0 0 1 0 7M18.5 6a8.5 8.5 0 0 1 0 12", iconInkSky),
	)
	IconBroadcast = svgIconDataURI(
		fillCircle("12", "12", "2.5", iconInkRedFill) +
			strokePath("M7.8 16.2a6 6 0 0 1 0-8.4M16.2 7.8a6 6 0 0 1 0 8.4", iconInkRed) +
			strokePath("M4.9 19.1a10 10 0 0 1 0-14.2M19.1 4.9a10 10 0 0 1 0 14.2", iconInkLight),
	)
	IconRecord = svgIconDataURI(
		strokeCircle("12", "12", "9", iconInkLight) +
			fillCircle("12", "12", "4.5", iconInkRedFill),
	)
	IconReplay = svgIconDataURI(
		strokePath("M3 12a9 9 0 1 0 3-6.7L3 8", iconInkAmber) +
			strokePath("M3 3v5h5", iconInkAmber) +
			strokePath("M12 7v5l3.5 2", iconInkLight),
	)
	IconStudioMode = svgIconDataURI(
		strokeRect("2", "4", "9", "16", "2", iconInkLight) +
			strokeRect("13", "4", "9", "16", "2", iconInkSky),
	)
	IconCustomOBS = svgIconDataURI(
		strokePath("M12 2l2.5 5 5.5.8-4 3.9.9 5.5-4.9-2.6-4.9 2.6.9-5.5-4-3.9 5.5-.8L12 2z", iconInkPurp),
	)

	// App & System Control icons
	IconPlayApp = svgIconDataURI(
		strokeRect("3", "4", "18", "16", "2.5", iconInkLight) +
			strokePath("M3 9h18M10 13l4 2.5-4 2.5v-5z", iconInkSky),
	)
	IconExternalLink = svgIconDataURI(
		strokePath("M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6", iconInkLight) +
			strokePath("M15 3h6v6M10 14L21 3", iconInkSky),
	)
	IconWebhook = svgIconDataURI(
		strokeCircle("12", "12", "9", iconInkGreen) +
			strokePath("M3.5 9h17M3.5 15h17M12 3a13 13 0 0 1 0 18M12 3a13 13 0 0 0 0 18", iconInkLight),
	)
	IconWebSocket = svgIconDataURI(
		strokePath("M13 2L4 14h7l-1 8 10-12h-7l0-8z", iconInkPurp),
	)
	IconKeyboard = svgIconDataURI(
		strokeRect("2", "6", "20", "12", "2.5", iconInkAmber) +
			strokePath("M6 10h2M10 10h2M14 10h2M18 10h0M7 14h10", iconInkLight),
	)
	IconTypeText = svgIconDataURI(
		strokePath("M4 7V4h16v3M12 4v16M9 20h6", iconInkAmber),
	)
	IconMediaPlay = svgIconDataURI(
		fillPath("M6 5l9 7-9 7V5z", iconInkTeal) +
			strokePath("M17 6v12M20 6v12", iconInkLight),
	)

	// Core Navigation & Macro icons
	IconPageNext = svgIconDataURI(
		strokeRect("3", "4", "18", "16", "2.5", iconInkLight) +
			strokePath("M10 8l4 4-4 4", iconInkSky),
	)
	IconPagePrev = svgIconDataURI(
		strokeRect("3", "4", "18", "16", "2.5", iconInkLight) +
			strokePath("M14 8l-4 4 4 4", iconInkSky),
	)
	IconPageGrid = svgIconDataURI(
		strokeRect("3", "3", "7.5", "7.5", "1.5", iconInkSky) +
			strokeRect("13.5", "3", "7.5", "7.5", "1.5", iconInkLight) +
			strokeRect("3", "13.5", "7.5", "7.5", "1.5", iconInkLight) +
			strokeRect("13.5", "13.5", "7.5", "7.5", "1.5", iconInkSky),
	)
	IconProfile = svgIconDataURI(
		strokeCircle("12", "8", "4", iconInkPurp) +
			strokePath("M4 20a8 8 0 0 1 16 0", iconInkLight),
	)
	IconFolder = svgIconDataURI(
		strokePath("M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z", iconInkPurp),
	)
	IconFolderBack = svgIconDataURI(
		strokePath("M9 14l-4-4 4-4", iconInkSky) +
			strokePath("M5 10h9a5 5 0 0 1 0 10h-2", iconInkLight),
	)
	IconMultiAction = svgIconDataURI(
		strokePath("M4 6h16M4 12h12M4 18h8", iconInkLight) +
			strokePath("M17 13l4 3-4 3v-6z", iconInkGreen),
	)
	IconClock = svgIconDataURI(
		strokeCircle("12", "12", "9", iconInkAmber) +
			strokePath("M12 7v5l3 2", iconInkLight),
	)
	IconCounter = svgIconDataURI(
		strokeRect("3", "4", "18", "16", "3", iconInkLight) +
			strokePath("M12 8v8M8 12h8", iconInkSky),
	)

	// Soundboard & Creator icons
	IconSoundwave = svgIconDataURI(
		strokePath("M4 10v4M8 7v10M12 4v16M16 7v10M20 10v4", iconInkAmber),
	)
	IconStopCircle = svgIconDataURI(
		strokeCircle("12", "12", "9", iconInkLight) +
			`<rect x="8.5" y="8.5" width="7" height="7" rx="1.2" ry="1.2" fill="` + iconInkRed + `"/>`,
	)
	IconClip = svgIconDataURI(
		strokeCircle("6", "6", "3", iconInkPurp) +
			strokeCircle("6", "18", "3", iconInkPurp) +
			strokePath("M8.6 8.6L19 19M8.6 15.4L19 5", iconInkLight),
	)
)
