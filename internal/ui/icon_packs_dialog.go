package ui

import (
	"context"
	"fmt"
	"image"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/mrpoundsign/PoundControl/pkg/iconpack"
	"github.com/mrpoundsign/PoundControl/pkg/tile"
)

func showIconPacksDialog(
	win fyne.Window,
	mgr *iconpack.Manager,
	catalog *iconpack.CatalogClient,
	onStatus func(string),
) {
	if win == nil || mgr == nil {
		return
	}
	view, cleanup := buildIconPacksView(win, mgr, catalog, onStatus)
	dlg := dialog.NewCustom("Icon Packs Manager", "Close", view, win)
	dlg.SetOnClosed(cleanup)
	dlg.Resize(fyne.NewSize(860, 620))
	dlg.Show()
}

func buildIconPacksView(
	win fyne.Window,
	mgr *iconpack.Manager,
	catalog *iconpack.CatalogClient,
	onStatus func(string),
) (fyne.CanvasObject, func()) {
	if mgr == nil {
		lbl := widget.NewLabel("Icon packs directory is not configured.")
		lbl.Wrapping = fyne.TextWrapWord
		return container.NewPadded(lbl), func() {}
	}
	if catalog == nil {
		catalog = iconpack.NewCatalogClient()
	}
	ctx, cancel := context.WithCancel(context.Background())
	var closed atomic.Bool
	var gen atomic.Uint64
	iconSem := make(chan struct{}, 4)

	var iconMu sync.RWMutex
	icons := make(map[string]image.Image)

	var mu sync.Mutex
	var catalogEntries []iconpack.CatalogEntry
	var fromFallback bool
	busyIDs := make(map[string]bool)

	searchEntry := widget.NewEntry()
	searchEntry.SetPlaceHolder("Filter catalog or installed packs...")
	clearBtn := widget.NewButtonWithIcon("", theme.ContentClearIcon(), func() {
		searchEntry.SetText("")
	})

	statusLbl := widget.NewLabel("Loading curated icon packs...")
	statusLbl.Wrapping = fyne.TextWrapWord

	curatedList := container.NewVBox()
	installedList := container.NewVBox()

	curatedTab := container.NewVScroll(container.NewPadded(curatedList))
	installedTab := container.NewVScroll(container.NewPadded(installedList))

	installedTabItem := container.NewTabItem("Installed (0)", installedTab)
	tabs := container.NewAppTabs(
		container.NewTabItem("Curated Catalog", curatedTab),
		installedTabItem,
	)

	var renderCurated func()
	renderInstalled := func() {
		if closed.Load() {
			return
		}
		packs := mgr.ListPacks()
		installedTabItem.Text = fmt.Sprintf("Installed (%d)", len(packs))
		tabs.Refresh()

		q := strings.ToLower(strings.TrimSpace(searchEntry.Text))
		installedList.Objects = nil
		shown := 0
		for _, pk := range packs {
			if q != "" &&
				!strings.Contains(strings.ToLower(pk.Manifest.Name), q) &&
				!strings.Contains(strings.ToLower(pk.Manifest.ID), q) &&
				!strings.Contains(strings.ToLower(pk.Manifest.Author), q) &&
				!strings.Contains(strings.ToLower(pk.Manifest.License), q) {
				continue
			}
			shown++
			pack := pk
			titleLbl := widget.NewLabelWithStyle(
				fmt.Sprintf("%s  v%s  (%d icons)", pack.Manifest.Name, pack.Manifest.Version, len(pack.Manifest.Icons)),
				fyne.TextAlignLeading,
				fyne.TextStyle{Bold: true},
			)
			metaLbl := widget.NewLabel(fmt.Sprintf("ID: %s  |  License: %s  |  Author: %s", pack.Manifest.ID, pack.Manifest.License, pack.Manifest.Author))
			metaLbl.Wrapping = fyne.TextWrapWord
			attribLbl := widget.NewLabel("Attribution: " + pack.Manifest.Attribution)
			attribLbl.Wrapping = fyne.TextWrapWord

			infoBtn := widget.NewButton("License / Info", func() {
				showPackLicenseDialog(win, pack)
			})
			uninstallBtn := widget.NewButtonWithIcon("Uninstall", theme.DeleteIcon(), func() {
				dialog.ShowConfirm(
					"Uninstall Icon Pack",
					fmt.Sprintf("Remove %q from %s?\n\nButtons already using icons from this pack keep working because their assets are stored separately.", pack.Manifest.Name, mgr.PacksDir()),
					func(ok bool) {
						if !ok {
							return
						}
						if err := mgr.Uninstall(pack.Manifest.ID); err != nil {
							dialog.ShowError(err, win)
							return
						}
						if onStatus != nil {
							onStatus("Uninstalled icon pack " + pack.Manifest.Name)
						}
					},
					win,
				)
			})
			card := container.NewVBox(
				container.NewBorder(nil, nil, nil, container.NewHBox(infoBtn, uninstallBtn), titleLbl),
				metaLbl,
				attribLbl,
				widget.NewSeparator(),
			)
			installedList.Add(card)
		}
		if shown == 0 {
			empty := widget.NewLabel("No installed icon packs match the current filter. Install one from the Curated Catalog tab or import a local pack.")
			empty.Wrapping = fyne.TextWrapWord
			installedList.Add(empty)
		}
		installedList.Refresh()
	}

	renderCurated = func() {
		if closed.Load() {
			return
		}
		renderGen := gen.Add(1)
		mu.Lock()
		filtered := iconpack.FilterCatalog(catalogEntries, searchEntry.Text)
		fb := fromFallback
		mu.Unlock()

		curatedList.Objects = nil
		if len(filtered) == 0 {
			empty := widget.NewLabel("No curated icon packs match your search.")
			empty.Wrapping = fyne.TextWrapWord
			curatedList.Add(empty)
			curatedList.Refresh()
			return
		}

		for _, item := range filtered {
			e := item
			_, isInstalled := mgr.GetPack(e.ID)
			mu.Lock()
			isBusy := busyIDs[e.ID]
			mu.Unlock()

			iconSlot := buildAsyncCatalogIconSlot(
				ctx,
				e.IconURL,
				func() ([]byte, error) {
					raw, _, err := catalog.FetchIcon(ctx, e)
					return raw, err
				},
				&iconMu,
				icons,
				iconSem,
				&closed,
				&gen,
				renderGen,
			)

			badge := fmt.Sprintf("%s  •  %d icons  •  %s", e.License, e.IconCount, formatByteSize(e.SizeBytes))
			if e.Featured {
				badge = "★ " + badge
			}
			titleLbl := widget.NewLabelWithStyle(e.Name+"  v"+e.Version, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
			subLbl := widget.NewLabel(fmt.Sprintf("%s  |  %s  |  %s", e.Category, badge, e.Author))
			subLbl.Wrapping = fyne.TextWrapWord
			descLbl := widget.NewLabel(e.Description)
			descLbl.Wrapping = fyne.TextWrapWord
			attribLbl := widget.NewLabel("Attribution: " + e.Attribution)
			attribLbl.Wrapping = fyne.TextWrapWord

			var btnText string
			switch {
			case isBusy:
				btnText = "Installing..."
			case isInstalled:
				btnText = "Reinstall"
			default:
				btnText = "Install"
			}
			installBtn := widget.NewButtonWithIcon(btnText, theme.DownloadIcon(), func() {
				mu.Lock()
				if busyIDs[e.ID] {
					mu.Unlock()
					return
				}
				busyIDs[e.ID] = true
				mu.Unlock()
				statusLbl.SetText(fmt.Sprintf("Downloading & verifying %s (%s)...", e.Name, formatByteSize(e.SizeBytes)))
				renderCurated()

				go func(target iconpack.CatalogEntry) {
					installed, err := mgr.InstallFromCatalog(ctx, catalog, target)
					dispatchUI(func() {
						mu.Lock()
						delete(busyIDs, target.ID)
						mu.Unlock()
						if closed.Load() {
							return
						}
						if err != nil {
							statusLbl.SetText("Install failed: " + err.Error())
							dialog.ShowError(err, win)
							renderCurated()
							return
						}
						msg := fmt.Sprintf("Installed %s (%d icons)", installed.Manifest.Name, len(installed.Manifest.Icons))
						statusLbl.SetText(msg)
						if onStatus != nil {
							onStatus(msg)
						}
						renderCurated()
						renderInstalled()
					})
				}(e)
			})
			if !isInstalled {
				installBtn.Importance = widget.HighImportance
			}
			if isBusy {
				installBtn.Disable()
			}

			var actionBox *fyne.Container
			if isInstalled && !isBusy {
				uninstallBtn := widget.NewButton("Uninstall", func() {
					if err := mgr.Uninstall(e.ID); err != nil {
						dialog.ShowError(err, win)
						return
					}
					statusLbl.SetText("Uninstalled " + e.Name)
					if onStatus != nil {
						onStatus("Uninstalled icon pack " + e.Name)
					}
				})
				actionBox = container.NewHBox(installBtn, uninstallBtn)
			} else {
				actionBox = container.NewHBox(installBtn)
			}

			headerRow := container.NewBorder(nil, nil, iconSlot, actionBox, container.NewVBox(titleLbl, subLbl))
			curatedList.Add(container.NewVBox(headerRow, descLbl, attribLbl, widget.NewSeparator()))
		}
		if fb {
			statusLbl.SetText(fmt.Sprintf("Showing %d curated packs (offline fallback snapshot — SHA-256 verified on install).", len(filtered)))
		} else {
			statusLbl.SetText(fmt.Sprintf("Showing %d curated packs from PoundControl-Plugins (SHA-256 verified on install).", len(filtered)))
		}
		curatedList.Refresh()
	}

	loadCatalog := func(forceRefresh bool) {
		statusLbl.SetText("Fetching curated icon pack catalog...")
		go func() {
			entries, fb, err := catalog.Fetch(ctx, forceRefresh)
			dispatchUI(func() {
				if closed.Load() {
					return
				}
				if err != nil {
					statusLbl.SetText("Catalog error: " + err.Error())
					return
				}
				mu.Lock()
				catalogEntries = entries
				fromFallback = fb
				mu.Unlock()
				renderCurated()
			})
		}()
	}

	searchEntry.OnChanged = func(_ string) {
		renderCurated()
		renderInstalled()
	}

	refreshBtn := widget.NewButtonWithIcon("Refresh", theme.ViewRefreshIcon(), func() {
		loadCatalog(true)
	})
	importArchiveBtn := widget.NewButtonWithIcon("Import Pack...", theme.FolderOpenIcon(), func() {
		openImportIconPackArchiveDialog(win, mgr, onStatus)
	})
	importFolderBtn := widget.NewButton("Import Folder...", func() {
		openNativeFileDialog(win, fileDialogRequest{
			Title:     "Select Folder of SVG/PNG Icons",
			Directory: true,
		}, func(dirPath string, err error) {
			if err != nil || dirPath == "" {
				return
			}
			go func(src string) {
				installed, instErr := mgr.InstallFromFolder(src)
				dispatchUI(func() {
					if instErr != nil {
						dialog.ShowError(instErr, win)
						if onStatus != nil {
							onStatus("Import folder failed: " + instErr.Error())
						}
						return
					}
					msg := fmt.Sprintf("Imported %s (%d icons)", installed.Manifest.Name, len(installed.Manifest.Icons))
					if onStatus != nil {
						onStatus(msg)
					}
				})
			}(filepath.Clean(dirPath))
		})
	})
	createPackBtn := widget.NewButtonWithIcon("Create / Export Pack...", theme.DocumentCreateIcon(), func() {
		showCreateIconPackDialog(win, mgr, onStatus)
	})

	unsub := mgr.Subscribe(func() {
		dispatchUI(func() {
			if closed.Load() {
				return
			}
			renderInstalled()
			renderCurated()
		})
	})

	toolbar := container.NewVBox(
		container.NewHBox(refreshBtn, importArchiveBtn, importFolderBtn, createPackBtn, layout.NewSpacer()),
		container.NewBorder(nil, nil, nil, clearBtn, searchEntry),
		statusLbl,
		widget.NewSeparator(),
	)

	root := container.NewBorder(toolbar, nil, nil, nil, tabs)
	renderInstalled()
	loadCatalog(false)

	cleanup := func() {
		if !closed.CompareAndSwap(false, true) {
			return
		}
		unsub()
		cancel()
	}
	return root, cleanup
}

func showPackLicenseDialog(win fyne.Window, pk iconpack.InstalledPack) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s v%s\n", pk.Manifest.Name, pk.Manifest.Version)
	fmt.Fprintf(&b, "Pack ID: %s\n", pk.Manifest.ID)
	fmt.Fprintf(&b, "Author: %s\n", pk.Manifest.Author)
	fmt.Fprintf(&b, "License: %s\n", pk.Manifest.License)
	if pk.Manifest.Homepage != "" {
		fmt.Fprintf(&b, "Homepage: %s\n", pk.Manifest.Homepage)
	}
	fmt.Fprintf(&b, "Attribution: %s\n", pk.Manifest.Attribution)
	if pk.LicenseText != "" {
		b.WriteString("\n--- LICENSE ---\n")
		b.WriteString(pk.LicenseText)
		b.WriteByte('\n')
	}
	if pk.NoticeText != "" {
		b.WriteString("\n--- NOTICE ---\n")
		b.WriteString(pk.NoticeText)
		b.WriteByte('\n')
	}
	if pk.AttributionText != "" {
		b.WriteString("\n--- ATTRIBUTION ---\n")
		b.WriteString(pk.AttributionText)
		b.WriteByte('\n')
	}

	lbl := widget.NewLabel(b.String())
	lbl.Wrapping = fyne.TextWrapWord
	dlg := dialog.NewCustom(pk.Manifest.Name+" — License & Attribution", "Close", container.NewVScroll(container.NewPadded(lbl)), win)
	dlg.Resize(fyne.NewSize(620, 480))
	dlg.Show()
}

func showCreateIconPackDialog(win fyne.Window, mgr *iconpack.Manager, onStatus func(string)) {
	_ = showCreateIconPackDialogWithFolder(win, mgr, "", "", onStatus)
}

func showCreateIconPackDialogWithFolder(win fyne.Window, mgr *iconpack.Manager, initialDir, displayDir string, onStatus func(string)) *dialog.CustomDialog {
	if win == nil {
		return nil
	}

	var srcDir string
	var icons []iconpack.IconEntry
	selectedIdx := -1
	idEdited := false
	syncingFields := false

	folderEntry := widget.NewEntry()
	folderEntry.SetPlaceHolder("Choose a folder containing .svg or .png icons...")
	folderEntry.Disable()

	nameEntry := widget.NewEntry()
	nameEntry.SetPlaceHolder("My Stream Deck Icons")
	idEntry := widget.NewEntry()
	idEntry.SetPlaceHolder("my-stream-deck-icons")
	versionEntry := widget.NewEntry()
	versionEntry.SetText("1.0.0")
	authorEntry := widget.NewEntry()
	authorEntry.SetPlaceHolder("Your name or handle")

	licenseSelect := widget.NewSelectEntry([]string{"CC0-1.0", "MIT", "ISC", "Apache-2.0", "CC-BY-4.0"})
	licenseSelect.SetText("CC0-1.0")
	attribEntry := widget.NewEntry()
	attribEntry.SetPlaceHolder("e.g. Jane Doe (CC0 1.0)")
	tintableCheck := widget.NewCheck("Icons support foreground tinting (currentColor / monochrome)", nil)
	tintableCheck.SetChecked(true)

	licenseTextEntry := widget.NewMultiLineEntry()
	licenseTextEntry.SetPlaceHolder("Optional full license text to bundle as LICENSE inside the .pciconpack archive...")
	licenseTextEntry.SetMinRowsVisible(2)

	installAfterCheck := widget.NewCheck("Install into PoundControl after export", nil)
	installAfterCheck.SetChecked(mgr != nil)
	if mgr == nil {
		installAfterCheck.Disable()
	}

	nameEntry.OnChanged = func(s string) {
		if !idEdited {
			syncingFields = true
			idEntry.SetText(iconpack.Slugify(s))
			syncingFields = false
		}
	}
	idEntry.OnChanged = func(_ string) {
		if !syncingFields {
			idEdited = true
		}
	}

	iconNameEntry := widget.NewEntry()
	iconCatEntry := widget.NewEntry()
	iconTagsEntry := widget.NewEntry()
	iconTagsEntry.SetPlaceHolder("comma, separated, search, tags")
	iconPreviewImg := canvas.NewImageFromImage(nil)
	iconPreviewImg.FillMode = canvas.ImageFillContain
	iconPreviewImg.SetMinSize(fyne.NewSize(48, 48))

	saveIconEdits := func() {
		if syncingFields || selectedIdx < 0 || selectedIdx >= len(icons) {
			return
		}
		icons[selectedIdx].Name = strings.TrimSpace(iconNameEntry.Text)
		if icons[selectedIdx].Name == "" {
			icons[selectedIdx].Name = iconpack.TitleFromSlug(icons[selectedIdx].ID)
		}
		icons[selectedIdx].Category = strings.TrimSpace(iconCatEntry.Text)
		if icons[selectedIdx].Category == "" {
			icons[selectedIdx].Category = "General"
		}
		var rawTags []string
		for part := range strings.SplitSeq(iconTagsEntry.Text, ",") {
			if t := strings.TrimSpace(part); t != "" {
				rawTags = append(rawTags, t)
			}
		}
		icons[selectedIdx].Tags = iconpack.NormalizeTags(rawTags, icons[selectedIdx].ID)
	}
	iconNameEntry.OnChanged = func(_ string) { saveIconEdits() }
	iconCatEntry.OnChanged = func(_ string) { saveIconEdits() }
	iconTagsEntry.OnChanged = func(_ string) { saveIconEdits() }

	iconList := widget.NewList(
		func() int { return len(icons) },
		func() fyne.CanvasObject {
			return widget.NewLabel("icon-item")
		},
		func(id widget.ListItemID, obj fyne.CanvasObject) {
			if id < 0 || id >= len(icons) {
				return
			}
			ic := icons[id]
			obj.(*widget.Label).SetText(fmt.Sprintf("%s  (%s · %d tags)", ic.Name, ic.Category, len(ic.Tags)))
		},
	)
	iconList.OnSelected = func(id widget.ListItemID) {
		if id < 0 || id >= len(icons) {
			return
		}
		selectedIdx = id
		ic := icons[id]
		syncingFields = true
		iconNameEntry.SetText(ic.Name)
		iconCatEntry.SetText(ic.Category)
		iconTagsEntry.SetText(strings.Join(ic.Tags, ", "))
		syncingFields = false
		if srcDir != "" {
			if decoded, err := tile.DecodeImage(filepath.Join(srcDir, filepath.FromSlash(ic.File)), 64); err == nil {
				iconPreviewImg.Image = decoded
				iconPreviewImg.Refresh()
			}
		}
	}

	scanStatusLbl := widget.NewLabel("No folder selected yet.")
	exportBtn := widget.NewButtonWithIcon("Export .pciconpack...", theme.DocumentSaveIcon(), nil)
	exportBtn.Importance = widget.HighImportance
	exportBtn.Disable()

	loadSourceFolder := func(dirPath string) {
		scanned, scanErr := iconpack.ScanFolderForExport(dirPath)
		if scanErr != nil {
			dialog.ShowError(scanErr, win)
			return
		}
		srcDir = filepath.Clean(dirPath)
		folderEntry.SetText(srcDir)
		icons = scanned
		selectedIdx = -1
		if strings.TrimSpace(nameEntry.Text) == "" {
			nameEntry.SetText(iconpack.TitleFromSlug(filepath.Base(srcDir)))
		}
		scanStatusLbl.SetText(fmt.Sprintf("Found %d icons ready to tag & export.", len(icons)))
		exportBtn.Enable()
		iconList.Refresh()
		if len(icons) > 0 {
			iconList.Select(0)
		}
	}

	browseFolderBtn := widget.NewButton("Browse Folder...", func() {
		openNativeFileDialog(win, fileDialogRequest{
			Title:       "Select Icon Source Folder",
			InitialPath: srcDir,
			Directory:   true,
		}, func(dirPath string, err error) {
			if err != nil || dirPath == "" {
				return
			}
			loadSourceFolder(dirPath)
		})
	})

	var dlg *dialog.CustomDialog
	exportBtn.OnTapped = func() {
		if srcDir == "" || len(icons) == 0 {
			return
		}
		saveIconEdits()
		packName := strings.TrimSpace(nameEntry.Text)
		if packName == "" {
			packName = "Custom Icons"
		}
		packID := iconpack.Slugify(idEntry.Text)
		if idEntry.Text == "" {
			packID = iconpack.Slugify(packName)
		}

		manifest := iconpack.Manifest{
			SchemaVersion: iconpack.CurrentSchemaVersion,
			ID:            packID,
			Name:          packName,
			Version:       strings.TrimSpace(versionEntry.Text),
			Author:        strings.TrimSpace(authorEntry.Text),
			License:       strings.TrimSpace(licenseSelect.Text),
			Attribution:   strings.TrimSpace(attribEntry.Text),
			Tintable:      new(tintableCheck.Checked),
			Icons:         slices.Clone(icons),
		}

		openNativeFileDialog(win, fileDialogRequest{
			Title:           "Export .pciconpack Archive",
			InitialPath:     filepath.Dir(srcDir),
			DefaultFilename: packID + ".pciconpack",
			Save:            true,
			Filters: []fileDialogFilter{
				{Name: "PoundControl Icon Pack", Extensions: []string{".pciconpack", ".zip"}},
			},
		}, func(dstPath string, err error) {
			if err != nil || dstPath == "" {
				return
			}
			if !strings.HasSuffix(strings.ToLower(dstPath), ".pciconpack") && !strings.HasSuffix(strings.ToLower(dstPath), ".zip") {
				dstPath += ".pciconpack"
			}
			if expErr := iconpack.ExportPack(srcDir, manifest, licenseTextEntry.Text, dstPath); expErr != nil {
				dialog.ShowError(expErr, win)
				return
			}
			msg := fmt.Sprintf("Exported %s (%d icons) to %s", packName, len(icons), dstPath)
			if installAfterCheck.Checked && mgr != nil {
				if _, instErr := mgr.InstallFromArchive(dstPath); instErr != nil {
					dialog.ShowError(instErr, win)
					return
				}
				msg += " and installed"
			}
			if onStatus != nil {
				onStatus(msg)
			}
			if dlg != nil {
				dlg.Hide()
			}
		})
	}

	cancelBtn := widget.NewButton("Cancel", func() {
		if dlg != nil {
			dlg.Hide()
		}
	})

	metaForm := container.NewVBox(
		container.NewBorder(nil, nil, widget.NewLabel("Source Folder"), browseFolderBtn, folderEntry),
		container.NewGridWithColumns(2,
			widget.NewForm(
				widget.NewFormItem("Pack Name", nameEntry),
				widget.NewFormItem("Pack ID", idEntry),
				widget.NewFormItem("Version", versionEntry),
			),
			widget.NewForm(
				widget.NewFormItem("Author", authorEntry),
				widget.NewFormItem("License", licenseSelect),
				widget.NewFormItem("Attribution", attribEntry),
			),
		),
		tintableCheck,
		widget.NewLabel("Optional LICENSE Text"),
		licenseTextEntry,
		scanStatusLbl,
		widget.NewSeparator(),
	)

	iconEditor := container.NewVBox(
		container.NewHBox(iconPreviewImg, widget.NewLabelWithStyle("Selected Icon Metadata", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})),
		widget.NewForm(
			widget.NewFormItem("Display Name", iconNameEntry),
			widget.NewFormItem("Category", iconCatEntry),
			widget.NewFormItem("Search Tags", iconTagsEntry),
		),
	)

	split := container.NewHSplit(iconList, container.NewPadded(iconEditor))
	split.Offset = 0.48

	footer := container.NewBorder(nil, nil, installAfterCheck, container.NewHBox(cancelBtn, exportBtn))
	body := container.NewBorder(metaForm, footer, nil, nil, split)

	dlg = dialog.NewCustomWithoutButtons("Create & Export Icon Pack (.pciconpack)", body, win)
	dlg.Resize(fyne.NewSize(820, 640))
	if trimmedInit := strings.TrimSpace(initialDir); trimmedInit != "" {
		loadSourceFolder(trimmedInit)
		if trimmedDisplay := strings.TrimSpace(displayDir); trimmedDisplay != "" {
			folderEntry.SetText(trimmedDisplay)
		}
	}
	dlg.Show()
	return dlg
}

func formatByteSize(n int64) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.0f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
