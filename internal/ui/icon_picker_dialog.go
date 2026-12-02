package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/mrpoundsign/PoundControl/pkg/deck"
	"github.com/mrpoundsign/PoundControl/pkg/iconpack"
	"github.com/mrpoundsign/PoundControl/pkg/tile"
)

const (
	iconPickerPageSize   = 48
	maxPickerThumbCache  = 400
	iconPickerRenderSize = 56
)

const (
	tintModeWhite    = "White (#FFFFFF)"
	tintModeOriginal = "Original / Brand Color"
	tintModeCustom   = "Custom Tint"
)

type iconPickerOptions struct {
	win         fyne.Window
	mgr         *iconpack.Manager
	catalog     *iconpack.CatalogClient
	palette     []deck.ColorSwatch
	onAddSwatch func(name, hex string) error
	assetsDir   func() string
	onStatus    func(string)
	onSelect    func(assetPath string)
}

type iconPickerView struct {
	opts iconPickerOptions

	ctx    context.Context
	cancel context.CancelFunc
	closed atomic.Bool
	gen    atomic.Uint64
	sem    chan struct{}

	thumbMu    sync.Mutex
	thumbs     map[string]image.Image
	thumbOrder []string

	root           fyne.CanvasObject
	topBox         *fyne.Container
	searchEntry    *widget.Entry
	packSelect     *widget.Select
	categorySelect *widget.Select
	tintSelect     *widget.Select
	tintColorCtrl  *colorFieldControl
	gridBox        *fyne.Container
	gridScroll     *container.Scroll
	emptyBox       *fyne.Container
	prevBtn        *widget.Button
	nextBtn        *widget.Button
	pageLbl        *widget.Label
	detailNameLbl  *widget.Label
	detailMetaLbl  *widget.Label
	attribLbl      *widget.Label
	useBtn         *widget.Button

	packIDByLabel []string
	packLabels    []string
	suppressSync  bool

	results     []iconpack.IconRef
	page        int
	selectedIdx int
	tiles       []*iconPickerTile
	onDismiss   func()
	unsubMgr    func()
}

func showIconPickerDialog(opts iconPickerOptions) {
	_, _ = showIconPickerDialogWithView(opts)
}

func showIconPickerDialogWithView(opts iconPickerOptions) (*dialog.CustomDialog, *iconPickerView) {
	if opts.win == nil || opts.mgr == nil {
		return nil, nil
	}
	pv := newIconPickerView(opts)
	dlg := dialog.NewCustomWithoutButtons("Pick Button Icon", pv.root, opts.win)
	pv.onDismiss = dlg.Hide
	dlg.SetOnClosed(pv.cleanup)
	dlg.Resize(fyne.NewSize(860, 640))
	dlg.Show()
	return dlg, pv
}

func newIconPickerView(opts iconPickerOptions) *iconPickerView {
	ctx, cancel := context.WithCancel(context.Background())
	pv := &iconPickerView{
		opts:        opts,
		ctx:         ctx,
		cancel:      cancel,
		sem:         make(chan struct{}, 4),
		thumbs:      make(map[string]image.Image),
		selectedIdx: -1,
	}

	pv.searchEntry = widget.NewEntry()
	pv.searchEntry.SetPlaceHolder("Search icons by name or tag (e.g. mic, mute, stream, discord)...")
	pv.searchEntry.OnChanged = func(_ string) {
		pv.page = 0
		pv.selectedIdx = -1
		pv.refreshResults()
	}
	clearSearchBtn := widget.NewButtonWithIcon("", theme.ContentClearIcon(), func() {
		pv.searchEntry.SetText("")
	})

	pv.packSelect = widget.NewSelect(nil, func(_ string) {
		if pv.suppressSync {
			return
		}
		pv.page = 0
		pv.selectedIdx = -1
		pv.syncCategoryOptions()
		pv.refreshResults()
	})
	pv.categorySelect = widget.NewSelect(nil, func(_ string) {
		if pv.suppressSync {
			return
		}
		pv.page = 0
		pv.selectedIdx = -1
		pv.refreshResults()
	})

	manageBtn := widget.NewButtonWithIcon("Get / Manage Packs...", theme.DownloadIcon(), func() {
		showIconPacksDialog(opts.win, opts.mgr, opts.catalog, opts.onStatus)
	})
	manageBtn.Importance = widget.HighImportance

	pv.tintColorCtrl = newColorFieldControl(
		opts.win,
		"Icon Tint Color",
		"#38BDF8",
		opts.palette,
		opts.onAddSwatch,
		opts.onStatus,
	)
	pv.tintColorCtrl.onChanged = func(_ string) {
		if pv.tintSelect != nil && pv.tintSelect.Selected == tintModeCustom {
			pv.renderCurrentPage()
		}
	}
	pv.tintColorCtrl.Object().Hide()

	pv.tintSelect = widget.NewSelect([]string{tintModeWhite, tintModeOriginal, tintModeCustom}, func(sel string) {
		if sel == tintModeCustom {
			pv.tintColorCtrl.Object().Show()
		} else {
			pv.tintColorCtrl.Object().Hide()
		}
		if pv.topBox != nil {
			pv.topBox.Refresh()
		}
		if pv.root != nil {
			pv.root.Refresh()
		}
		if pv.suppressSync {
			return
		}
		pv.renderCurrentPage()
	})
	pv.suppressSync = true
	pv.tintSelect.SetSelected(tintModeWhite)
	pv.suppressSync = false

	pv.gridBox = container.NewGridWrap(fyne.NewSize(96, 86))
	pv.gridScroll = container.NewVScroll(pv.gridBox)

	emptyTitle := widget.NewLabelWithStyle("No Icon Packs Installed Yet", fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
	emptyHint := widget.NewLabel("Install curated CC0/MIT/ISC/CC-BY icon packs from the online catalog or import your own .pciconpack / folder.")
	emptyHint.Wrapping = fyne.TextWrapWord
	emptyHint.Alignment = fyne.TextAlignCenter
	browseCuratedBtn := widget.NewButtonWithIcon("Browse Curated Icon Packs", theme.DownloadIcon(), func() {
		showIconPacksDialog(opts.win, opts.mgr, opts.catalog, opts.onStatus)
	})
	browseCuratedBtn.Importance = widget.HighImportance
	importLocalBtn := widget.NewButtonWithIcon("Import Local Pack...", theme.FolderOpenIcon(), func() {
		openImportIconPackArchiveDialog(opts.win, opts.mgr, opts.onStatus)
	})
	pv.emptyBox = container.NewCenter(
		container.NewVBox(
			emptyTitle,
			emptyHint,
			container.NewCenter(container.NewHBox(browseCuratedBtn, importLocalBtn)),
		),
	)
	pv.emptyBox.Hide()

	centerArea := container.NewStack(pv.gridScroll, pv.emptyBox)

	pv.prevBtn = widget.NewButton("Prev", func() {
		if pv.page > 0 {
			pv.page--
			pv.selectedIdx = -1
			pv.renderCurrentPage()
		}
	})
	pv.nextBtn = widget.NewButton("Next", func() {
		totalPages := pv.totalPages()
		if pv.page+1 < totalPages {
			pv.page++
			pv.selectedIdx = -1
			pv.renderCurrentPage()
		}
	})
	pv.pageLbl = widget.NewLabel("0 icons")
	pagerRow := container.NewHBox(pv.prevBtn, pv.nextBtn, pv.pageLbl, layout.NewSpacer())

	pv.detailNameLbl = widget.NewLabel("Select an icon")
	pv.detailNameLbl.TextStyle = fyne.TextStyle{Bold: true}
	pv.detailMetaLbl = widget.NewLabel("")
	pv.detailMetaLbl.Wrapping = fyne.TextWrapWord
	pv.attribLbl = widget.NewLabel("")
	pv.attribLbl.Wrapping = fyne.TextWrapWord

	cancelBtn := widget.NewButton("Cancel", func() {
		if pv.onDismiss != nil {
			pv.onDismiss()
		}
	})
	pv.useBtn = widget.NewButtonWithIcon("Use Icon", theme.ConfirmIcon(), func() {
		pv.applySelection()
	})
	pv.useBtn.Importance = widget.HighImportance
	pv.useBtn.Disable()

	searchRow := container.NewBorder(nil, nil, nil, container.NewHBox(clearSearchBtn, manageBtn), pv.searchEntry)
	filterRow := container.NewGridWithColumns(3,
		pv.packSelect,
		pv.categorySelect,
		pv.tintSelect,
	)
	pv.topBox = container.NewVBox(
		searchRow,
		filterRow,
		pv.tintColorCtrl.Object(),
		widget.NewSeparator(),
	)

	footer := container.NewVBox(
		pagerRow,
		widget.NewSeparator(),
		container.NewBorder(
			nil,
			nil,
			nil,
			container.NewVBox(layout.NewSpacer(), container.NewHBox(cancelBtn, pv.useBtn)),
			container.NewVBox(pv.detailNameLbl, pv.detailMetaLbl, pv.attribLbl),
		),
	)

	pv.root = container.NewBorder(pv.topBox, footer, nil, nil, centerArea)

	pv.unsubMgr = opts.mgr.Subscribe(func() {
		dispatchUI(func() {
			if pv.closed.Load() {
				return
			}
			pv.syncPackOptions()
			pv.refreshResults()
		})
	})

	pv.syncPackOptions()
	pv.refreshResults()
	return pv
}

func (pv *iconPickerView) cleanup() {
	if !pv.closed.CompareAndSwap(false, true) {
		return
	}
	if pv.unsubMgr != nil {
		pv.unsubMgr()
		pv.unsubMgr = nil
	}
	if pv.cancel != nil {
		pv.cancel()
	}
}

func (pv *iconPickerView) selectedPackID() string {
	idx := pv.packSelect.SelectedIndex()
	if idx <= 0 || idx >= len(pv.packIDByLabel) {
		return ""
	}
	return pv.packIDByLabel[idx]
}

func (pv *iconPickerView) selectedCategory() string {
	sel := pv.categorySelect.Selected
	if sel == "" || sel == "All Categories" {
		return ""
	}
	return sel
}

func (pv *iconPickerView) syncPackOptions() {
	packs := pv.opts.mgr.ListPacks()
	prevPackID := pv.selectedPackID()

	pv.packLabels = make([]string, 0, len(packs)+1)
	pv.packIDByLabel = make([]string, 0, len(packs)+1)
	pv.packLabels = append(pv.packLabels, "All Packs")
	pv.packIDByLabel = append(pv.packIDByLabel, "")

	restoreIdx := 0
	for _, pk := range packs {
		lbl := fmt.Sprintf("%s (%d)", pk.Manifest.Name, len(pk.Manifest.Icons))
		if pk.Manifest.ID == prevPackID {
			restoreIdx = len(pv.packLabels)
		}
		pv.packLabels = append(pv.packLabels, lbl)
		pv.packIDByLabel = append(pv.packIDByLabel, pk.Manifest.ID)
	}

	pv.suppressSync = true
	pv.packSelect.Options = pv.packLabels
	pv.packSelect.SetSelectedIndex(restoreIdx)
	pv.suppressSync = false

	pv.syncCategoryOptions()
}

func (pv *iconPickerView) syncCategoryOptions() {
	cats := pv.opts.mgr.Categories(pv.selectedPackID())
	prevCat := pv.categorySelect.Selected

	options := make([]string, 0, len(cats)+1)
	options = append(options, "All Categories")
	options = append(options, cats...)

	pv.suppressSync = true
	pv.categorySelect.Options = options
	if prevCat != "" && prevCat != "All Categories" {
		if slices.Contains(cats, prevCat) {
			pv.categorySelect.SetSelected(prevCat)
		} else {
			pv.categorySelect.SetSelectedIndex(0)
		}
	} else {
		pv.categorySelect.SetSelectedIndex(0)
	}
	pv.suppressSync = false
}

func (pv *iconPickerView) effectiveTintForRef(ref iconpack.IconRef) string {
	if !ref.Entry.IsTintable(ref.PackTint) {
		return ""
	}
	switch pv.tintSelect.Selected {
	case tintModeOriginal:
		if hex, ok := deck.NormalizeHexColor(ref.Entry.DefaultColor); ok {
			return hex
		}
		return ""
	case tintModeCustom:
		if hex, ok := deck.NormalizeHexColor(pv.tintColorCtrl.Value()); ok {
			return hex
		}
		return "#FFFFFF"
	default:
		return "#FFFFFF"
	}
}

func (pv *iconPickerView) refreshResults() {
	packs := pv.opts.mgr.ListPacks()
	if len(packs) == 0 {
		pv.results = nil
		pv.gridScroll.Hide()
		pv.emptyBox.Show()
		pv.pageLbl.SetText("No icon packs installed")
		pv.prevBtn.Disable()
		pv.nextBtn.Disable()
		pv.updateSelectionDetails()
		return
	}
	pv.emptyBox.Hide()
	pv.gridScroll.Show()

	pv.results = pv.opts.mgr.Search(iconpack.SearchOptions{
		Query:    pv.searchEntry.Text,
		PackID:   pv.selectedPackID(),
		Category: pv.selectedCategory(),
	})
	pv.renderCurrentPage()
}

func (pv *iconPickerView) totalPages() int {
	if len(pv.results) == 0 {
		return 1
	}
	return (len(pv.results) + iconPickerPageSize - 1) / iconPickerPageSize
}

func (pv *iconPickerView) renderCurrentPage() {
	renderGen := pv.gen.Add(1)
	total := len(pv.results)
	totalPages := pv.totalPages()
	if pv.page >= totalPages {
		pv.page = max(0, totalPages-1)
	}

	start := pv.page * iconPickerPageSize
	end := min(total, start+iconPickerPageSize)

	pv.gridBox.Objects = nil
	pv.tiles = nil
	for i := start; i < end; i++ {
		idx := i
		ref := pv.results[idx]
		tileWidget := newIconPickerTile(ref.Entry.Name, idx == pv.selectedIdx, func() {
			pv.selectedIdx = idx
			for j, t := range pv.tiles {
				t.SetSelected(start+j == idx)
			}
			pv.updateSelectionDetails()
		})
		pv.tiles = append(pv.tiles, tileWidget)
		pv.gridBox.Add(tileWidget)
		pv.loadTileThumbnailAsync(tileWidget, ref, renderGen)
	}
	pv.gridBox.Refresh()
	pv.gridScroll.ScrollToTop()

	if total == 0 {
		pv.pageLbl.SetText("0 matching icons")
	} else {
		pv.pageLbl.SetText(fmt.Sprintf("Showing %d-%d of %d icons (Page %d/%d)", start+1, end, total, pv.page+1, totalPages))
	}
	if pv.page > 0 {
		pv.prevBtn.Enable()
	} else {
		pv.prevBtn.Disable()
	}
	if pv.page+1 < totalPages {
		pv.nextBtn.Enable()
	} else {
		pv.nextBtn.Disable()
	}
	pv.updateSelectionDetails()
}

func (pv *iconPickerView) loadTileThumbnailAsync(target *iconPickerTile, ref iconpack.IconRef, renderGen uint64) {
	tintHex := pv.effectiveTintForRef(ref)
	cacheKey := ref.PackID + ":" + ref.Entry.ID + ":" + tintHex

	pv.thumbMu.Lock()
	cached, ok := pv.thumbs[cacheKey]
	pv.thumbMu.Unlock()
	if ok && cached != nil {
		target.SetImage(cached)
		return
	}

	go func() {
		select {
		case pv.sem <- struct{}{}:
			defer func() { <-pv.sem }()
		case <-pv.ctx.Done():
			return
		}
		if pv.closed.Load() || pv.gen.Load() != renderGen {
			return
		}
		raw, ext, tintable, err := pv.opts.mgr.ReadIconBytes(ref.PackID, ref.Entry.ID)
		if err != nil {
			return
		}
		if ext == ".svg" && tintable && tintHex != "" {
			raw = tile.TintSVG(raw, tintHex)
		}
		var img image.Image
		if ext == ".svg" {
			uri := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(raw)
			img, err = tile.DecodeImage(uri, iconPickerRenderSize)
		} else {
			img, _, err = image.Decode(bytes.NewReader(raw))
		}
		if err != nil || img == nil {
			return
		}

		pv.thumbMu.Lock()
		if len(pv.thumbOrder) >= maxPickerThumbCache {
			oldest := pv.thumbOrder[0]
			copy(pv.thumbOrder, pv.thumbOrder[1:])
			pv.thumbOrder[len(pv.thumbOrder)-1] = ""
			pv.thumbOrder = pv.thumbOrder[:len(pv.thumbOrder)-1]
			delete(pv.thumbs, oldest)
		}
		if _, exists := pv.thumbs[cacheKey]; !exists {
			pv.thumbOrder = append(pv.thumbOrder, cacheKey)
		}
		pv.thumbs[cacheKey] = img
		pv.thumbMu.Unlock()

		dispatchUI(func() {
			if pv.closed.Load() || pv.gen.Load() != renderGen {
				return
			}
			target.SetImage(img)
		})
	}()
}

func (pv *iconPickerView) updateSelectionDetails() {
	if pv.selectedIdx < 0 || pv.selectedIdx >= len(pv.results) {
		pv.detailNameLbl.SetText("Select an icon")
		pv.detailMetaLbl.SetText("")
		pv.attribLbl.SetText("")
		pv.useBtn.Disable()
		return
	}
	ref := pv.results[pv.selectedIdx]
	pv.detailNameLbl.SetText(fmt.Sprintf("%s (%s)", ref.Entry.Name, ref.PackName))

	var metaParts []string
	if ref.Entry.Category != "" {
		metaParts = append(metaParts, "Category: "+ref.Entry.Category)
	}
	if ref.Entry.Author != "" {
		metaParts = append(metaParts, "Author: "+ref.Entry.Author)
	}
	if len(ref.Entry.Tags) > 0 {
		limit := min(8, len(ref.Entry.Tags))
		metaParts = append(metaParts, "Tags: "+strings.Join(ref.Entry.Tags[:limit], ", "))
	}
	pv.detailMetaLbl.SetText(strings.Join(metaParts, "  •  "))

	attrib := strings.TrimSpace(ref.Attribution)
	if attrib == "" {
		attrib = fmt.Sprintf("%s (%s)", ref.PackName, ref.License)
	}
	pv.attribLbl.SetText("License & Attribution: " + attrib)
	pv.useBtn.Enable()
}

func (pv *iconPickerView) applySelection() {
	if pv.selectedIdx < 0 || pv.selectedIdx >= len(pv.results) {
		return
	}
	ref := pv.results[pv.selectedIdx]
	tintHex := pv.effectiveTintForRef(ref)
	var assetsDir string
	if pv.opts.assetsDir != nil {
		assetsDir = pv.opts.assetsDir()
	}
	assetPath, err := pv.opts.mgr.MaterializeIcon(ref.PackID, ref.Entry.ID, tintHex, assetsDir)
	if err != nil {
		if pv.opts.onStatus != nil {
			pv.opts.onStatus("Apply icon failed: " + err.Error())
		}
		return
	}
	if pv.opts.onSelect != nil {
		pv.opts.onSelect(assetPath)
	}
	if pv.onDismiss != nil {
		pv.onDismiss()
	}
}

type iconPickerTile struct {
	widget.BaseWidget
	label    string
	selected bool
	hovered  bool
	img      image.Image
	onTap    func()
}

var (
	_ fyne.Tappable     = (*iconPickerTile)(nil)
	_ desktop.Hoverable = (*iconPickerTile)(nil)
)

func newIconPickerTile(label string, selected bool, onTap func()) *iconPickerTile {
	t := &iconPickerTile{
		label:    label,
		selected: selected,
		onTap:    onTap,
	}
	t.ExtendBaseWidget(t)
	return t
}

func (t *iconPickerTile) SetSelected(sel bool) {
	if t.selected == sel {
		return
	}
	t.selected = sel
	t.Refresh()
}

func (t *iconPickerTile) SetImage(img image.Image) {
	t.img = img
	t.Refresh()
}

func (t *iconPickerTile) Tapped(*fyne.PointEvent) {
	if t.onTap != nil {
		t.onTap()
	}
}

func (t *iconPickerTile) MouseIn(*desktop.MouseEvent) {
	t.hovered = true
	t.Refresh()
}

func (t *iconPickerTile) MouseMoved(*desktop.MouseEvent) {}

func (t *iconPickerTile) MouseOut() {
	t.hovered = false
	t.Refresh()
}

func (t *iconPickerTile) CreateRenderer() fyne.WidgetRenderer {
	bg := canvas.NewRectangle(ColorDarkCharcoal)
	bg.CornerRadius = 8
	bg.StrokeColor = ColorSlateBorder
	bg.StrokeWidth = 1

	imgObj := canvas.NewImageFromImage(t.img)
	imgObj.FillMode = canvas.ImageFillContain
	imgObj.ScaleMode = canvas.ImageScaleSmooth

	lbl := canvas.NewText(truncateCanvasText(t.label, 84, 11, fyne.TextStyle{}), ColorChromeWhite)
	lbl.TextSize = 11
	lbl.Alignment = fyne.TextAlignCenter

	return &iconPickerTileRenderer{
		tile:   t,
		bg:     bg,
		imgObj: imgObj,
		lbl:    lbl,
	}
}

type iconPickerTileRenderer struct {
	tile   *iconPickerTile
	bg     *canvas.Rectangle
	imgObj *canvas.Image
	lbl    *canvas.Text
}

func (r *iconPickerTileRenderer) Layout(size fyne.Size) {
	r.bg.Move(fyne.NewPos(1, 1))
	r.bg.Resize(fyne.NewSize(max(float32(16), size.Width-2), max(float32(16), size.Height-2)))

	iconSize := float32(44)
	r.imgObj.Move(fyne.NewPos((size.Width-iconSize)/2, 8))
	r.imgObj.Resize(fyne.NewSize(iconSize, iconSize))

	r.lbl.Move(fyne.NewPos(4, size.Height-22))
	r.lbl.Resize(fyne.NewSize(max(float32(10), size.Width-8), 18))
}

func (r *iconPickerTileRenderer) MinSize() fyne.Size {
	return fyne.NewSize(92, 82)
}

func (r *iconPickerTileRenderer) Refresh() {
	r.imgObj.Image = r.tile.img
	r.imgObj.Refresh()

	switch {
	case r.tile.selected:
		r.bg.FillColor = ColorElevatedSlate
		r.bg.StrokeColor = ColorSkyBlue
		r.bg.StrokeWidth = 2
	case r.tile.hovered:
		r.bg.FillColor = ColorElevatedSlate
		r.bg.StrokeColor = ColorChromeWhite
		r.bg.StrokeWidth = 1.5
	default:
		r.bg.FillColor = ColorDarkCharcoal
		r.bg.StrokeColor = ColorSlateBorder
		r.bg.StrokeWidth = 1
	}
	r.bg.Refresh()
	r.lbl.Text = truncateCanvasText(r.tile.label, 84, 11, fyne.TextStyle{})
	r.lbl.Refresh()
}

func (r *iconPickerTileRenderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.imgObj, r.lbl}
}

func (r *iconPickerTileRenderer) Destroy() {}

func openImportIconPackArchiveDialog(win fyne.Window, mgr *iconpack.Manager, onStatus func(string)) {
	if win == nil || mgr == nil {
		return
	}
	openNativeFileDialog(win, fileDialogRequest{
		Title: "Import Icon Pack (.pciconpack, .zip, .streamDeckIconPack)",
		Filters: []fileDialogFilter{
			{
				Name:       "Icon Pack Archives",
				Extensions: []string{".pciconpack", ".zip", ".streamDeckIconPack"},
			},
		},
	}, func(filePath string, err error) {
		if err != nil {
			if onStatus != nil {
				onStatus("Select icon pack failed: " + err.Error())
			}
			return
		}
		if filePath == "" {
			return
		}
		go func(src string) {
			installed, instErr := mgr.InstallFromArchive(src)
			dispatchUI(func() {
				if instErr != nil {
					dialog.ShowError(instErr, win)
					if onStatus != nil {
						onStatus("Import icon pack failed: " + instErr.Error())
					}
					return
				}
				if onStatus != nil {
					onStatus(fmt.Sprintf("Installed icon pack %s (%d icons)", installed.Manifest.Name, len(installed.Manifest.Icons)))
				}
			})
		}(filepath.Clean(filePath))
	})
}
