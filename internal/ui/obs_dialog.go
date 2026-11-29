package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/mrpoundsign/PoundControl/pkg/builtin/obs"
)

// OBSController defines the OBS connection and status operations exposed to the Studio UI.
type OBSController interface {
	ConnectionConfig() obs.ConnectionConfig
	HasPassword() bool
	SaveConnectionConfig(cfg obs.ConnectionConfig, password string, updatePassword bool) error
	Connect(ctx context.Context) error
	ConnectAndMaintain()
	Disconnect()
	Status() obs.ClientStatus
	SubscribeStatus(fn func(obs.ClientStatus)) func()
}

func obsBadgeLabel(st obs.ClientStatus) string {
	switch st.State {
	case obs.StateConnected:
		if st.OBSVersion != "" {
			return "OBS: Live (" + st.OBSVersion + ")"
		}
		return "OBS: Connected"
	case obs.StateConnecting:
		return "OBS: Connecting…"
	case obs.StateError:
		return "OBS: Error"
	default:
		return "OBS: Off"
	}
}

func obsStatusDescription(st obs.ClientStatus) string {
	switch st.State {
	case obs.StateConnected:
		if st.OBSVersion != "" {
			return fmt.Sprintf("Status: Connected to %s (OBS %s, WS %s)", st.Address, st.OBSVersion, st.WebSocketVersion)
		}
		return "Status: Connected to " + st.Address
	case obs.StateConnecting:
		return "Status: Connecting to " + st.Address + "…"
	case obs.StateError:
		if st.LastError != "" {
			return "Status: Error — " + st.LastError
		}
		return "Status: Connection error"
	default:
		return "Status: Disconnected"
	}
}

func buildOBSConnectionContent(obsCtrl OBSController, onStatus func(string)) (fyne.CanvasObject, func()) {
	if obsCtrl == nil {
		msg := widget.NewLabel("OBS Studio controller is not attached.")
		msg.Wrapping = fyne.TextWrapWord
		return container.NewPadded(msg), func() {}
	}

	cfg := obsCtrl.ConnectionConfig()
	hostEntry := widget.NewEntry()
	hostEntry.SetText(cfg.Host)
	hostEntry.SetPlaceHolder(obs.DefaultHost)

	portEntry := widget.NewEntry()
	portEntry.SetText(strconv.Itoa(cfg.Port))
	portEntry.SetPlaceHolder(strconv.Itoa(obs.DefaultPort))

	pwEntry := widget.NewPasswordEntry()
	if obsCtrl.HasPassword() {
		pwEntry.SetPlaceHolder("•••••••• (saved in OS keyring — enter to replace)")
	} else {
		pwEntry.SetPlaceHolder("Optional OBS WebSocket password")
	}

	clearPwCheck := widget.NewCheck("Clear saved password", nil)
	if !obsCtrl.HasPassword() {
		clearPwCheck.Disable()
	}

	autoCheck := widget.NewCheck("Connect automatically on startup", nil)
	autoCheck.SetChecked(cfg.AutoConnect)

	statusPill := newStatusPill("Disconnected", ColorSecondarySlate, ColorSubtleBg, ColorCardBorder)
	statusLbl := widget.NewLabel("")
	statusLbl.Wrapping = fyne.TextWrapWord

	syncStatusUI := func(st obs.ClientStatus) {
		statusLbl.SetText(obsStatusDescription(st))
		switch st.State {
		case obs.StateConnected:
			pillTxt := "Connected"
			if st.OBSVersion != "" {
				pillTxt = "Connected • OBS " + st.OBSVersion
			}
			statusPill.update(pillTxt, ColorSuccess, ColorSuccessTint, rgbaWithAlpha(ColorSuccess, 160))
		case obs.StateConnecting:
			statusPill.update("Connecting…", ColorWarning, ColorWarningTint, rgbaWithAlpha(ColorWarning, 160))
		case obs.StateError:
			statusPill.update("Connection Error", ColorError, ColorDangerTint, rgbaWithAlpha(ColorError, 160))
		default:
			statusPill.update("Disconnected", ColorSecondarySlate, ColorSubtleBg, ColorCardBorder)
		}
	}
	syncStatusUI(obsCtrl.Status())

	unsub := obsCtrl.SubscribeStatus(func(st obs.ClientStatus) {
		dispatchUI(func() {
			syncStatusUI(st)
		})
	})

	connectBtn := widget.NewButtonWithIcon("Save & Connect", theme.ConfirmIcon(), func() {
		hostStr := strings.TrimSpace(hostEntry.Text)
		if hostStr == "" {
			hostStr = obs.DefaultHost
		}
		port, err := strconv.Atoi(strings.TrimSpace(portEntry.Text))
		if err != nil || port <= 0 || port > 65535 {
			statusLbl.SetText("Status: Port must be a number between 1 and 65535")
			statusPill.update("Invalid Port", ColorError, ColorDangerTint, rgbaWithAlpha(ColorError, 160))
			return
		}

		updatePw := pwEntry.Text != "" || clearPwCheck.Checked
		newPw := pwEntry.Text
		if clearPwCheck.Checked {
			newPw = ""
		}

		nextCfg := obs.ConnectionConfig{
			Host:        hostStr,
			Port:        port,
			AutoConnect: autoCheck.Checked,
		}
		if err := obsCtrl.SaveConnectionConfig(nextCfg, newPw, updatePw); err != nil {
			statusLbl.SetText("Status: Failed saving config — " + err.Error())
			return
		}
		if updatePw {
			pwEntry.SetText("")
			clearPwCheck.SetChecked(false)
			if obsCtrl.HasPassword() {
				pwEntry.SetPlaceHolder("•••••••• (saved in OS keyring — enter to replace)")
				clearPwCheck.Enable()
			} else {
				pwEntry.SetPlaceHolder("Optional OBS WebSocket password")
				clearPwCheck.Disable()
			}
		}

		statusLbl.SetText("Status: Connecting…")
		statusPill.update("Connecting…", ColorWarning, ColorWarningTint, rgbaWithAlpha(ColorWarning, 160))
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			connErr := obsCtrl.Connect(ctx)
			dispatchUI(func() {
				if connErr != nil {
					statusLbl.SetText("Status: Connection failed — " + connErr.Error())
					statusPill.update("Connection Failed", ColorError, ColorDangerTint, rgbaWithAlpha(ColorError, 160))
					if onStatus != nil {
						onStatus("OBS connection failed: " + connErr.Error())
					}
					return
				}
				syncStatusUI(obsCtrl.Status())
				if onStatus != nil {
					onStatus("Connected to OBS Studio")
				}
			})
		}()
	})
	connectBtn.Importance = widget.HighImportance

	disconnectBtn := widget.NewButtonWithIcon("Disconnect", theme.CancelIcon(), func() {
		obsCtrl.Disconnect()
		syncStatusUI(obs.ClientStatus{State: obs.StateDisconnected})
		if onStatus != nil {
			onStatus("Disconnected from OBS Studio")
		}
	})

	hostPortRow := container.NewBorder(
		nil, nil, nil,
		container.NewHBox(widget.NewLabel("Port"), newMinWidthBox(110, portEntry)),
		hostEntry,
	)

	statusBanner := container.NewHBox(statusPill.root, newInsetBox(8, 0, statusLbl))
	connCard := newCardSection(
		"OBS WebSocket v5 Connection",
		"Connect directly to OBS Studio for live scene switching, source toggles, audio meters, and replay buffer control.",
		statusBanner,
		widget.NewSeparator(),
		widget.NewForm(
			widget.NewFormItem("Host / Port", hostPortRow),
			widget.NewFormItem("Password", pwEntry),
		),
		container.NewHBox(autoCheck, layout.NewSpacer(), clearPwCheck),
		widget.NewSeparator(),
		container.NewHBox(layout.NewSpacer(), disconnectBtn, connectBtn),
	)

	guideCard := newCardSection(
		"Quick Setup in OBS Studio",
		"",
		widget.NewLabel("1. In OBS Studio, open Tools → WebSocket Server Settings."),
		widget.NewLabel("2. Check Enable WebSocket server (default port 4455) and optionally set a password."),
		widget.NewLabel("3. Enter the matching Host, Port, and Password above — your password is stored in your OS keyring."),
	)

	return newSettingsPageContainer(760, connCard, guideCard), unsub
}
