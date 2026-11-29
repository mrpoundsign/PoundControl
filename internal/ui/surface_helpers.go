package ui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/mrpoundsign/PoundControl/pkg/plugin"
)

type minWidthLayout struct {
	minWidth float32
}

func (l *minWidthLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	var ms fyne.Size
	for _, obj := range objects {
		if !obj.Visible() {
			continue
		}
		cs := obj.MinSize()
		ms.Width = max(ms.Width, cs.Width)
		ms.Height = max(ms.Height, cs.Height)
	}
	ms.Width = max(ms.Width, l.minWidth)
	return ms
}

func (l *minWidthLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	for _, obj := range objects {
		if !obj.Visible() {
			continue
		}
		obj.Move(fyne.NewPos(0, 0))
		obj.Resize(size)
	}
}

func newMinWidthBox(minW float32, obj fyne.CanvasObject) fyne.CanvasObject {
	return container.New(&minWidthLayout{minWidth: minW}, obj)
}

type paddedLayout struct {
	padX float32
	padY float32
}

func (l *paddedLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	var ms fyne.Size
	for _, obj := range objects {
		if !obj.Visible() {
			continue
		}
		cs := obj.MinSize()
		ms.Width = max(ms.Width, cs.Width)
		ms.Height = max(ms.Height, cs.Height)
	}
	return fyne.NewSize(ms.Width+l.padX*2, ms.Height+l.padY*2)
}

func (l *paddedLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	innerW := max(float32(0), size.Width-l.padX*2)
	innerH := max(float32(0), size.Height-l.padY*2)
	for _, obj := range objects {
		if !obj.Visible() {
			continue
		}
		obj.Move(fyne.NewPos(l.padX, l.padY))
		obj.Resize(fyne.NewSize(innerW, innerH))
	}
}

func newInsetBox(padX, padY float32, obj fyne.CanvasObject) fyne.CanvasObject {
	return container.New(&paddedLayout{padX: padX, padY: padY}, obj)
}

func newVerticalSpacer(h float32) fyne.CanvasObject {
	sp := canvas.NewRectangle(color.Transparent)
	sp.SetMinSize(fyne.NewSize(0, h))
	return sp
}

func newCardSection(title, subtitle string, body ...fyne.CanvasObject) fyne.CanvasObject {
	bg := canvas.NewRectangle(ColorCardSurface)
	bg.CornerRadius = 10
	bg.StrokeColor = ColorCardBorder
	bg.StrokeWidth = 1

	items := make([]fyne.CanvasObject, 0, len(body)+3)
	if title != "" {
		t := canvas.NewText(title, ColorChromeWhite)
		t.TextSize = 14
		t.TextStyle = fyne.TextStyle{Bold: true}
		items = append(items, t)
	}
	if subtitle != "" {
		sub := widget.NewLabel(subtitle)
		sub.Wrapping = fyne.TextWrapWord
		items = append(items, sub)
	}
	if (title != "" || subtitle != "") && len(body) > 0 {
		items = append(items, newVerticalSpacer(2))
	}
	items = append(items, body...)

	return container.NewStack(bg, newInsetBox(16, 14, container.NewVBox(items...)))
}

func newSettingsPageContainer(maxWidth float32, sections ...fyne.CanvasObject) fyne.CanvasObject {
	items := make([]fyne.CanvasObject, 0, len(sections)*2+1)
	for i, sec := range sections {
		if sec == nil {
			continue
		}
		if i > 0 {
			items = append(items, newVerticalSpacer(8))
		}
		items = append(items, sec)
	}
	items = append(items, newVerticalSpacer(16))

	col := container.NewVBox(items...)
	centered := container.New(&maxWidthCenterLayout{maxWidth: maxWidth}, newInsetBox(20, 16, col))
	return container.NewVScroll(centered)
}

type statusPillController struct {
	root   *fyne.Container
	bg     *canvas.Rectangle
	dot    *canvas.Rectangle
	lbl    *canvas.Text
	update func(text string, dotColor, bgColor, borderColor color.RGBA)
}

func newStatusPill(text string, dotColor, bgColor, borderColor color.RGBA) *statusPillController {
	bg := canvas.NewRectangle(bgColor)
	bg.CornerRadius = 11
	bg.StrokeColor = borderColor
	bg.StrokeWidth = 1

	dot := canvas.NewRectangle(dotColor)
	dot.CornerRadius = 4
	dot.SetMinSize(fyne.NewSize(8, 8))
	dotWrap := container.NewCenter(dot)
	if dotColor.A == 0 {
		dotWrap.Hide()
	}

	lbl := canvas.NewText(text, ColorChromeWhite)
	lbl.TextSize = 11
	lbl.TextStyle = fyne.TextStyle{Bold: true}

	row := container.NewHBox(dotWrap, lbl)
	root := container.NewStack(bg, newInsetBox(10, 4, row))

	ctrl := &statusPillController{
		root: root,
		bg:   bg,
		dot:  dot,
		lbl:  lbl,
	}
	ctrl.update = func(nextText string, nextDot, nextBg, nextBorder color.RGBA) {
		lbl.Text = nextText
		lbl.Refresh()
		bg.FillColor = nextBg
		bg.StrokeColor = nextBorder
		bg.Refresh()
		if nextDot.A == 0 {
			dotWrap.Hide()
		} else {
			dot.FillColor = nextDot
			dot.Refresh()
			dotWrap.Show()
		}
	}
	return ctrl
}

func newTagChip(text string, textColor, bgColor, borderColor color.RGBA) fyne.CanvasObject {
	bg := canvas.NewRectangle(bgColor)
	bg.CornerRadius = 6
	bg.StrokeColor = borderColor
	bg.StrokeWidth = 1

	lbl := canvas.NewText(text, textColor)
	lbl.TextSize = 10.5
	lbl.TextStyle = fyne.TextStyle{Bold: true}

	return container.NewStack(bg, newInsetBox(7, 2, lbl))
}

func providerKindChip(kind plugin.ProviderKind) fyne.CanvasObject {
	switch kind {
	case plugin.ProviderWasm:
		return newTagChip("WASM", ColorSkyBlue, ColorInfoTint, rgbaWithAlpha(ColorSkyBlue, 150))
	case plugin.ProviderStreamDeck:
		return newTagChip(".sdPlugin", ColorWarning, ColorWarningTint, rgbaWithAlpha(ColorWarning, 150))
	default:
		return newTagChip("Built-in", ColorSecondarySlate, ColorSubtleBg, ColorCardBorder)
	}
}

func newHeaderStatusPill(btn *widget.Button) (*fyne.Container, func(dotCol, bgCol, borderCol color.RGBA)) {
	btn.Importance = widget.LowImportance
	bg := canvas.NewRectangle(ColorSubtleBg)
	bg.CornerRadius = 8
	bg.StrokeColor = ColorCardBorder
	bg.StrokeWidth = 1

	dot := canvas.NewRectangle(ColorSecondarySlate)
	dot.CornerRadius = 4
	dot.SetMinSize(fyne.NewSize(8, 8))

	inner := container.NewHBox(newInsetBox(4, 0, container.NewCenter(dot)), btn)
	pill := container.NewStack(bg, newInsetBox(6, 0, inner))

	setStyle := func(dotCol, bgCol, borderCol color.RGBA) {
		dot.FillColor = dotCol
		dot.Refresh()
		bg.FillColor = bgCol
		bg.StrokeColor = borderCol
		bg.Refresh()
	}
	return pill, setStyle
}

func newFormLabel(text string) *widget.Label {
	lbl := widget.NewLabel(text)
	lbl.TextStyle = fyne.TextStyle{Bold: true}
	return lbl
}

func newMutedLabel(text string) *canvas.Text {
	t := canvas.NewText(text, ColorSecondarySlate)
	t.TextSize = 11.5
	return t
}

func rgbaWithAlpha(c color.RGBA, a uint8) color.RGBA {
	return color.RGBA{R: c.R, G: c.G, B: c.B, A: a}
}
