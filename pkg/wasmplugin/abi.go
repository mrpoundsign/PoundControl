// Package wasmplugin hosts sandboxed, OS-agnostic WebAssembly (.wasm) plugins using pure-Go wazero.
package wasmplugin

import (
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrpoundsign/PoundControl/pkg/deck"
	"github.com/mrpoundsign/PoundControl/pkg/plugin"
)

const (
	// HostPluginUUID is the Engine GlobalSettings namespace storing WebAssembly plugin search paths.
	HostPluginUUID = "com.github.mrpoundsign.poundcontrol.wasm"

	// HostModuleName is the Wasm import module name exported to plugins by PoundControl.
	HostModuleName = "poundcontrol"

	maxMemoryPages             = 512 // 32 MiB linear memory cap per plugin module
	defaultCallTimeout         = 20 * time.Second
	maxHTTPResponseBytes       = 256 * 1024
	maxHTTPTimeout             = 15 * time.Second
	defaultHTTPTimeout         = 10 * time.Second
	httpCallHeadroom           = 500 * time.Millisecond
	minEffectiveHTTPTimeout    = 50 * time.Millisecond
	minTimerInterval           = 250 * time.Millisecond
	maxTimersPerPlugin         = 16
	maxGuestPayloadBytes       = 4 * 1024 * 1024
	defaultHealthyRestartReset = 60 * time.Second

	maxWSConnsPerPlugin     = 4
	maxWSMessageBytes       = 1024 * 1024 // 1 MiB
	defaultWSDialTimeout    = 10 * time.Second
	maxWSDialTimeout        = 15 * time.Second
	wsWriteTimeout          = 5 * time.Second
	maxDynamicOptionKeys    = 32
	maxDynamicOptionsPerKey = 2000
)

var defaultRestartBackoffs = []time.Duration{
	2 * time.Second,
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
}

// GuestManifest is the JSON manifest returned by a Wasm plugin's pc_manifest export.
type GuestManifest struct {
	UUID                 string                `json:"uuid"`
	Name                 string                `json:"name"`
	Version              string                `json:"version"`
	Author               string                `json:"author,omitempty"`
	Description          string                `json:"description,omitempty"`
	Icon                 string                `json:"icon,omitempty"`
	CategoryIcon         string                `json:"categoryIcon,omitempty"`
	Permissions          GuestPermissions      `json:"permissions,omitzero"`
	GlobalSettingsSchema []plugin.SettingField `json:"globalSettingsSchema,omitempty"`
	Actions              []GuestAction         `json:"actions"`
}

// GuestPermissions declares explicit sandbox capabilities requested by a Wasm plugin.
type GuestPermissions struct {
	AllowedHosts []string `json:"allowedHosts,omitempty"`
}

// GuestAction describes an action exposed by a Wasm plugin.
type GuestAction struct {
	UUID           string                `json:"uuid"`
	Name           string                `json:"name"`
	Category       string                `json:"category,omitempty"`
	Tooltip        string                `json:"tooltip,omitempty"`
	Icon           string                `json:"icon,omitempty"`
	DefaultTitle   string                `json:"defaultTitle,omitempty"`
	DefaultColor   string                `json:"defaultColor,omitempty"`
	DefaultImage   string                `json:"defaultImage,omitempty"`
	HideTitle      bool                  `json:"hideTitle,omitempty"`
	Hidden         bool                  `json:"hidden,omitempty"`
	Controllers    []deck.ControllerType `json:"controllers,omitempty"`
	SettingsSchema []plugin.SettingField `json:"settingsSchema,omitempty"`
}

// GuestHTTPRequest is passed as JSON from a Wasm plugin to pc_http_request.
type GuestHTTPRequest struct {
	Method    string            `json:"method,omitempty"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      string            `json:"body,omitempty"`
	TimeoutMs int               `json:"timeoutMs,omitempty"`
}

// GuestHTTPResponse is returned as JSON from pc_http_request back into guest memory.
type GuestHTTPResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// GuestWSConnectRequest is passed as JSON from a Wasm plugin to pc_ws_connect.
type GuestWSConnectRequest struct {
	ConnID    string            `json:"connId"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	TimeoutMs int               `json:"timeoutMs,omitempty"`
}

// GuestWSEvent is dispatched to a Wasm plugin's pc_on_ws_event export on socket lifecycle or messages.
type GuestWSEvent struct {
	ConnID string `json:"connId"`
	Event  string `json:"event"` // "open", "message", "error", "closed"
	Data   string `json:"data,omitempty"`
	Error  string `json:"error,omitempty"`
}

// GuestTimerEvent is dispatched to a Wasm plugin's pc_on_timer export when a host interval fires.
type GuestTimerEvent struct {
	TimerID string `json:"timerId"`
	Context string `json:"context"`
}

// GuestNavCommand lets a Wasm plugin request page, folder, or profile navigation.
type GuestNavCommand struct {
	Action     string `json:"action"` // "nextPage", "prevPage", "goToPage", "openFolder", "closeFolder", "switchProfile"
	Page       int    `json:"page,omitempty"`
	FolderID   string `json:"folderId,omitempty"`
	FolderName string `json:"folderName,omitempty"`
	ProfileRef string `json:"profileRef,omitempty"`
}

// GuestConfigActionEvent is dispatched to a Wasm plugin's pc_on_config_action export
// when the user clicks a FieldButton in the plugin's Settings tab.
type GuestConfigActionEvent struct {
	Action   string         `json:"action"`
	Settings map[string]any `json:"settings,omitempty"`
}

func (ga GuestAction) toPluginAction(pluginUUID, defaultCategory, pluginDir string) plugin.ActionDescriptor {
	ctrls := make([]deck.ControllerType, len(ga.Controllers))
	copy(ctrls, ga.Controllers)
	if len(ctrls) == 0 {
		ctrls = []deck.ControllerType{deck.ControllerKeypad}
	}
	schema := make([]plugin.SettingField, len(ga.SettingsSchema))
	copy(schema, ga.SettingsSchema)

	cat := strings.TrimSpace(ga.Category)
	if cat == "" {
		cat = defaultCategory
	}
	return plugin.ActionDescriptor{
		UUID:           strings.TrimSpace(ga.UUID),
		PluginUUID:     strings.TrimSpace(pluginUUID),
		Name:           strings.TrimSpace(ga.Name),
		Category:       cat,
		Tooltip:        strings.TrimSpace(ga.Tooltip),
		Icon:           sanitizeWasmImageURI(ga.Icon, pluginDir),
		DefaultTitle:   strings.TrimSpace(ga.DefaultTitle),
		DefaultColor:   strings.TrimSpace(ga.DefaultColor),
		DefaultImage:   sanitizeWasmImageURI(ga.DefaultImage, pluginDir),
		HideTitle:      ga.HideTitle,
		Hidden:         ga.Hidden,
		Controllers:    ctrls,
		SettingsSchema: schema,
		Provider:       plugin.ProviderWasm,
	}
}

func (gm GuestManifest) toPluginManifest(pluginDir string) plugin.Manifest {
	actions := make([]plugin.ActionDescriptor, 0, len(gm.Actions))
	for _, ga := range gm.Actions {
		actions = append(actions, ga.toPluginAction(gm.UUID, gm.Name, pluginDir))
	}
	var globalSchema []plugin.SettingField
	if len(gm.GlobalSettingsSchema) > 0 {
		globalSchema = make([]plugin.SettingField, len(gm.GlobalSettingsSchema))
		copy(globalSchema, gm.GlobalSettingsSchema)
	}
	return plugin.Manifest{
		UUID:                 strings.TrimSpace(gm.UUID),
		Name:                 strings.TrimSpace(gm.Name),
		Version:              strings.TrimSpace(gm.Version),
		Author:               strings.TrimSpace(gm.Author),
		Description:          strings.TrimSpace(gm.Description),
		Icon:                 sanitizeWasmImageURI(gm.Icon, pluginDir),
		CategoryIcon:         sanitizeWasmImageURI(gm.CategoryIcon, pluginDir),
		Provider:             plugin.ProviderWasm,
		GlobalSettingsSchema: globalSchema,
		Actions:              actions,
	}
}

// sanitizeWasmImageURI restricts Wasm plugin image URIs to inline data:image/* URIs
// or relative paths that stay strictly within pluginDir without escaping via ".." or symlinks.
func sanitizeWasmImageURI(raw, pluginDir string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "data:image/") {
		return trimmed
	}
	// Reject schemes (file:, http:, https:, non-image data:), Windows drive letters, UNC/absolute paths.
	if strings.Contains(trimmed, ":") ||
		strings.HasPrefix(trimmed, "/") ||
		strings.HasPrefix(trimmed, `\`) ||
		filepath.IsAbs(trimmed) {
		return ""
	}
	dirTrimmed := strings.TrimSpace(pluginDir)
	if dirTrimmed == "" {
		return ""
	}
	baseAbs, err := filepath.Abs(dirTrimmed)
	if err != nil {
		return ""
	}
	joined := filepath.Clean(filepath.Join(baseAbs, filepath.FromSlash(trimmed)))
	if !isSubpath(baseAbs, joined, false) {
		return ""
	}
	if evalBase, err := filepath.EvalSymlinks(baseAbs); err == nil {
		if evalTarget, err := filepath.EvalSymlinks(joined); err == nil {
			if !isSubpath(evalBase, evalTarget, false) {
				return ""
			}
		} else if evalParent, err := filepath.EvalSymlinks(filepath.Dir(joined)); err == nil {
			if !isSubpath(evalBase, evalParent, true) {
				return ""
			}
		}
	}
	return joined
}

func isSubpath(baseDir, target string, allowEqual bool) bool {
	rel, err := filepath.Rel(baseDir, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return allowEqual
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// isHostAllowed verifies rawURL uses http/https and matches at least one explicit entry in allowedHosts.
// Patterns accept exact hostnames ("api.example.com"), host:port ("127.0.0.1:8080"), or wildcard subdomains ("*.example.com").
func isHostAllowed(rawURL string, allowedHosts []string) bool {
	return isURLHostAllowed(rawURL, allowedHosts, "http", "https")
}

// isWSHostAllowed verifies rawURL uses ws/wss and matches at least one explicit entry in allowedHosts.
func isWSHostAllowed(rawURL string, allowedHosts []string) bool {
	return isURLHostAllowed(rawURL, allowedHosts, "ws", "wss")
}

func isURLHostAllowed(rawURL string, allowedHosts []string, allowedSchemes ...string) bool {
	if len(allowedHosts) == 0 {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if !slices.Contains(allowedSchemes, scheme) {
		return false
	}
	hostname := strings.ToLower(parsed.Hostname())
	urlPort := parsed.Port()
	if hostname == "" || parsed.User != nil {
		return false
	}

	for _, rawPattern := range allowedHosts {
		pat := strings.ToLower(strings.TrimSpace(rawPattern))
		if pat == "" {
			continue
		}
		switch {
		case strings.HasPrefix(pat, "*."):
			suffix := pat[1:] // ".example.com"
			if len(hostname) > len(suffix) && strings.HasSuffix(hostname, suffix) {
				return true
			}
		default:
			if patHost, patPort, splitErr := net.SplitHostPort(pat); splitErr == nil && patHost != "" && patPort != "" {
				if strings.EqualFold(hostname, patHost) && urlPort == patPort {
					return true
				}
				continue
			}
			cleanPat := strings.Trim(pat, "[]")
			if cleanPat != "" && strings.EqualFold(hostname, cleanPat) {
				return true
			}
		}
	}
	return false
}

// ValidateHostPattern validates and normalizes a user-supplied host or host:port pattern for plugin network permissions.
func ValidateHostPattern(raw string) (string, error) {
	pat := strings.ToLower(strings.TrimSpace(raw))
	if pat == "" {
		return "", errors.New("host pattern cannot be empty")
	}
	if strings.Contains(pat, "://") {
		return "", errors.New("omit URL scheme (enter host or host:port, e.g. 192.168.1.50:8080)")
	}
	if strings.ContainsAny(pat, " \t\r\n/\\") {
		return "", errors.New("host pattern cannot contain whitespace or paths")
	}
	if strings.Contains(pat, "@") {
		return "", errors.New("host pattern cannot contain userinfo")
	}
	if strings.HasPrefix(pat, "*.") {
		rest := pat[2:]
		if rest == "" || strings.Contains(rest, "*") || strings.Contains(rest, ":") || strings.HasPrefix(rest, ".") || strings.HasSuffix(rest, ".") || !strings.Contains(rest, ".") {
			return "", errors.New("invalid wildcard subdomain pattern (example: *.example.com)")
		}
		return pat, nil
	}
	if strings.Contains(pat, "*") {
		return "", errors.New("wildcards are only supported as a leading *.subdomain prefix")
	}
	if host, port, err := net.SplitHostPort(pat); err == nil {
		if host == "" {
			return "", errors.New("host cannot be empty")
		}
		pNum, portErr := strconv.Atoi(port)
		if portErr != nil || pNum < 1 || pNum > 65535 {
			return "", errors.New("port must be between 1 and 65535")
		}
		return pat, nil
	}
	if strings.HasPrefix(pat, "[") || strings.HasSuffix(pat, "]") {
		inner := strings.TrimPrefix(strings.TrimSuffix(pat, "]"), "[")
		if ip := net.ParseIP(inner); ip == nil {
			return "", errors.New("invalid IPv6 host address")
		}
		return "[" + inner + "]", nil
	}
	if strings.Contains(pat, ":") {
		if ip := net.ParseIP(pat); ip == nil {
			return "", errors.New("invalid host:port (for IPv6 with port, wrap host in brackets like [::1]:8080)")
		}
		return pat, nil
	}
	if strings.HasPrefix(pat, ".") || strings.HasSuffix(pat, ".") {
		return "", errors.New("host cannot start or end with a dot")
	}
	return pat, nil
}
