//go:build docshots

package webdeck

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/mrpoundsign/PoundControl/internal/app"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/apps"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/core"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/obs"
	"github.com/mrpoundsign/PoundControl/pkg/builtin/soundboard"
	"github.com/mrpoundsign/PoundControl/pkg/deck"
	"github.com/mrpoundsign/PoundControl/pkg/plugin"
	"github.com/mrpoundsign/PoundControl/pkg/secrets"
)

type webDeckDocShotsAppsDriver struct{}

func (*webDeckDocShotsAppsDriver) Exec(context.Context, apps.ExecRequest) error     { return nil }
func (*webDeckDocShotsAppsDriver) OpenURL(context.Context, string) error            { return nil }
func (*webDeckDocShotsAppsDriver) TypeText(context.Context, string) error           { return nil }
func (*webDeckDocShotsAppsDriver) SendHotkey(context.Context, apps.Chord) error     { return nil }
func (*webDeckDocShotsAppsDriver) SendMedia(context.Context, apps.MediaCommand) error { return nil }

type webDeckDocShotsAudioEngine struct {
	mu           sync.Mutex
	outputDevice string
	masterVol    float32
	muted        bool
}

func newWebDeckDocShotsAudioEngine() *webDeckDocShotsAudioEngine {
	return &webDeckDocShotsAudioEngine{
		outputDevice: "VB-Cable Input (VB-Audio Virtual Cable)",
		masterVol:    0.80,
	}
}

func (e *webDeckDocShotsAudioEngine) ListOutputDevices() ([]soundboard.OutputDevice, error) {
	return []soundboard.OutputDevice{
		{ID: "", Name: soundboard.SystemDefaultDevice, IsDefault: false},
		{ID: "mock-vbcable", Name: "VB-Cable Input (VB-Audio Virtual Cable)", IsDefault: true},
	}, nil
}
func (e *webDeckDocShotsAudioEngine) SetOutputDevice(deviceName string) error {
	e.mu.Lock()
	e.outputDevice = deviceName
	e.mu.Unlock()
	return nil
}
func (e *webDeckDocShotsAudioEngine) OutputDevice() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.outputDevice
}
func (e *webDeckDocShotsAudioEngine) Play(string, *soundboard.Clip, float32) (uint64, error) {
	return 1, nil
}
func (e *webDeckDocShotsAudioEngine) StopSlot(string, time.Duration)            {}
func (e *webDeckDocShotsAudioEngine) StopOthers(string, time.Duration)          {}
func (e *webDeckDocShotsAudioEngine) StopAll(time.Duration)                     {}
func (e *webDeckDocShotsAudioEngine) ActiveForSlot(string) (int, time.Duration) { return 0, 0 }
func (e *webDeckDocShotsAudioEngine) TotalActive() int                          { return 0 }
func (e *webDeckDocShotsAudioEngine) SetMasterVolume(vol float32) {
	e.mu.Lock()
	e.masterVol = vol
	e.mu.Unlock()
}
func (e *webDeckDocShotsAudioEngine) MasterVolume() float32 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.masterVol
}
func (e *webDeckDocShotsAudioEngine) SetMuted(muted bool) {
	e.mu.Lock()
	e.muted = muted
	e.mu.Unlock()
}
func (e *webDeckDocShotsAudioEngine) IsMuted() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.muted
}
func (e *webDeckDocShotsAudioEngine) SetMaxVoices(int)     {}
func (e *webDeckDocShotsAudioEngine) SetOnChange(func())   {}
func (e *webDeckDocShotsAudioEngine) Close() error         { return nil }

func startWebDeckMockOBSServer(t *testing.T) (host string, port int) {
	t.Helper()
	var mu sync.Mutex
	programScene := "Gaming"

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
						},
					}
				case "GetInputList":
					data = map[string]any{
						"inputs": []map[string]any{
							{"inputName": "Mic/Aux"},
							{"inputName": "Desktop Audio"},
						},
					}
				case "GetInputMute":
					data = map[string]any{"inputMuted": false}
				case "GetInputVolume":
					inputName, _ := req.D.RequestData["inputName"].(string)
					mul := 0.729
					if inputName == "Desktop Audio" {
						mul = 0.275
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

func seedWebDeckDocShotsEngine(t *testing.T, eng *app.Engine, stubSoundPath string) {
	t.Helper()
	assignKey := func(row, col int, actionUUID, title, color string, settings map[string]any) {
		t.Helper()
		c := deck.Coordinates{Row: row, Col: col}
		if _, err := eng.AssignKeypadAction(c, actionUUID); err != nil {
			t.Fatalf("AssignKeypadAction(%d,%d): %v", row, col, err)
		}
		if err := eng.UpdateKeypadSlot(c, title, color, settings); err != nil {
			t.Fatalf("UpdateKeypadSlot(%d,%d): %v", row, col, err)
		}
	}

	assignKey(0, 0, obs.ActionSwitchScene, "Gaming", "#38BDF8", map[string]any{"sceneName": "Gaming", "target": "program"})
	assignKey(0, 1, obs.ActionSwitchScene, "Just Chatting", "#0284C7", map[string]any{"sceneName": "Just Chatting", "target": "program"})
	assignKey(0, 2, obs.ActionSwitchScene, "Be Right Back", "#6366F1", map[string]any{"sceneName": "Be Right Back", "target": "program"})
	assignKey(0, 3, obs.ActionToggleMute, "Mic Mute", "#EF4444", map[string]any{"inputName": "Mic/Aux", "mode": "toggle"})
	assignKey(0, 4, obs.ActionStream, "LIVE", "#DC2626", map[string]any{"mode": "toggle"})

	assignKey(1, 0, core.ActionMultiAction, "Go Live", "#10B981", map[string]any{"steps": "[]"})
	assignKey(1, 1, obs.ActionToggleSource, "Webcam", "#0EA5E9", map[string]any{"sceneName": "Gaming", "sourceName": "Webcam", "mode": "toggle"})
	assignKey(1, 2, obs.ActionReplayBuffer, "Save Clip", "#F59E0B", map[string]any{"mode": "save"})
	assignKey(1, 3, core.ActionFolderOpen, "Sound FX", "#8B5CF6", map[string]any{"folderName": "Sound FX", "folderId": "folder-sfx"})
	assignKey(1, 4, core.ActionCounter, "Deaths", "#EC4899", map[string]any{"initial": 7, "step": 1})

	assignKey(2, 0, soundboard.ActionPlaySound, "Airhorn", "#F97316", map[string]any{"filePath": stubSoundPath, "volume": 100, "mode": "restart"})
	assignKey(2, 1, obs.ActionRecord, "Record", "#EF4444", map[string]any{"mode": "toggle"})
	assignKey(2, 2, soundboard.ActionStopAll, "Stop SFX", "#64748B", map[string]any{"fadeOutMs": 150})
	assignKey(2, 3, apps.ActionMedia, "Play / Pause", "#14B8A6", map[string]any{"command": string(apps.MediaPlayPause)})
	assignKey(2, 4, core.ActionPageNext, "Page 2 ->", "#475569", map[string]any{"wrap": true})

	assignDial := func(idx int, actionUUID, title, color string, settings map[string]any) {
		t.Helper()
		if _, err := eng.AssignDialAction(idx, actionUUID); err != nil {
			t.Fatalf("AssignDialAction(%d): %v", idx, err)
		}
		if err := eng.UpdateDialSlot(idx, title, color, settings); err != nil {
			t.Fatalf("UpdateDialSlot(%d): %v", idx, err)
		}
	}
	assignDial(0, obs.ActionAudioVolume, "Mic Gain", "#38BDF8", map[string]any{"inputName": "Mic/Aux", "stepPct": 2, "pushAction": "toggle_mute"})
	assignDial(1, obs.ActionAudioVolume, "Game Audio", "#0EA5E9", map[string]any{"inputName": "Desktop Audio", "stepPct": 2, "pushAction": "reset_100"})
	assignDial(2, soundboard.ActionMasterVolume, "Soundboard", "#A855F7", map[string]any{"stepPct": 5, "pushAction": "toggle_mute"})
	assignDial(3, apps.ActionMedia, "System Vol", "#14B8A6", map[string]any{"pushAction": string(apps.MediaVolumeMute)})
}

func findHeadlessBrowserBinary() string {
	if custom := strings.TrimSpace(os.Getenv("DOCSHOTS_CHROME_BIN")); custom != "" {
		return custom
	}
	candidates := []string{"chrome", "chrome.exe", "msedge", "msedge.exe", "google-chrome", "chromium", "chromium-browser"}
	for _, name := range candidates {
		if path, err := exec.LookPath(name); err == nil && path != "" {
			return path
		}
	}
	if runtime.GOOS == "windows" {
		winPaths := []string{
			filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		}
		for _, p := range winPaths {
			if p != "" {
				if _, err := os.Stat(p); err == nil {
					return p
				}
			}
		}
	}
	return ""
}

func TestGenerateWebDeckDocShots(t *testing.T) {
	browserBin := findHeadlessBrowserBinary()
	if browserBin == "" {
		t.Fatal("no Chrome/Edge/Chromium binary found (set DOCSHOTS_CHROME_BIN)")
	}

	tmpDir := t.TempDir()
	stubSoundPath := filepath.Join(tmpDir, "airhorn.wav")
	if err := os.WriteFile(stubSoundPath, []byte("RIFF"), 0o600); err != nil {
		t.Fatalf("write stub sound: %v", err)
	}

	secretStore := secrets.NewMemoryStore()
	reg := plugin.NewRegistry()
	if err := reg.RegisterProvider(core.New()); err != nil {
		t.Fatalf("RegisterProvider(core): %v", err)
	}
	obsProv := obs.New(secretStore)
	if err := reg.RegisterProvider(obsProv); err != nil {
		t.Fatalf("RegisterProvider(obs): %v", err)
	}
	if err := reg.RegisterProvider(apps.New(&webDeckDocShotsAppsDriver{})); err != nil {
		t.Fatalf("RegisterProvider(apps): %v", err)
	}
	sbProv := soundboard.NewWithOptions(soundboard.Options{
		Engine:               newWebDeckDocShotsAudioEngine(),
		FileCheckInterval:    -1,
		PlaybackTickInterval: -1,
	})
	if err := reg.RegisterProvider(sbProv); err != nil {
		t.Fatalf("RegisterProvider(soundboard): %v", err)
	}

	eng, err := app.NewEngine(deck.NewMemoryStore(nil), reg)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	eng.SetSecretStore(secretStore)
	t.Cleanup(func() { _ = eng.Close() })

	obsHost, obsPort := startWebDeckMockOBSServer(t)
	if err := obsProv.SaveConnectionConfig(obs.ConnectionConfig{Host: obsHost, Port: obsPort}, "", false); err != nil {
		t.Fatalf("obs SaveConnectionConfig: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := obsProv.Connect(ctx); err != nil {
		t.Fatalf("obsProv.Connect: %v", err)
	}

	seedWebDeckDocShotsEngine(t, eng, stubSoundPath)

	srv := NewServer(eng, secretStore)
	t.Cleanup(func() { _ = srv.Close() })

	clientPub, clientPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	clientPubB64 := base64.StdEncoding.EncodeToString(clientPub)
	clientSeedB64 := base64.StdEncoding.EncodeToString(clientPriv.Seed())

	cfg := srv.Config()
	cfg.Enabled = false
	cfg.BindMode = BindLocalhost
	cfg.Devices = []PairedDevice{
		{
			ID:          "docshot-pixel",
			Name:        "Pixel 9 Pro (Android)",
			PublicKey:   clientPubB64,
			Fingerprint: PublicKeyFingerprint(clientPub),
			PairedAt:    time.Now().UTC().Format(time.RFC3339),
			LastSeen:    time.Now().UTC().Format(time.RFC3339),
		},
	}
	if err := srv.SaveConfig(cfg); err != nil {
		t.Fatalf("srv.SaveConfig: %v", err)
	}
	savedCfg := srv.Config()

	authRecordBytes, err := json.Marshal(map[string]string{
		"hostId":          savedCfg.HostID,
		"hostName":        "PoundControl Studio",
		"hostPublicKey":   savedCfg.HostPublicKey,
		"deviceId":        "docshot-pixel",
		"deviceName":      "Pixel 9 Pro (Android)",
		"clientSeed":      clientSeedB64,
		"clientPublicKey": clientPubB64,
	})
	if err != nil {
		t.Fatalf("marshal auth record: %v", err)
	}
	authJSONLiteral, err := json.Marshal(string(authRecordBytes))
	if err != nil {
		t.Fatalf("marshal auth literal: %v", err)
	}

	bridgeJS := "window.PoundControlNative = {\n" +
		"  isNativeApp: function() { return true; },\n" +
		"  getOrientation: function() { return 'landscape'; },\n" +
		"  setOrientation: function() {},\n" +
		"  openScanner: function() {},\n" +
		"  openSetup: function() {},\n" +
		"  getDeviceName: function() { return 'Pixel 9 Pro'; },\n" +
		"  getAuthRecord: function() { return " + string(authJSONLiteral) + "; },\n" +
		"  saveAuthRecord: function() {},\n" +
		"  clearAuthRecord: function() {}\n" +
		"};\n"

	inner := srv.routes()
	wrapper := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/docshots-bridge.js" {
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write([]byte(bridgeJS))
			return
		}
		if r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/index.html") {
			rec := httptest.NewRecorder()
			inner.ServeHTTP(rec, r)
			for k, vals := range rec.Header() {
				if strings.EqualFold(k, "Content-Length") {
					continue
				}
				for _, v := range vals {
					w.Header().Add(k, v)
				}
			}
			body := strings.Replace(
				rec.Body.String(),
				`<script src="/crypto.js" defer></script>`,
				`<script src="/docshots-bridge.js" defer></script>`+"\n  "+`<script src="/crypto.js" defer></script>`,
				1,
			)
			w.WriteHeader(rec.Code)
			_, _ = w.Write([]byte(body))
			return
		}
		inner.ServeHTTP(w, r)
	})

	ts := httptest.NewServer(wrapper)
	t.Cleanup(ts.Close)

	outDir := os.Getenv("DOCSHOTS_OUT_DIR")
	if outDir == "" {
		outDir = filepath.Join("..", "..", "docs", "screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}
	outPath, err := filepath.Abs(filepath.Join(outDir, "android-deck.png"))
	if err != nil {
		t.Fatalf("abs outPath: %v", err)
	}

	chromeProfileDir := filepath.Join(tmpDir, "chrome-profile")
	cmd := exec.CommandContext(
		context.Background(),
		browserBin,
		"--headless=new",
		"--disable-gpu",
		"--no-sandbox",
		"--disable-extensions",
		"--no-first-run",
		"--no-default-browser-check",
		"--hide-scrollbars",
		"--user-data-dir="+chromeProfileDir,
		"--window-size=920,560",
		"--force-device-scale-factor=2",
		"--virtual-time-budget=3500",
		"--screenshot="+outPath,
		ts.URL+"/",
	)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("headless browser screenshot failed (%v): %s", runErr, string(out))
	}

	f, err := os.Open(outPath)
	if err != nil {
		t.Fatalf("open generated screenshot %s: %v", outPath, err)
	}
	defer func() { _ = f.Close() }()
	cfgImg, err := png.DecodeConfig(f)
	if err != nil {
		t.Fatalf("decode PNG %s: %v", outPath, err)
	}
	if cfgImg.Width < 100 || cfgImg.Height < 100 {
		t.Fatalf("unexpected PNG dimensions %dx%d", cfgImg.Width, cfgImg.Height)
	}
}
