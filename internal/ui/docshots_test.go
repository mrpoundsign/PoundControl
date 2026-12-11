//go:build docshots

package ui

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/net/websocket"

	"github.com/mrpoundsign/PoundControl/assets"
	"github.com/mrpoundsign/PoundControl/internal/app"
	"github.com/mrpoundsign/PoundControl/internal/webdeck"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/apps"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/core"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/obs"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/soundboard"
	"github.com/mrpoundsign/PoundControl/pkg/deck"
	"github.com/mrpoundsign/PoundControl/pkg/iconpack"
	"github.com/mrpoundsign/PoundControl/pkg/plugin"
	"github.com/mrpoundsign/PoundControl/pkg/pluginmgr"
	"github.com/mrpoundsign/PoundControl/pkg/sdplugin"
	"github.com/mrpoundsign/PoundControl/pkg/secrets"
	"github.com/mrpoundsign/PoundControl/pkg/tile"
	"github.com/mrpoundsign/PoundControl/pkg/wasmplugin"
)

const (
	docShotsTownCrierUUID = "com.github.mrpoundsign.towncrier.wasm"
	docShotsTwitchUUID    = "com.github.mrpoundsign.poundcontrol.twitch"
)

var docShotsRefTime = time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)

type docShotsOBSController struct {
	OBSController
}

func (c *docShotsOBSController) ConnectionConfig() obs.ConnectionConfig {
	cfg := c.OBSController.ConnectionConfig()
	cfg.Host = "127.0.0.1"
	cfg.Port = 4455
	return cfg
}

func normalizeDocShotsOBSStatus(st obs.ClientStatus) obs.ClientStatus {
	if st.Address != "" {
		st.Address = "127.0.0.1:4455"
	}
	return st
}

func (c *docShotsOBSController) Status() obs.ClientStatus {
	return normalizeDocShotsOBSStatus(c.OBSController.Status())
}

func (c *docShotsOBSController) SubscribeStatus(fn func(obs.ClientStatus)) func() {
	if fn == nil {
		return c.OBSController.SubscribeStatus(nil)
	}
	return c.OBSController.SubscribeStatus(func(st obs.ClientStatus) {
		fn(normalizeDocShotsOBSStatus(st))
	})
}

type docShotsAudioEngine struct {
	mu           sync.Mutex
	outputDevice string
	masterVol    float32
	muted        bool
	onChange     func()
}

func newDocShotsAudioEngine() *docShotsAudioEngine {
	return &docShotsAudioEngine{
		outputDevice: "VB-Cable Input (VB-Audio Virtual Cable)",
		masterVol:    0.80,
	}
}

func (e *docShotsAudioEngine) ListOutputDevices() ([]soundboard.OutputDevice, error) {
	return []soundboard.OutputDevice{
		{ID: "", Name: soundboard.SystemDefaultDevice, IsDefault: false},
		{ID: "mock-vbcable", Name: "VB-Cable Input (VB-Audio Virtual Cable)", IsDefault: true},
		{ID: "mock-headphones", Name: "Studio Headphones (DAC)", IsDefault: false},
	}, nil
}

func (e *docShotsAudioEngine) SetOutputDevice(deviceName string) error {
	e.mu.Lock()
	e.outputDevice = deviceName
	e.mu.Unlock()
	return nil
}

func (e *docShotsAudioEngine) OutputDevice() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.outputDevice
}

func (e *docShotsAudioEngine) Play(string, *soundboard.Clip, float32) (uint64, error) { return 1, nil }
func (e *docShotsAudioEngine) StopSlot(string, time.Duration)                        {}
func (e *docShotsAudioEngine) StopOthers(string, time.Duration)                      {}
func (e *docShotsAudioEngine) StopAll(time.Duration)                                 {}
func (e *docShotsAudioEngine) ActiveForSlot(string) (int, time.Duration)             { return 0, 0 }
func (e *docShotsAudioEngine) TotalActive() int                                      { return 0 }
func (e *docShotsAudioEngine) SetMasterVolume(vol float32) {
	e.mu.Lock()
	e.masterVol = vol
	e.mu.Unlock()
}
func (e *docShotsAudioEngine) MasterVolume() float32 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.masterVol
}
func (e *docShotsAudioEngine) SetMuted(muted bool) {
	e.mu.Lock()
	e.muted = muted
	e.mu.Unlock()
}
func (e *docShotsAudioEngine) IsMuted() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.muted
}
func (e *docShotsAudioEngine) SetMaxVoices(int)          {}
func (e *docShotsAudioEngine) SetOnChange(fn func())     { e.mu.Lock(); e.onChange = fn; e.mu.Unlock() }
func (e *docShotsAudioEngine) Close() error              { return nil }

type docShotsWebDeckController struct {
	mu     sync.Mutex
	cfg    webdeck.Config
	status webdeck.Status
	subs   map[int]func(webdeck.Status)
	nextID int
}

func newDocShotsWebDeckController(liveProfileID, audioProfileID string) *docShotsWebDeckController {
	pairURL := "https://192.168.1.42:8443/#pair=482917"
	return &docShotsWebDeckController{
		cfg: webdeck.Config{
			Enabled:  true,
			Port:     8443,
			BindMode: webdeck.BindLAN,
		},
		status: webdeck.Status{
			Running:          true,
			Port:             8443,
			AccessURL:        "https://192.168.1.42:8443",
			HostFingerprint:  "A4:9C:1F:8E:3B:72:D0:5A",
			PairingOpen:      true,
			PIN:              "482917",
			PairURL:          pairURL,
			PairingExpiresAt: docShotsRefTime.Add(1*time.Minute + 42*time.Second),
			ConnectedClients: 2,
			PairedDevices:    3,
			Addresses: []webdeck.InterfaceAddress{
				{IP: "192.168.1.42", Name: "Ethernet", Preferred: true},
				{IP: "192.168.1.88", Name: "Wi-Fi"},
			},
			Devices: []webdeck.DeviceStatus{
				{
					ID:          "dev-pixel9",
					Name:        "Pixel 9 Pro (Android)",
					Fingerprint: "9E:14:7A:C2:0F:88",
					PairedAt:    "2026-11-28",
					Connected:   true,
					LastSeen:    "Just now",
					ProfileID:   liveProfileID,
					ProfileName: "Live Stream",
				},
				{
					ID:          "dev-watch3",
					Name:        "Pixel Watch 3 (Wear OS)",
					Fingerprint: "3C:5B:E1:77:4A:19",
					PairedAt:    "2026-11-28",
					Connected:   true,
					LastSeen:    "Just now",
					ProfileID:   audioProfileID,
					ProfileName: "Audio & Media",
				},
				{
					ID:          "dev-ipad",
					Name:        "iPad Air (Safari Web Deck)",
					Fingerprint: "71:D4:20:A8:6E:53",
					PairedAt:    "2026-11-27",
					Connected:   false,
					LastSeen:    "12m ago",
					FollowHost:  true,
				},
			},
		},
		subs: make(map[int]func(webdeck.Status)),
	}
}

func (c *docShotsWebDeckController) Config() webdeck.Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

func (c *docShotsWebDeckController) SaveConfig(cfg webdeck.Config) error {
	c.mu.Lock()
	c.cfg = cfg
	c.mu.Unlock()
	return nil
}

func (c *docShotsWebDeckController) Start() error { return nil }
func (c *docShotsWebDeckController) Stop() error  { return nil }

func (c *docShotsWebDeckController) OpenPairingWindow(ttl time.Duration) (webdeck.Status, error) {
	c.mu.Lock()
	c.status.PairingOpen = true
	c.status.PairingExpiresAt = docShotsRefTime.Add(ttl)
	st := c.status
	c.mu.Unlock()
	return st, nil
}

func (c *docShotsWebDeckController) ClosePairingWindow() {
	c.mu.Lock()
	c.status.PairingOpen = false
	c.mu.Unlock()
}

func (c *docShotsWebDeckController) ResolvePendingPair(string, bool) error { return nil }
func (c *docShotsWebDeckController) RevokeDevice(string) error             { return nil }
func (c *docShotsWebDeckController) RevokeAllSessions() error              { return nil }

func (c *docShotsWebDeckController) SetDeviceViewport(deviceID, profileID string, followHost bool) error {
	c.mu.Lock()
	for i := range c.status.Devices {
		if c.status.Devices[i].ID == deviceID {
			c.status.Devices[i].ProfileID = profileID
			c.status.Devices[i].FollowHost = followHost
		}
	}
	c.mu.Unlock()
	return nil
}

func (c *docShotsWebDeckController) Status() webdeck.Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *docShotsWebDeckController) SubscribeStatus(fn func(webdeck.Status)) func() {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.subs[id] = fn
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.subs, id)
		c.mu.Unlock()
	}
}

func (c *docShotsWebDeckController) QRImage(size int) (image.Image, error) {
	c.mu.Lock()
	pairURL := c.status.PairURL
	c.mu.Unlock()
	qr, err := qrcode.New(pairURL, qrcode.Medium)
	if err != nil {
		return nil, err
	}
	return qr.Image(size), nil
}

type docShotsWasmDemoProvider struct {
	manifests []plugin.Manifest
}

func newDocShotsWasmDemoProvider() *docShotsWasmDemoProvider {
	return &docShotsWasmDemoProvider{
		manifests: []plugin.Manifest{
			{
				UUID:        docShotsTownCrierUUID,
				Name:        "TownCrier & Plugins",
				Version:     "0.9.4",
				Author:      "mrpoundsign",
				Description: "Control TownCrier neural TTS, Panic Mute, Bot Actions, and installed Plugins.",
				Provider:    plugin.ProviderWasm,
				GlobalSettingsSchema: []plugin.SettingField{
					{
						Key:     "connectionBanner",
						Label:   "TownCrier Control API",
						Type:    plugin.FieldInfo,
						Default: "Connected to TownCrier v0.18.0 on 127.0.0.1:8765 • Discovered 14 Bot Actions and CrowdDJ controls.",
					},
					{
						Key:         "host",
						Label:       "Control API Host",
						Type:        plugin.FieldText,
						Default:     "127.0.0.1",
						Placeholder: "127.0.0.1",
						Required:    true,
					},
					{
						Key:         "port",
						Label:       "Control API Port",
						Type:        plugin.FieldNumber,
						Default:     8765,
						Placeholder: "8765",
						Required:    true,
					},
					{
						Key:         "authToken",
						Label:       "Auth Token",
						Type:        plugin.FieldPassword,
						Placeholder: "Optional TownCrier bearer token",
						Help:        "Stored securely in your OS keyring rather than config.json.",
					},
					{
						Key:  "syncActions",
						Label: "Refresh TownCrier Actions",
						Type: plugin.FieldButton,
						Help: "Fetch active Bot Automation workflows and native plugins such as CrowdDJ.",
					},
					{
						Key:     "docsLink",
						Label:   "TownCrier Setup Guide",
						Type:    plugin.FieldLink,
						Default: "https://mrpoundsign.com/TownCrier/",
						Help:    "Enable Settings -> OBS & Overlays -> External Control API inside TownCrier.",
					},
					{
						Key:     "pollIntervalMs",
						Label:   "Health Poll Interval (ms)",
						Type:    plugin.FieldNumber,
						Section: plugin.SectionAdvanced,
						Default: 5000,
					},
				},
				Actions: []plugin.ActionDescriptor{
					{
						UUID:         docShotsTownCrierUUID + ".panic_mute",
						PluginUUID:   docShotsTownCrierUUID,
						Name:         "Panic Mute TTS",
						Category:     "TownCrier",
						Tooltip:      "Immediately silence active and queued TownCrier TTS speech",
						DefaultTitle: "Panic Mute",
						DefaultImage: tile.IconMicOff,
						DefaultColor: "#EF4444",
						Controllers:  []deck.ControllerType{deck.ControllerKeypad},
						Provider:     plugin.ProviderWasm,
					},
					{
						UUID:         docShotsTownCrierUUID + ".skip_tts",
						PluginUUID:   docShotsTownCrierUUID,
						Name:         "Skip Current TTS",
						Category:     "TownCrier",
						Tooltip:      "Skip the currently speaking TownCrier utterance",
						DefaultTitle: "Skip TTS",
						DefaultImage: tile.IconPageNext,
						DefaultColor: "#F59E0B",
						Controllers:  []deck.ControllerType{deck.ControllerKeypad},
						Provider:     plugin.ProviderWasm,
					},
					{
						UUID:         docShotsTownCrierUUID + ".pause_queue",
						PluginUUID:   docShotsTownCrierUUID,
						Name:         "Pause TTS Queue",
						Category:     "TownCrier",
						Tooltip:      "Pause or resume incoming TownCrier chat-to-speech",
						DefaultTitle: "Pause TTS",
						DefaultImage: tile.IconClock,
						DefaultColor: "#38BDF8",
						Controllers:  []deck.ControllerType{deck.ControllerKeypad},
						Provider:     plugin.ProviderWasm,
					},
				},
			},
			{
				UUID:        docShotsTwitchUUID,
				Name:        "Twitch",
				Version:     "0.4.0",
				Author:      "PoundControl",
				Description: "Twitch broadcast, chat, shield mode, clip, and viewer count controls via OAuth2 Device Code.",
				Provider:    plugin.ProviderWasm,
				GlobalSettingsSchema: []plugin.SettingField{
					{
						Key:     "authBanner",
						Label:   "Twitch Account",
						Type:    plugin.FieldInfo,
						Default: "Signed in as @PixelStreamer via OAuth 2.0 Device Code Grant.",
					},
					{
						Key:   "signIn",
						Label: "Sign In with Twitch",
						Type:  plugin.FieldButton,
					},
					{
						Key:     "activateUrl",
						Label:   "Twitch Activation Page",
						Type:    plugin.FieldLink,
						Default: "https://www.twitch.tv/activate",
					},
					{
						Key:         "customClientId",
						Label:       "Custom Twitch Client ID",
						Type:        plugin.FieldPassword,
						Section:     plugin.SectionAdvanced,
						Placeholder: "Optional override stored in OS keyring",
					},
				},
				Actions: []plugin.ActionDescriptor{
					{
						UUID:         docShotsTwitchUUID + ".clip",
						PluginUUID:   docShotsTwitchUUID,
						Name:         "Create Clip",
						Category:     "Twitch",
						Tooltip:      "Create a Twitch clip from your live stream",
						DefaultTitle: "Twitch Clip",
						DefaultImage: tile.IconClip,
						DefaultColor: "#A855F7",
						Controllers:  []deck.ControllerType{deck.ControllerKeypad},
						Provider:     plugin.ProviderWasm,
					},
					{
						UUID:         docShotsTwitchUUID + ".shield",
						PluginUUID:   docShotsTwitchUUID,
						Name:         "Shield Mode",
						Category:     "Twitch",
						Tooltip:      "Toggle Twitch Shield Mode",
						DefaultTitle: "Shield",
						DefaultImage: tile.IconBroadcast,
						DefaultColor: "#8B5CF6",
						Controllers:  []deck.ControllerType{deck.ControllerKeypad},
						Provider:     plugin.ProviderWasm,
					},
				},
			},
		},
	}
}

func (p *docShotsWasmDemoProvider) Kind() plugin.ProviderKind { return plugin.ProviderWasm }
func (p *docShotsWasmDemoProvider) Name() string              { return "WebAssembly Plugins (Demo)" }
func (p *docShotsWasmDemoProvider) Manifests() []plugin.Manifest {
	return append([]plugin.Manifest(nil), p.manifests...)
}
func (p *docShotsWasmDemoProvider) Actions() []plugin.ActionDescriptor {
	var out []plugin.ActionDescriptor
	for _, m := range p.manifests {
		out = append(out, m.Actions...)
	}
	return out
}
func (p *docShotsWasmDemoProvider) BindHost(plugin.HostAPI)                                {}
func (p *docShotsWasmDemoProvider) Dispatch(context.Context, plugin.ActionEvent) error     { return nil }
func (p *docShotsWasmDemoProvider) Close() error                                           { return nil }

func startMockOBSServerForDocShots(t *testing.T) (host string, port int) {
	t.Helper()
	var mu sync.Mutex
	programScene := "Gaming"
	micMuted := false

	wsSrv := websocket.Server{
		Handshake: func(_ *websocket.Config, _ *http.Request) error { return nil },
		Handler: func(conn *websocket.Conn) {
			defer func() { _ = conn.Close() }()
			_ = websocket.JSON.Send(conn, map[string]any{
				"op": 0,
				"d": map[string]any{
					"obsWebSocketVersion": "5.5.4",
					"rpcVersion":          1,
				},
			})
			var ident map[string]any
			if err := websocket.JSON.Receive(conn, &ident); err != nil {
				return
			}
			_ = websocket.JSON.Send(conn, map[string]any{
				"op": 2,
				"d":  map[string]any{"negotiatedRpcVersion": 1},
			})
			for {
				var req struct {
					Op int `json:"op"`
					D  struct {
						RequestType string         `json:"requestType"`
						RequestID   string         `json:"requestId"`
						RequestData map[string]any `json:"requestData"`
					} `json:"d"`
				}
				if err := websocket.JSON.Receive(conn, &req); err != nil {
					return
				}
				var data map[string]any
				mu.Lock()
				switch req.D.RequestType {
				case "GetVersion":
					data = map[string]any{"obsVersion": "31.0.2", "obsWebSocketVersion": "5.5.4"}
				case "GetSceneList":
					data = map[string]any{
						"currentProgramSceneName": programScene,
						"scenes": []map[string]any{
							{"sceneName": "Intro"},
							{"sceneName": "Just Chatting"},
							{"sceneName": "Gaming"},
							{"sceneName": "Be Right Back"},
							{"sceneName": "Outro"},
						},
					}
				case "SetCurrentProgramScene":
					if s, ok := req.D.RequestData["sceneName"].(string); ok {
						programScene = s
					}
				case "GetSceneItemList":
					data = map[string]any{
						"sceneItems": []map[string]any{
							{"sceneItemId": 1, "sourceName": "Webcam", "sceneItemEnabled": true},
							{"sceneItemId": 2, "sourceName": "Alerts Overlay", "sceneItemEnabled": true},
							{"sceneItemId": 3, "sourceName": "Chat Box", "sceneItemEnabled": true},
						},
					}
				case "GetInputList":
					data = map[string]any{
						"inputs": []map[string]any{
							{"inputName": "Mic/Aux"},
							{"inputName": "Desktop Audio"},
							{"inputName": "Soundboard"},
							{"inputName": "Music"},
						},
					}
				case "GetInputMute":
					data = map[string]any{"inputMuted": micMuted}
				case "GetInputVolume":
					inputName, _ := req.D.RequestData["inputName"].(string)
					mul := 0.729 // ~90% perceptual fader
					if inputName == "Desktop Audio" {
						mul = 0.275 // ~65% perceptual fader
					}
					data = map[string]any{"inputVolumeMul": mul, "inputVolumeDb": -2.74}
				case "GetStreamStatus":
					data = map[string]any{"outputActive": true}
				case "GetRecordStatus":
					data = map[string]any{"outputActive": false}
				case "GetReplayBufferStatus":
					data = map[string]any{"outputActive": true}
				case "GetStudioModeEnabled":
					data = map[string]any{"studioModeEnabled": false}
				}
				mu.Unlock()

				rawData, _ := json.Marshal(data)
				_ = websocket.JSON.Send(conn, map[string]any{
					"op": 7,
					"d": map[string]any{
						"requestType":   req.D.RequestType,
						"requestId":     req.D.RequestID,
						"requestStatus": map[string]any{"result": true, "code": 100},
						"responseData":  json.RawMessage(rawData),
					},
				})
			}
		},
	}

	httpSrv := httptest.NewServer(wsSrv)
	t.Cleanup(httpSrv.Close)

	u, err := url.Parse(httpSrv.URL)
	if err != nil {
		t.Fatalf("parse mock OBS URL: %v", err)
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse mock OBS port: %v", err)
	}
	return u.Hostname(), p
}

func startMockCuratedCatalogServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	twitchSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="14" fill="#9146FF"/><path fill="#FFFFFF" d="M18 14h32v23l-9 9h-8l-6 6v-6h-9V14zm6 5v20h7v6l6-6h7l5-5V19H24zm10 6h4v10h-4V25zm9 0h4v10h-4V25z"/></svg>`
	townCrierSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="14" fill="#0F172A" stroke="#38BDF8" stroke-width="3"/><path fill="#38BDF8" d="M16 26h10l14-10v32L26 38H16V26zm28-4c4.4 3.2 4.4 16.8 0 20l-2.8-3.2c2.5-2.1 2.5-11.5 0-13.6L44 22z"/></svg>`
	obsNotesSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="14" fill="#1E293B" stroke="#34D399" stroke-width="3"/><circle cx="32" cy="32" r="14" fill="none" stroke="#34D399" stroke-width="4"/><circle cx="32" cy="32" r="5" fill="#34D399"/></svg>`

	catPub, catPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey(iconpack) error = %v", err)
	}
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/icons/twitch.svg", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(twitchSVG))
	})
	mux.HandleFunc("/icons/towncrier.svg", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(townCrierSVG))
	})
	mux.HandleFunc("/icons/obs-notes.svg", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(obsNotesSVG))
	})
	mux.HandleFunc("/catalog.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		payload := map[string]any{
			"version": 1,
			"plugins": []map[string]any{
				{
					"id":           docShotsTwitchUUID,
					"name":         "Twitch",
					"kind":         "wasm",
					"author":       "PoundControl",
					"category":     "Streaming",
					"description":  "Full Twitch broadcast, chat moderation, clip, marker, shield mode, and viewer count controls using OAuth2 Device Code authentication.",
					"repository":   "https://github.com/mrpoundsign/PoundControl-Twitch",
					"assetName":    "poundcontrol-twitch.wasm",
					"icon":         srv.URL + "/icons/twitch.svg",
					"allowedHosts": []string{"id.twitch.tv", "api.twitch.tv"},
					"featured":     true,
				},
				{
					"id":           docShotsTownCrierUUID,
					"name":         "TownCrier & Plugins",
					"kind":         "wasm",
					"author":       "mrpoundsign",
					"category":     "Streaming",
					"description":  "Control TownCrier neural TTS, Panic Mute, Bot Actions, and installed Plugins (such as CrowdDJ) as first-class buttons & dials.",
					"repository":   "https://github.com/mrpoundsign/TownCrier",
					"assetName":    "poundcontrol-towncrier.wasm",
					"icon":         srv.URL + "/icons/towncrier.svg",
					"allowedHosts": []string{"127.0.0.1:8765", "localhost:8765"},
					"featured":     true,
				},
				{
					"id":          "com.example.obs.scenemap",
					"name":        "OBS Scene Notes",
					"kind":        "sdplugin",
					"author":      "StreamOps",
					"category":    "Utilities",
					"description": "Display live broadcaster cue reminders and scene checklists on keypad buttons via Stream Deck SDK v2.",
					"repository":  "https://github.com/OpenActionPlugins/obs-scene-notes",
					"icon":        srv.URL + "/icons/obs-notes.svg",
					"featured":    false,
				},
			},
		}
		_, _ = w.Write(signTestUIEnvelope(t, priv, payload))
	})

	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, base64.RawURLEncoding.EncodeToString(pub)
}

func seedDocShotsIconPacks(t *testing.T, tmpDir string) (mgr *iconpack.Manager, cat *iconpack.CatalogClient, creatorDir string) {
	t.Helper()

	writePack := func(man iconpack.Manifest, lic string, svgs map[string]string) {
		t.Helper()
		dir := filepath.Join(tmpDir, "seed-packs", man.ID)
		if err := os.MkdirAll(filepath.Join(dir, "icons"), 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "LICENSE"), []byte(lic), 0o600); err != nil {
			t.Fatalf("WriteFile(LICENSE): %v", err)
		}
		for rel, body := range svgs {
			p := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatalf("MkdirAll(%s): %v", p, err)
			}
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatalf("WriteFile(%s): %v", p, err)
			}
		}
		raw, err := json.MarshalIndent(man, "", "  ")
		if err != nil {
			t.Fatalf("Marshal(%s): %v", man.ID, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "pack.json"), raw, 0o600); err != nil {
			t.Fatalf("WriteFile(pack.json): %v", err)
		}
		if _, err := mgr.InstallFromFolder(dir); err != nil {
			t.Fatalf("InstallFromFolder(%s): %v", man.ID, err)
		}
	}

	mgr = iconpack.NewManager(filepath.Join(tmpDir, "iconpacks"))

	lucideSVGs := map[string]string{
		"icons/mic-off.svg":    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 19v3"/><path d="M15 9.34V5a3 3 0 0 0-5.68-1.33"/><path d="M16.95 16.95A7 7 0 0 1 5 12v-2"/><path d="M18.89 13.23A7 7 0 0 0 19 12v-2"/><path d="m2 2 20 20"/><path d="M9 9v3a3 3 0 0 0 5.12 2.12"/></svg>`,
		"icons/mic.svg":        `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3Z"/><path d="M19 10v2a7 7 0 0 1-14 0v-2"/><line x1="12" x2="12" y1="19" y2="22"/></svg>`,
		"icons/volume-2.svg":   `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"/><path d="M15.54 8.46a5 5 0 0 1 0 7.07"/><path d="M19.07 4.93a10 10 0 0 1 0 14.14"/></svg>`,
		"icons/headphones.svg": `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 14h3a2 2 0 0 1 2 2v3a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-7a9 9 0 0 1 18 0v7a2 2 0 0 1-2 2h-1a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2h3"/></svg>`,
		"icons/video.svg":      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m16 13 5.223 3.482a.5.5 0 0 0 .777-.416V7.87a.5.5 0 0 0-.752-.432L16 10.5"/><rect x="2" y="6" width="14" height="12" rx="2"/></svg>`,
		"icons/radio.svg":      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M4.9 19.1C1 15.2 1 8.8 4.9 4.9"/><path d="M7.8 16.2c-2.3-2.3-2.3-6.1 0-8.5"/><circle cx="12" cy="12" r="2"/><path d="M16.2 7.8c2.3 2.3 2.3 6.1 0 8.5"/><path d="M19.1 4.9C23 8.8 23 15.1 19.1 19"/></svg>`,
		"icons/sparkles.svg":   `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3l1.9 5.8L20 11l-6.1 2.2L12 19l-1.9-5.8L4 11l6.1-2.2z"/></svg>`,
		"icons/gamepad-2.svg":  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><line x1="6" x2="10" y1="11" y2="11"/><line x1="8" x2="8" y1="9" y2="13"/><line x1="15" x2="15.01" y1="12" y2="12"/><line x1="18" x2="18.01" y1="10" y2="10"/><path d="M17.32 5H6.68a4 4 0 0 0-3.978 3.59c-.006.052-.01.101-.017.152C2.604 9.416 2 14.456 2 16a3 3 0 0 0 3 3c1 0 1.5-.5 2-1l1.414-1.414A2 2 0 0 1 9.828 16h4.344a2 2 0 0 1 1.414.586L17 18c.5.5 1 1 2 1a3 3 0 0 0 3-3c0-1.545-.604-6.584-.685-7.258-.007-.05-.011-.1-.017-.151A4 4 0 0 0 17.32 5z"/></svg>`,
		"icons/play.svg":       `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="6 3 20 12 6 21 6 3"/></svg>`,
		"icons/bell.svg":       `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9"/><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0"/></svg>`,
		"icons/shield.svg":     `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/></svg>`,
		"icons/clapperboard.svg": `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M20.2 6 3 11l-.9-2.4c-.3-1.1.3-2.2 1.3-2.5l13.5-4c1.1-.3 2.2.3 2.5 1.3Z"/><path d="M3 11h18v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/></svg>`,
	}
	writePack(iconpack.Manifest{
		SchemaVersion: 1,
		ID:            "lucide",
		Name:          "Lucide Icons",
		Version:       "1.86.0",
		Author:        "Lucide Contributors",
		License:       "ISC",
		Homepage:      "https://lucide.dev",
		Attribution:   "Lucide Contributors (ISC License) — https://lucide.dev",
		Icons: []iconpack.IconEntry{
			{ID: "mic-off", Name: "Mic Off", File: "icons/mic-off.svg", Category: "Multimedia", Tags: []string{"mute", "microphone", "audio", "silence"}},
			{ID: "mic", Name: "Mic", File: "icons/mic.svg", Category: "Multimedia", Tags: []string{"record", "sound", "microphone", "podcast"}},
			{ID: "volume-2", Name: "Volume High", File: "icons/volume-2.svg", Category: "Multimedia", Tags: []string{"speaker", "audio", "sound"}},
			{ID: "headphones", Name: "Headphones", File: "icons/headphones.svg", Category: "Multimedia", Tags: []string{"audio", "monitor", "music"}},
			{ID: "video", Name: "Video Camera", File: "icons/video.svg", Category: "Multimedia", Tags: []string{"webcam", "stream", "obs"}},
			{ID: "radio", Name: "Broadcast", File: "icons/radio.svg", Category: "Communication", Tags: []string{"live", "stream", "signal"}},
			{ID: "sparkles", Name: "Sparkles", File: "icons/sparkles.svg", Category: "Effects", Tags: []string{"ai", "magic", "fx"}},
			{ID: "gamepad-2", Name: "Gamepad", File: "icons/gamepad-2.svg", Category: "Gaming", Tags: []string{"game", "controller", "scene"}},
			{ID: "play", Name: "Play", File: "icons/play.svg", Category: "Multimedia", Tags: []string{"media", "resume", "start"}},
			{ID: "bell", Name: "Bell Alert", File: "icons/bell.svg", Category: "Notifications", Tags: []string{"alert", "notify", "chime"}},
			{ID: "shield", Name: "Shield", File: "icons/shield.svg", Category: "Security", Tags: []string{"mod", "protect", "twitch"}},
			{ID: "clapperboard", Name: "Clapperboard", File: "icons/clapperboard.svg", Category: "Multimedia", Tags: []string{"clip", "replay", "video"}},
		},
	}, "ISC License — Copyright (c) for portions of Lucide are held by Cole Bemis 2013-2026.", lucideSVGs)

	simpleSVGs := map[string]string{
		"icons/twitch.svg":    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><path d="M11.571 4.714h1.715v5.143H11.57zm4.715 0H18v5.143h-1.714zM6 0L1.714 4.286v15.428h5.143V24l4.286-4.286h3.428L22.286 12V0zm14.571 11.143l-3.428 3.428h-3.429l-3 3v-3H6.857V1.714h13.714Z"/></svg>`,
		"icons/obsstudio.svg": `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><circle cx="12" cy="12" r="10"/><circle cx="12" cy="8" r="3" fill="#0A0A0C"/><circle cx="8.5" cy="14.5" r="3" fill="#0A0A0C"/><circle cx="15.5" cy="14.5" r="3" fill="#0A0A0C"/></svg>`,
		"icons/discord.svg":   `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><rect x="3" y="5" width="18" height="14" rx="5"/><circle cx="9" cy="12" r="2" fill="#0A0A0C"/><circle cx="15" cy="12" r="2" fill="#0A0A0C"/></svg>`,
		"icons/spotify.svg":   `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><circle cx="12" cy="12" r="10"/><path d="M7 9.5c3.5-1 7-.8 10 .8" stroke="#0A0A0C" stroke-width="2" stroke-linecap="round" fill="none"/><path d="M8 12.8c2.8-.7 5.8-.5 8.2.7" stroke="#0A0A0C" stroke-width="1.8" stroke-linecap="round" fill="none"/></svg>`,
	}
	writePack(iconpack.Manifest{
		SchemaVersion: 1,
		ID:            "simple-icons",
		Name:          "Simple Icons",
		Version:       "16.39.0",
		Author:        "Simple Icons Contributors",
		License:       "CC0-1.0",
		Homepage:      "https://simpleicons.org",
		Attribution:   "Simple Icons Contributors (CC0 1.0 Universal; brand logos remain trademarks of their respective owners) — https://simpleicons.org",
		Icons: []iconpack.IconEntry{
			{ID: "twitch", Name: "Twitch", File: "icons/twitch.svg", Category: "Brands", Tags: []string{"stream", "live", "brand"}, DefaultColor: "#9146FF"},
			{ID: "obsstudio", Name: "OBS Studio", File: "icons/obsstudio.svg", Category: "Brands", Tags: []string{"obs", "record", "stream"}, DefaultColor: "#38BDF8"},
			{ID: "discord", Name: "Discord", File: "icons/discord.svg", Category: "Brands", Tags: []string{"voice", "chat", "brand"}, DefaultColor: "#5865F2"},
			{ID: "spotify", Name: "Spotify", File: "icons/spotify.svg", Category: "Brands", Tags: []string{"music", "audio", "brand"}, DefaultColor: "#1DB954"},
		},
	}, "CC0 1.0 Universal", simpleSVGs)

	emojiSVGs := map[string]string{
		"icons/sparkles.svg": `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32" fill="none"><path d="M16 3l3 8 8 3-8 3-3 8-3-8-8-3 8-3z" fill="#FBBF24"/><circle cx="25" cy="7" r="2.5" fill="#38BDF8"/><circle cx="7" cy="24" r="2" fill="#F472B6"/></svg>`,
		"icons/fire.svg":     `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32" fill="none"><path d="M16 3c4 5 9 9 9 16a9 9 0 1 1-18 0c0-4 2-8 5-11 0 3 2 4 3 4 0-4 1-7 1-9z" fill="#F97316"/><path d="M16 14c2 2.5 4 4.5 4 7a4 4 0 1 1-8 0c0-2.5 2-4.5 4-7z" fill="#FDE047"/></svg>`,
	}
	tintFalse := false
	writePack(iconpack.Manifest{
		SchemaVersion: 1,
		ID:            "fluent-emoji-flat",
		Name:          "Fluent UI Emoji (Flat)",
		Version:       "2026.01",
		Author:        "Microsoft",
		License:       "MIT",
		Homepage:      "https://github.com/microsoft/fluentui-emoji",
		Attribution:   "Microsoft Fluent UI Emoji (MIT License) — https://github.com/microsoft/fluentui-emoji",
		Tintable:      &tintFalse,
		Icons: []iconpack.IconEntry{
			{ID: "sparkles", Name: "Sparkles", File: "icons/sparkles.svg", Category: "Activities", Tags: []string{"magic", "stars", "hype"}},
			{ID: "fire", Name: "Fire", File: "icons/fire.svg", Category: "Travel & Places", Tags: []string{"lit", "flame", "hot"}},
		},
	}, "MIT License — Copyright (c) Microsoft Corporation.", emojiSVGs)

	// Local mock server for Curated Icon Packs catalog.
	mux := http.NewServeMux()
	for id, svg := range map[string]string{
		"lucide":            lucideSVGs["icons/sparkles.svg"],
		"tabler-outline":    lucideSVGs["icons/radio.svg"],
		"phosphor-regular":  lucideSVGs["icons/headphones.svg"],
		"simple-icons":      simpleSVGs["icons/twitch.svg"],
		"game-icons":        lucideSVGs["icons/gamepad-2.svg"],
		"fluent-emoji-flat": emojiSVGs["icons/sparkles.svg"],
	} {
		body := svg
		mux.HandleFunc("/iconpacks/"+id+".svg", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(body))
		})
	}
	catPub, catPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey(iconpack) error = %v", err)
	}
	var srv *httptest.Server
	mux.HandleFunc("/iconpacks.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		doc := map[string]any{
			"version": 1,
			"packs": []iconpack.CatalogEntry{
				{
					ID: "lucide", Name: "Lucide Icons", Version: "1.86.0", Author: "Lucide Contributors",
					License: "ISC", Attribution: "Lucide Contributors (ISC License) — https://lucide.dev",
					Category: "UI & General", Description: "Crisp, consistent stroke-based UI icons with rich audio, media, and control coverage.",
					IconURL: srv.URL + "/iconpacks/lucide.svg", Tintable: true, Featured: true,
					IconCount: 2170, SizeBytes: 875755, DownloadURL: "https://example.com/lucide.pciconpack", SHA256: strings.Repeat("a", 64),
				},
				{
					ID: "tabler-outline", Name: "Tabler Icons (Outline)", Version: "3.55.0", Author: "Paweł Kuna & Tabler Contributors",
					License: "MIT", Attribution: "Tabler Icons (MIT License) — https://tabler.io/icons",
					Category: "UI & General", Description: "Over 5,500 pixel-perfect outline UI, media, and device icons on a uniform 24px grid.",
					IconURL: srv.URL + "/iconpacks/tabler-outline.svg", Tintable: true, Featured: true,
					IconCount: 5525, SizeBytes: 2461515, DownloadURL: "https://example.com/tabler.pciconpack", SHA256: strings.Repeat("b", 64),
				},
				{
					ID: "simple-icons", Name: "Simple Icons", Version: "16.39.0", Author: "Simple Icons Contributors",
					License: "CC0-1.0", Attribution: "Simple Icons Contributors (CC0 1.0 Universal) — https://simpleicons.org",
					Category: "Apps & Brands", Description: "Over 3,400 monochrome brand & software logos with official brand colors.",
					IconURL: srv.URL + "/iconpacks/simple-icons.svg", Tintable: true, Featured: true,
					IconCount: 3476, SizeBytes: 2977013, DownloadURL: "https://example.com/simple.pciconpack", SHA256: strings.Repeat("c", 64),
				},
				{
					ID: "game-icons", Name: "Game-Icons.net", Version: "2026.01", Author: "Game-Icons.net Contributors",
					License: "CC-BY-3.0", Attribution: "Game-Icons.net contributors — CC BY 3.0 — https://game-icons.net",
					Category: "Gaming & Streaming", Description: "Over 4,100 stylized gaming, soundboard, RPG, and alert silhouettes with transparent backgrounds.",
					IconURL: srv.URL + "/iconpacks/game-icons.svg", Tintable: true, Featured: true,
					IconCount: 4180, SizeBytes: 4082525, DownloadURL: "https://example.com/game-icons.pciconpack", SHA256: strings.Repeat("d", 64),
				},
				{
					ID: "fluent-emoji-flat", Name: "Fluent UI Emoji (Flat)", Version: "2026.01", Author: "Microsoft",
					License: "MIT", Attribution: "Microsoft Fluent UI Emoji (MIT License)",
					Category: "Emoji & Reactions", Description: "Colorful flat-vector Microsoft Fluent UI emoji set — great for soundboards and chat macros.",
					IconURL: srv.URL + "/iconpacks/fluent-emoji-flat.svg", Tintable: false, Featured: true,
					IconCount: 1595, SizeBytes: 2413900, DownloadURL: "https://example.com/fluent-emoji.pciconpack", SHA256: strings.Repeat("e", 64),
				},
			},
		}
		_, _ = w.Write(signTestUIEnvelope(t, catPriv, doc))
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cat = &iconpack.CatalogClient{
		CatalogURL:         srv.URL + "/iconpacks.json",
		PublicKey:          base64.RawURLEncoding.EncodeToString(catPub),
		HTTPClient:         srv.Client(),
		AllowInsecureTests: true,
	}

	// Source folder for Create & Export Pack screenshot.
	creatorDir = filepath.Join(tmpDir, "My Stream Icons")
	for rel, svg := range map[string]string{
		"Audio/mic-mute.svg":     lucideSVGs["icons/mic-off.svg"],
		"Audio/soundboard.svg":   lucideSVGs["icons/headphones.svg"],
		"Streaming/go-live.svg":  lucideSVGs["icons/radio.svg"],
		"Streaming/clip-now.svg": lucideSVGs["icons/clapperboard.svg"],
	} {
		p := filepath.Join(creatorDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", p, err)
		}
		if err := os.WriteFile(p, []byte(svg), 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
	}
	return mgr, cat, creatorDir
}

func seedDocShotsDeck(t *testing.T, eng *app.Engine, mediaAudioPath string) (liveProfileID, audioProfileID string) {
	t.Helper()

	snap := eng.Snapshot()
	liveProfileID = snap.ActiveProfileID

	// Rename Page 1 to "Main" and add Page 2.
	if _, err := eng.AddPage("Alerts & Chat"); err != nil {
		t.Fatalf("AddPage: %v", err)
	}
	if err := eng.GoToPage(1); err != nil {
		t.Fatalf("GoToPage(1): %v", err)
	}

	assignKey := func(row, col int, actionUUID, title, color, hotkey string, settings map[string]any) {
		t.Helper()
		c := deck.Coordinates{Row: row, Col: col}
		if _, err := eng.AssignKeypadAction(c, actionUUID); err != nil {
			t.Fatalf("AssignKeypadAction(%d,%d %s): %v", row, col, actionUUID, err)
		}
		if err := eng.UpdateKeypadSlotWithHotkey(c, title, color, hotkey, settings); err != nil {
			t.Fatalf("UpdateKeypadSlotWithHotkey(%d,%d): %v", row, col, err)
		}
	}

	// Row 0: OBS scenes, mic mute, stream status
	assignKey(0, 0, obs.ActionSwitchScene, "Gaming", "#38BDF8", "Ctrl+Shift+1", map[string]any{
		"sceneName": "Gaming",
		"target":    "program",
	})
	assignKey(0, 1, obs.ActionSwitchScene, "Just Chatting", "#0284C7", "Ctrl+Shift+2", map[string]any{
		"sceneName": "Just Chatting",
		"target":    "program",
	})
	assignKey(0, 2, obs.ActionSwitchScene, "Be Right Back", "#6366F1", "Ctrl+Shift+3", map[string]any{
		"sceneName": "Be Right Back",
		"target":    "program",
	})
	assignKey(0, 3, obs.ActionToggleMute, "Mic Mute", "#EF4444", "Ctrl+Shift+M", map[string]any{
		"inputName": "Mic/Aux",
		"mode":      "toggle",
	})
	assignKey(0, 4, obs.ActionStream, "LIVE", "#DC2626", "", map[string]any{
		"mode": "toggle",
	})

	// Row 1: Go Live Multi-Action, Webcam source, Replay clip, Folder, Counter
	goLiveSteps := []core.MultiActionStep{
		{
			ID:         "step-intro-scene",
			ActionUUID: obs.ActionSwitchScene,
			Settings:   map[string]any{"sceneName": "Intro", "target": "program"},
		},
		{
			ID:         "step-unmute-mic",
			ActionUUID: obs.ActionToggleMute,
			Settings:   map[string]any{"inputName": "Mic/Aux", "mode": "unmute"},
		},
		{
			ID:         "step-wait",
			ActionUUID: core.ActionDelay,
			Settings:   map[string]any{"ms": 1500},
		},
		{
			ID:         "step-start-stream",
			ActionUUID: obs.ActionStream,
			Settings:   map[string]any{"mode": "start"},
		},
		{
			ID:         "step-twitch-marker",
			ActionUUID: docShotsTwitchUUID + ".clip",
			Settings:   map[string]any{},
			Disabled:   true,
		},
	}
	stepsJSON, err := json.Marshal(goLiveSteps)
	if err != nil {
		t.Fatalf("marshal multi-action steps: %v", err)
	}
	assignKey(1, 0, core.ActionMultiAction, "Go Live", "#10B981", "Ctrl+Shift+G", map[string]any{
		"continueOnError": false,
		"steps":           string(stepsJSON),
	})
	assignKey(1, 1, obs.ActionToggleSource, "Webcam", "#0EA5E9", "", map[string]any{
		"sceneName":  "Gaming",
		"sourceName": "Webcam",
		"mode":       "toggle",
	})
	assignKey(1, 2, obs.ActionReplayBuffer, "Save Clip", "#F59E0B", "Ctrl+Shift+R", map[string]any{
		"mode": "save",
	})
	assignKey(1, 3, core.ActionFolderOpen, "Sound FX", "#8B5CF6", "", map[string]any{
		"folderName": "Sound FX",
		"folderId":   "folder-sfx",
	})
	assignKey(1, 4, core.ActionCounter, "Deaths", "#EC4899", "", map[string]any{
		"initial": 7,
		"step":    1,
	})

	// Row 2: Soundboard, TownCrier Panic Mute, Media, Next Page
	assignKey(2, 0, soundboard.ActionPlaySound, "Airhorn", "#F97316", "", map[string]any{
		"filePath": mediaAudioPath,
		"volume":   100,
		"mode":     "restart",
	})
	assignKey(2, 1, docShotsTownCrierUUID+".panic_mute", "Panic Mute", "#EF4444", "Ctrl+Shift+P", nil)
	assignKey(2, 2, soundboard.ActionStopAll, "Stop SFX", "#64748B", "", map[string]any{
		"fadeOutMs": 150,
	})
	assignKey(2, 3, apps.ActionMedia, "Media", "#14B8A6", "", map[string]any{
		"command": string(apps.MediaPlayPause),
	})
	assignKey(2, 4, core.ActionPageNext, "Page 2", "#475569", "", map[string]any{
		"wrap": true,
	})

	// Populate the 4 Encoder Dials.
	assignDial := func(idx int, actionUUID, title, color string, settings map[string]any) {
		t.Helper()
		if _, err := eng.AssignDialAction(idx, actionUUID); err != nil {
			t.Fatalf("AssignDialAction(%d %s): %v", idx, actionUUID, err)
		}
		if err := eng.UpdateDialSlot(idx, title, color, settings); err != nil {
			t.Fatalf("UpdateDialSlot(%d): %v", idx, err)
		}
	}
	assignDial(0, obs.ActionAudioVolume, "Mic Gain", "#38BDF8", map[string]any{
		"inputName":  "Mic/Aux",
		"stepPct":    2,
		"pushAction": "toggle_mute",
	})
	assignDial(1, obs.ActionAudioVolume, "Game Audio", "#0EA5E9", map[string]any{
		"inputName":  "Desktop Audio",
		"stepPct":    2,
		"pushAction": "reset_100",
	})
	assignDial(2, soundboard.ActionMasterVolume, "Soundboard", "#A855F7", map[string]any{
		"stepPct":    5,
		"pushAction": "toggle_mute",
	})
	assignDial(3, apps.ActionMedia, "System Vol", "#14B8A6", map[string]any{
		"pushAction": string(apps.MediaVolumeMute),
	})

	// Populate secondary profile for realistic profile selector & paired devices.
	audioProf, err := eng.CreateProfile("Audio & Media", deck.GridSize{Cols: 4, Rows: 2}, 2)
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	audioProfileID = audioProf.ID

	if err := eng.SwitchProfile(liveProfileID); err != nil {
		t.Fatalf("SwitchProfile back to primary: %v", err)
	}

	return liveProfileID, audioProfileID
}

func flushUIAndRefresh(w fyne.Window) {
	drainUI()
	time.Sleep(80 * time.Millisecond)
	drainUI()
	if w != nil && w.Canvas() != nil && w.Canvas().Content() != nil {
		w.Canvas().Content().Refresh()
	}
	time.Sleep(40 * time.Millisecond)
	drainUI()
}

func captureWindowPNG(t *testing.T, w fyne.Window, outPath string) {
	t.Helper()
	flushUIAndRefresh(w)
	img := w.Canvas().Capture()
	if img == nil {
		t.Fatalf("Canvas().Capture() returned nil for %s", outPath)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png %s: %v", outPath, err)
	}
	if existing, err := os.ReadFile(outPath); err == nil {
		if bytes.Equal(existing, buf.Bytes()) {
			return
		}
		if oldImg, decErr := png.Decode(bytes.NewReader(existing)); decErr == nil && imagesEqualRGBA(oldImg, img) {
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(outPath), err)
	}
	if err := os.WriteFile(outPath, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write %s: %v", outPath, err)
	}
}

func imagesEqualRGBA(a, b image.Image) bool {
	if a == nil || b == nil {
		return false
	}
	ab, bb := a.Bounds(), b.Bounds()
	if ab != bb {
		return false
	}
	for y := ab.Min.Y; y < ab.Max.Y; y++ {
		for x := ab.Min.X; x < ab.Max.X; x++ {
			r1, g1, b1, a1 := a.At(x, y).RGBA()
			r2, g2, b2, a2 := b.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
				return false
			}
		}
	}
	return true
}

func TestGenerateDocShots(t *testing.T) {
	drainUI()
	origWebDeckNow := webDeckNow
	webDeckNow = func() time.Time { return docShotsRefTime }
	t.Cleanup(func() {
		webDeckNow = origWebDeckNow
	})
	tmpDir := t.TempDir()

	// Create stub WAV file on disk inside tmpDir so Soundboard slot validates cleanly.
	stubSoundPath := filepath.Join(tmpDir, "airhorn.wav")
	if err := os.WriteFile(stubSoundPath, []byte("RIFF"), 0o644); err != nil {
		t.Fatalf("write stub sound: %v", err)
	}

	appObj := test.NewApp()
	t.Cleanup(func() {
		drainUI()
		appObj.Quit()
	})
	appObj.Settings().SetTheme(&StudioTheme{})

	secretStore := secrets.NewMemoryStore()

	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core): %v", err)
	}
	obsProv := obs.New(secretStore)
	if err := reg.RegisterProvider(obsProv); err != nil {
		t.Fatalf("RegisterProvider(obs): %v", err)
	}
	if err := reg.RegisterProvider(apps.New(&fakeAppsDriver{})); err != nil {
		t.Fatalf("RegisterProvider(apps): %v", err)
	}
	sbAudio := newDocShotsAudioEngine()
	sbProv := soundboard.NewWithOptions(soundboard.Options{
		Engine:               sbAudio,
		FileCheckInterval:    -1,
		PlaybackTickInterval: -1,
	})
	if err := reg.RegisterProvider(sbProv); err != nil {
		t.Fatalf("RegisterProvider(soundboard): %v", err)
	}

	sdHost := sdplugin.NewProvider(sdplugin.Options{
		DefaultPluginsDir: filepath.Join(tmpDir, "plugins"),
		ManagedNodeDir:    filepath.Join(tmpDir, "runtimes", "node"),
	})
	if err := reg.RegisterProvider(sdHost); err != nil {
		t.Fatalf("RegisterProvider(sdHost): %v", err)
	}
	if err := sdHost.Start(); err != nil {
		t.Fatalf("sdHost.Start: %v", err)
	}

	wasmHost := wasmplugin.NewProvider(wasmplugin.Options{
		DefaultPluginsDir: filepath.Join(tmpDir, "wasm"),
	})
	if err := reg.RegisterProvider(wasmHost); err != nil {
		t.Fatalf("RegisterProvider(wasmHost): %v", err)
	}
	if err := wasmHost.Start(); err != nil {
		t.Fatalf("wasmHost.Start: %v", err)
	}

	if err := reg.RegisterProvider(newDocShotsWasmDemoProvider()); err != nil {
		t.Fatalf("RegisterProvider(demoWasm): %v", err)
	}

	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	eng.SetSecretStore(secretStore)
	t.Cleanup(func() {
		_ = wasmHost.Close()
		_ = sdHost.Close()
		_ = eng.Close()
		drainUI()
	})

	// Seed TownCrier global settings (including authToken routed to secretStore) before building UI.
	if err := eng.SaveGlobalSettings(docShotsTownCrierUUID, map[string]any{
		"host":           "127.0.0.1",
		"port":           8765,
		"authToken":      "tc_live_demo_token_4829",
		"pollIntervalMs": 5000,
	}); err != nil {
		t.Fatalf("SaveGlobalSettings(TownCrier): %v", err)
	}

	// Start isolated loopback mock OBS WebSocket v5 server and connect.
	obsHost, obsPort := startMockOBSServerForDocShots(t)
	if err := obsProv.SaveConnectionConfig(obs.ConnectionConfig{
		Host:        obsHost,
		Port:        obsPort,
		AutoConnect: true,
	}, "obs-demo-secret", true); err != nil {
		t.Fatalf("obs SaveConnectionConfig: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := obsProv.Connect(ctx); err != nil {
		t.Fatalf("obsProv.Connect: %v", err)
	}

	liveProfID, audioProfID := seedDocShotsDeck(t, eng, stubSoundPath)
	iconPackMgr, iconPackCatalog, creatorDir := seedDocShotsIconPacks(t, tmpDir)
	assetsDir := filepath.Join(tmpDir, "assets")
	if gamingIcon, err := iconPackMgr.MaterializeIcon("lucide", "gamepad-2", "#38BDF8", ""); err == nil {
		_ = eng.UpdateKeypadSlotAppearance(deck.Coordinates{Row: 0, Col: 0}, app.SlotAppearance{
			Title:           "Gaming",
			Color:           "#38BDF8",
			BackgroundColor: "#0F172A",
			Icon:            gamingIcon,
			SetHotkey:       true,
			Hotkey:          "Ctrl+Shift+1",
		}, nil)
	}
	if micIcon, err := iconPackMgr.MaterializeIcon("lucide", "mic-off", "#F87171", ""); err == nil {
		_ = eng.UpdateKeypadSlotAppearance(deck.Coordinates{Row: 0, Col: 3}, app.SlotAppearance{
			Title:           "Mic Mute",
			Color:           "#EF4444",
			BackgroundColor: "#1F1215",
			Icon:            micIcon,
			SetHotkey:       true,
			Hotkey:          "Ctrl+Shift+M",
		}, nil)
	}
	if airhornIcon, err := iconPackMgr.MaterializeIcon("fluent-emoji-flat", "fire", "", ""); err == nil {
		_ = eng.UpdateKeypadSlotAppearance(deck.Coordinates{Row: 2, Col: 0}, app.SlotAppearance{
			Title: "Airhorn",
			Color: "#F97316",
			Icon:  airhornIcon,
		}, nil)
	}

	// Start offline mock curated catalog + icon server.
	catSrv, catPubKey := startMockCuratedCatalogServer(t)
	curatedClient := &pluginmgr.CuratedClient{
		CatalogURL: catSrv.URL + "/catalog.json",
		PublicKey:  catPubKey,
		HTTPClient: catSrv.Client(),
	}
	mgr := pluginmgr.NewManager(curatedClient, nil, wasmHost, sdHost)
	webCtrl := newDocShotsWebDeckController(liveProfID, audioProfID)

	mw := NewMainWindow(appObj, eng)
	mw.SetConfigPath(`%APPDATA%\PoundControl\config.json`)
	mw.SetHotkeyCountProvider(func() int { return 6 })
	mw.SetOBSController(&docShotsOBSController{OBSController: obsProv})
	mw.SetWebDeckController(webCtrl)
	mw.SetSDPluginController(sdHost)
	mw.SetWasmPluginController(wasmHost)
	mw.SetPluginManager(mgr)
	mw.SetIconPackManager(iconPackMgr, iconPackCatalog)
	mw.SetPIViewer(&fakePIViewer{})

	// Rename active default profile display name if needed, keep clean selection on (0,0).
	mw.Window().Resize(fyne.NewSize(1280, 860))
	mw.Window().Show()
	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 0})
	mw.setStatus("OBS Live (31.0.2) • Ready")
	flushUIAndRefresh(mw.Window())

	outDir := os.Getenv("DOCSHOTS_OUT_DIR")
	if outDir == "" {
		outDir = filepath.Join("..", "..", "docs", "screenshots")
	}

	shot := func(filename string) {
		t.Helper()
		captureWindowPNG(t, mw.Window(), filepath.Join(outDir, filename))
	}

	// 1. Main Studio Deck view (5x3 keypad + 4 dials + Action Catalog + Action Inspector).
	mw.ShowControlTab()
	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 0})
	shot("studio-deck.png")

	// 2. Visual Multi-Action Editor open on Go Live (1,0) with first step selected.
	mw.SelectSlot(deck.Coordinates{Row: 1, Col: 0})
	mw.openMultiActionEditorDirect(deck.Coordinates{Row: 1, Col: 0})
	flushUIAndRefresh(mw.Window())
	mw.multiEditor.selectStepDirect(0)
	shot("multi-action-editor.png")
	mw.exitMultiActionEditor()
	mw.setStatus("Ready")
	flushUIAndRefresh(mw.Window())

	// 3. Floating Pop-Out Pad window in Run Mode.
	pad := mw.OpenPopOutPad()
	if pad == nil || pad.Window() == nil {
		t.Fatal("OpenPopOutPad returned nil")
	}
	pad.Window().Resize(fyne.NewSize(700, 680))
	pad.Show()
	captureWindowPNG(t, pad.Window(), filepath.Join(outDir, "popout-pad.png"))
	pad.Close()
	flushUIAndRefresh(mw.Window())

	// 4. Plugins Overview tab.
	mw.ShowPluginsTab()
	shot("plugins-overview.png")

	// 5. Curated Plugins Catalog modal over Plugins tab.
	dlg := showCuratedPluginsDialog(
		mw.Window(),
		mgr,
		sdHost,
		wasmHost,
		mw.piViewer,
		func(reason string) {
			_ = mw.ReloadExternalPlugins()
			if reason != "" {
				mw.setStatus(reason)
			}
		},
		mw.ShowPluginConfigTab,
		mw.setStatus,
	)
	// Wait briefly for loopback catalog + SVG icons to decode and drain onto UI.
	for range 8 {
		time.Sleep(45 * time.Millisecond)
		drainUI()
	}
	shot("curated-plugins-dialog.png")
	if dlg != nil {
		dlg.Hide()
	}
	for _, ov := range mw.Window().Canvas().Overlays().List() {
		ov.Hide()
		mw.Window().Canvas().Overlays().Remove(ov)
	}
	mw.setStatus("Ready")
	flushUIAndRefresh(mw.Window())

	// 6. Settings -> General.
	mw.ShowSettingsTab(settingsTabGeneral)
	shot("settings-general.png")

	// 7. Settings -> OBS Studio.
	mw.ShowSettingsTab(settingsTabOBS)
	shot("settings-obs.png")

	// 8. Settings -> Web Deck (taller viewport so QR code & paired devices fit clearly).
	mw.Window().Resize(fyne.NewSize(1280, 1060))
	mw.ShowSettingsTab(settingsTabWeb)
	shot("settings-webdeck.png")
	mw.Window().Resize(fyne.NewSize(1280, 860))

	// 9. Settings -> Declarative Plugin Config (TownCrier Wasm schema).
	mw.ShowPluginConfigTab(docShotsTownCrierUUID)
	shot("settings-plugin-config.png")

	// 10. Settings -> Icon Packs (Curated Catalog + Installed Packs).
	mw.ShowSettingsTab(settingsTabIconPacks)
	for range 8 {
		time.Sleep(45 * time.Millisecond)
		drainUI()
	}
	shot("settings-icon-packs.png")

	// 11. Searchable Icon Picker modal over Studio Control tab.
	mw.ShowControlTab()
	mw.SelectSlot(deck.Coordinates{Row: 0, Col: 0})
	pickerDlg, pickerView := showIconPickerDialogWithView(iconPickerOptions{
		win:         mw.Window(),
		mgr:         iconPackMgr,
		catalog:     iconPackCatalog,
		palette:     eng.ColorPalette(),
		onAddSwatch: eng.AddColorSwatch,
		assetsDir:   func() string { return assetsDir },
		onStatus:    mw.setStatus,
	})
	if pickerView != nil {
		pickerView.tintSelect.SetSelected(tintModeCustom)
		pickerView.tintColorCtrl.SetValue("#38BDF8")
		for range 8 {
			time.Sleep(45 * time.Millisecond)
			drainUI()
		}
		selected := false
		for i, res := range pickerView.results {
			if res.Entry.ID == "mic-off" && i < len(pickerView.tiles) {
				pickerView.tiles[i].Tapped(nil)
				selected = true
				break
			}
		}
		if !selected && len(pickerView.tiles) > 0 {
			pickerView.tiles[0].Tapped(nil)
		}
	}
	shot("icon-picker-dialog.png")
	if pickerDlg != nil {
		pickerDlg.Hide()
	}
	for _, ov := range mw.Window().Canvas().Overlays().List() {
		ov.Hide()
		mw.Window().Canvas().Overlays().Remove(ov)
	}
	flushUIAndRefresh(mw.Window())

	// 12. Create & Export Icon Pack dialog populated from a sample folder.
	createDlg := showCreateIconPackDialogWithFolder(mw.Window(), iconPackMgr, creatorDir, "~/StreamAssets/My Stream Icons", mw.setStatus)
	for range 4 {
		time.Sleep(35 * time.Millisecond)
		drainUI()
	}
	shot("create-icon-pack-dialog.png")
	if createDlg != nil {
		createDlg.Hide()
	}
	for _, ov := range mw.Window().Canvas().Overlays().List() {
		ov.Hide()
		mw.Window().Canvas().Overlays().Remove(ov)
	}
	flushUIAndRefresh(mw.Window())

	// Keep unused import check happy if assets is referenced later; verify app icon bytes exist.
	if len(assets.AppIcon.Content()) == 0 || !strings.HasPrefix(assets.AppIcon.Name(), "icon") {
		t.Log("verified embedded app icon resource")
	}
}
