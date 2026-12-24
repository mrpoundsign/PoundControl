package wasmplugin

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"golang.org/x/net/websocket"

	"github.com/mrpoundsign/PoundControl/pkg/plugin"
)

// PluginRunState describes the lifecycle state of a loaded .wasm module.
type PluginRunState string

const (
	StatusRunning PluginRunState = "running"
	StatusError   PluginRunState = "error"
	StatusStopped PluginRunState = "stopped"
)

// PluginStatus summarizes one discovered WebAssembly plugin for Studio status cards.
type PluginStatus struct {
	UUID              string         `json:"uuid"`
	Name              string         `json:"name"`
	Version           string         `json:"version"`
	Author            string         `json:"author,omitempty"`
	Path              string         `json:"path"`
	AllowedHosts      []string       `json:"allowedHosts,omitempty"`
	UserAllowedHosts  []string       `json:"userAllowedHosts,omitempty"`
	ActionCount       int            `json:"actionCount"`
	HasGlobalSettings bool           `json:"hasGlobalSettings,omitempty"`
	State             PluginRunState `json:"state"`
	Error             string         `json:"error,omitempty"`
}

// HostConfig persists user-configured WebAssembly search paths and per-plugin extra allowed hosts.
type HostConfig struct {
	ExtraPaths       []string            `json:"extraPaths,omitempty"`
	ExtraPluginHosts map[string][]string `json:"extraPluginHosts,omitempty"`
}

// Options configures a WebAssembly plugin Provider.
type Options struct {
	DefaultPluginsDir       string
	WasmCacheDir            string // Optional directory for persistent wazero native compilation cache; empty uses an in-memory cache only.
	HTTPClient              *http.Client
	CallTimeout             time.Duration
	DisableAutoRestart      bool
	RestartBackoffs         []time.Duration
	RestartHealthyReset     time.Duration
	OnStatusChange          func()
	OnActionsChanged        func()
	OnDynamicOptionsChanged func()
}

type timerHandle struct {
	cancel context.CancelFunc
}

type wsConnHandle struct {
	id          string
	gen         uint64
	cancel      context.CancelFunc
	writeMu     sync.Mutex
	conn        *websocket.Conn
	manualClose atomic.Bool
}

type wasmInstance struct {
	provider     *Provider
	path         string
	manifest     plugin.Manifest
	allowedHosts []string

	stateMu sync.RWMutex
	state   PluginRunState
	errMsg  string

	callMu           sync.Mutex
	rt               wazero.Runtime
	compiled         wazero.CompiledModule
	releaseCache     func()
	mod              api.Module
	allocFn          api.Function
	freeFn           api.Function
	eventFn          api.Function
	timerFn          api.Function
	globalSettingsFn api.Function
	configActionFn   api.Function
	startFn          api.Function
	wsEventFn        api.Function

	lifeCtx    context.Context
	lifeCancel context.CancelFunc

	timersMu sync.Mutex
	timers   map[string]timerHandle

	wsMu    sync.Mutex
	wsConns map[string]*wsConnHandle
	wsSeq   uint64

	dynOptMu       sync.RWMutex
	dynamicOptions map[string][]plugin.SelectOption
}

func (inst *wasmInstance) snapshotState() (PluginRunState, string) {
	inst.stateMu.RLock()
	st, msg := inst.state, inst.errMsg
	inst.stateMu.RUnlock()
	return st, msg
}

func (inst *wasmInstance) setState(st PluginRunState, msg string) {
	inst.stateMu.Lock()
	inst.state = st
	inst.errMsg = msg
	inst.stateMu.Unlock()
}

// Provider hosts pure-Go wazero WebAssembly plugins implementing plugin.Provider.
type Provider struct {
	reloadMu sync.Mutex
	metaMu   sync.Mutex
	mu       sync.RWMutex

	opts        Options
	httpClient  *http.Client
	callTimeout time.Duration
	host        plugin.HostAPI
	closed      bool

	wasmCacheMu     sync.Mutex
	wasmCache       wazero.CompilationCache
	wasmCacheClosed bool
	wasmCacheWG     sync.WaitGroup

	instances        map[string]*wasmInstance // key: manifest UUID or file path on load error
	actionToPlugin   map[string]string        // action UUID -> instance key
	manifests        []plugin.Manifest
	actions          []plugin.ActionDescriptor
	extraPluginHosts map[string][]string
	disabled         map[string]bool

	restartMu       sync.Mutex
	restartCancels  map[string]context.CancelFunc
	restartAttempts map[string]int
	lastStartAt     map[string]time.Time
}

var (
	_ plugin.Provider               = (*Provider)(nil)
	_ plugin.GlobalSettingsListener = (*Provider)(nil)
	_ plugin.ConfigActionHandler    = (*Provider)(nil)
	_ plugin.DynamicOptionsProvider = (*Provider)(nil)
	_ plugin.PluginLifecycleListener = (*Provider)(nil)
)

// NewProvider constructs a sandboxed wazero WebAssembly plugin provider.
func NewProvider(opts Options) *Provider {
	httpCli := opts.HTTPClient
	if httpCli == nil {
		httpCli = &http.Client{Timeout: maxHTTPTimeout}
	}
	timeout := opts.CallTimeout
	if timeout <= 0 {
		timeout = defaultCallTimeout
	}
	return &Provider{
		opts:             opts,
		httpClient:       httpCli,
		callTimeout:      timeout,
		instances:        make(map[string]*wasmInstance),
		actionToPlugin:   make(map[string]string),
		extraPluginHosts: make(map[string][]string),
		disabled:         make(map[string]bool),
		restartCancels:   make(map[string]context.CancelFunc),
		restartAttempts:  make(map[string]int),
		lastStartAt:      make(map[string]time.Time),
	}
}

// Kind implements plugin.Provider.
func (p *Provider) Kind() plugin.ProviderKind {
	return plugin.ProviderWasm
}

// Name implements plugin.Provider.
func (p *Provider) Name() string {
	return "WebAssembly (.wasm) Plugins"
}

// DefaultPluginsDir returns the per-user folder scanned automatically for .wasm plugins.
func (p *Provider) DefaultPluginsDir() string {
	return p.opts.DefaultPluginsDir
}

// WasmCacheDir returns the configured persistent WASM compilation cache directory (empty if in-memory only).
func (p *Provider) WasmCacheDir() string {
	return p.opts.WasmCacheDir
}

// Manifests implements plugin.Provider.
func (p *Provider) Manifests() []plugin.Manifest {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]plugin.Manifest, len(p.manifests))
	copy(out, p.manifests)
	return out
}

// Actions implements plugin.Provider.
func (p *Provider) Actions() []plugin.ActionDescriptor {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]plugin.ActionDescriptor, len(p.actions))
	copy(out, p.actions)
	return out
}

// BindHost implements plugin.Provider.
func (p *Provider) BindHost(host plugin.HostAPI) {
	p.mu.Lock()
	p.host = host
	p.mu.Unlock()
}

// SetOnActionsChanged registers a callback invoked asynchronously whenever a
// running plugin updates its action catalog at runtime via pc_register_actions.
func (p *Provider) SetOnActionsChanged(fn func()) {
	p.mu.Lock()
	p.opts.OnActionsChanged = fn
	p.mu.Unlock()
}

// SetOnDynamicOptionsChanged registers a callback invoked asynchronously whenever a
// running plugin updates cached inspector choices via pc_set_dynamic_options.
func (p *Provider) SetOnDynamicOptionsChanged(fn func()) {
	p.mu.Lock()
	p.opts.OnDynamicOptionsChanged = fn
	p.mu.Unlock()
}

// HostConfig reads persisted search path and extra host settings from the bound Engine.
func (p *Provider) HostConfig() HostConfig {
	p.mu.RLock()
	host := p.host
	p.mu.RUnlock()
	if host == nil {
		return HostConfig{}
	}
	gs := host.GetGlobalSettings(HostPluginUUID)
	if len(gs) == 0 {
		return HostConfig{}
	}

	var cfg HostConfig
	switch raw := gs["extraPaths"].(type) {
	case []string:
		for _, s := range raw {
			if t := strings.TrimSpace(s); t != "" {
				cfg.ExtraPaths = append(cfg.ExtraPaths, t)
			}
		}
	case []any:
		for _, item := range raw {
			if s, ok := item.(string); ok {
				if t := strings.TrimSpace(s); t != "" {
					cfg.ExtraPaths = append(cfg.ExtraPaths, t)
				}
			}
		}
	}
	switch rawHosts := gs["extraPluginHosts"].(type) {
	case map[string][]string:
		cfg.ExtraPluginHosts = cleanExtraHostsMap(rawHosts)
	case map[string]any:
		parsed := make(map[string][]string, len(rawHosts))
		for k, v := range rawHosts {
			switch items := v.(type) {
			case []string:
				parsed[k] = items
			case []any:
				var strs []string
				for _, item := range items {
					if s, ok := item.(string); ok {
						strs = append(strs, s)
					}
				}
				parsed[k] = strs
			}
		}
		cfg.ExtraPluginHosts = cleanExtraHostsMap(parsed)
	}
	return cfg
}

// SaveHostConfig persists WebAssembly search path and per-plugin allowed host settings into global plugin settings.
func (p *Provider) SaveHostConfig(cfg HostConfig) error {
	p.mu.RLock()
	host := p.host
	p.mu.RUnlock()
	if host == nil {
		return errors.New("wasm plugin host is not bound to an engine")
	}

	cleaned := cleanPathList(cfg.ExtraPaths)
	cleanedHosts := cleanExtraHostsMap(cfg.ExtraPluginHosts)
	payload := map[string]any{
		"extraPaths": cleaned,
	}
	if len(cleanedHosts) > 0 {
		payload["extraPluginHosts"] = cleanedHosts
	}
	if err := host.SaveGlobalSettings(HostPluginUUID, payload); err != nil {
		return err
	}

	p.mu.Lock()
	p.extraPluginHosts = cloneExtraHostsMap(cleanedHosts)
	cb := p.opts.OnStatusChange
	p.mu.Unlock()

	if cb != nil {
		go cb()
	}
	return nil
}

func (p *Provider) extraHostsFor(pluginUUID string) []string {
	pid := strings.TrimSpace(pluginUUID)
	if pid == "" {
		return nil
	}
	p.mu.RLock()
	hosts := p.extraPluginHosts[pid]
	p.mu.RUnlock()
	return slices.Clone(hosts)
}

func (inst *wasmInstance) effectiveAllowedHosts() []string {
	var extra []string
	if inst.provider != nil && inst.manifest.UUID != "" {
		extra = inst.provider.extraHostsFor(inst.manifest.UUID)
	}
	if len(extra) == 0 {
		return slices.Clone(inst.allowedHosts)
	}
	merged := make([]string, 0, len(inst.allowedHosts)+len(extra))
	merged = append(merged, inst.allowedHosts...)
	merged = append(merged, extra...)
	return cleanHostList(merged)
}

// Plugins returns a sorted snapshot of discovered WebAssembly plugin statuses.
func (p *Provider) Plugins() []PluginStatus {
	p.mu.RLock()
	out := make([]PluginStatus, 0, len(p.instances))
	for _, inst := range p.instances {
		name := inst.manifest.Name
		if name == "" {
			name = filepath.Base(inst.path)
		}
		st, errMsg := inst.snapshotState()
		out = append(out, PluginStatus{
			UUID:              inst.manifest.UUID,
			Name:              name,
			Version:           inst.manifest.Version,
			Author:            inst.manifest.Author,
			Path:              inst.path,
			AllowedHosts:      slices.Clone(inst.allowedHosts),
			UserAllowedHosts:  slices.Clone(p.extraPluginHosts[inst.manifest.UUID]),
			ActionCount:       len(inst.manifest.Actions),
			HasGlobalSettings: len(inst.manifest.GlobalSettingsSchema) > 0,
			State:             st,
			Error:             errMsg,
		})
	}
	p.mu.RUnlock()

	slices.SortFunc(out, func(a, b PluginStatus) int {
		if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return cmp.Compare(a.Path, b.Path)
	})
	return out
}

// Start discovers and instantiates all configured .wasm plugins.
func (p *Provider) Start() error {
	return p.Reload()
}

// Reload stops active Wasm modules/timers and cleanly reloads all discovered .wasm plugins.
func (p *Provider) Reload() error {
	p.reloadMu.Lock()
	defer p.reloadMu.Unlock()
	return p.reloadLocked()
}

func (p *Provider) reloadLocked() error {
	p.mu.RLock()
	closed := p.closed
	disabledCopy := maps.Clone(p.disabled)
	p.mu.RUnlock()
	if closed {
		return errors.New("wasm plugin provider is closed")
	}

	p.stopAllInstances()

	cfg := p.HostConfig()
	wasmPaths := discoverWasmFiles(p.opts.DefaultPluginsDir, cfg.ExtraPaths)

	newInstances := make(map[string]*wasmInstance, len(wasmPaths))
	var startList []*wasmInstance
	for _, path := range wasmPaths {
		inst := p.loadInstance(path)
		key := inst.manifest.UUID
		if key == "" {
			key = "err:" + inst.path
		}
		if _, dup := newInstances[key]; dup {
			inst.closeInstance()
			continue
		}
		if inst.state == StatusRunning && disabledCopy[inst.manifest.UUID] {
			inst.unloadRuntime()
		}
		newInstances[key] = inst
		if inst.state == StatusRunning && inst.startFn != nil {
			startList = append(startList, inst)
		}
	}

	p.mu.Lock()
	p.instances = newInstances
	p.extraPluginHosts = cloneExtraHostsMap(cfg.ExtraPluginHosts)
	p.rebuildCatalogLocked()
	cb := p.opts.OnStatusChange
	disabledCopy = maps.Clone(p.disabled)
	p.mu.Unlock()

	now := time.Now()
	p.restartMu.Lock()
	for key, inst := range newInstances {
		if st, _ := inst.snapshotState(); st == StatusRunning {
			p.lastStartAt[key] = now
		}
	}
	p.restartMu.Unlock()

	if cb != nil {
		cb()
	}
	for _, inst := range startList {
		if disabledCopy[inst.manifest.UUID] {
			continue
		}
		go func(in *wasmInstance) {
			if _, err := in.callNoArgsTimeout(in.startFn, p.callTimeout); err != nil {
				p.mu.RLock()
				host := p.host
				pid := in.manifest.UUID
				p.mu.RUnlock()
				if host != nil {
					host.Log(pid, "pc_on_start error: "+err.Error())
				}
			}
		}(inst)
	}
	return nil
}

func (p *Provider) rebuildCatalogLocked() {
	keys := make([]string, 0, len(p.instances))
	for k := range p.instances {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	newActionToPlugin := make(map[string]string)
	var newManifests []plugin.Manifest
	var newActions []plugin.ActionDescriptor
	for _, key := range keys {
		inst := p.instances[key]
		if inst == nil {
			continue
		}
		curState, _ := inst.snapshotState()
		keepDisabled := curState == StatusStopped && p.disabled[key] && inst.manifest.UUID != ""
		if curState != StatusRunning && !keepDisabled {
			continue
		}
		newManifests = append(newManifests, inst.manifest)
		for _, act := range inst.manifest.Actions {
			if _, exists := newActionToPlugin[act.UUID]; exists {
				continue
			}
			newActionToPlugin[act.UUID] = key
			newActions = append(newActions, act)
		}
	}
	p.actionToPlugin = newActionToPlugin
	p.manifests = newManifests
	p.actions = newActions
}

func (p *Provider) updateInstanceActions(inst *wasmInstance, guestActions []GuestAction) error {
	if inst == nil {
		return errors.New("nil wasm instance")
	}
	pluginDir := filepath.Dir(inst.path)
	pluginUUID := inst.manifest.UUID
	defaultCat := inst.manifest.Name

	converted := make([]plugin.ActionDescriptor, 0, len(guestActions))
	seen := make(map[string]struct{}, len(guestActions))
	for _, ga := range guestActions {
		act := ga.toPluginAction(pluginUUID, defaultCat, pluginDir)
		if act.UUID == "" {
			continue
		}
		if _, dup := seen[act.UUID]; dup {
			continue
		}
		seen[act.UUID] = struct{}{}
		converted = append(converted, act)
	}

	p.mu.Lock()
	if cur, ok := p.instances[pluginUUID]; !ok || cur != inst {
		p.mu.Unlock()
		return errors.New("stale wasm instance")
	}
	inst.manifest.Actions = converted
	p.rebuildCatalogLocked()
	cb := p.opts.OnActionsChanged
	p.mu.Unlock()

	if cb != nil {
		go cb()
	}
	return nil
}

// Dispatch implements plugin.Provider by serializing ev as JSON to the owning module's pc_handle_event export.
func (p *Provider) Dispatch(ctx context.Context, ev plugin.ActionEvent) error {
	p.mu.RLock()
	key, hasAct := p.actionToPlugin[ev.ActionUUID]
	inst := p.instances[key]
	p.mu.RUnlock()

	if !hasAct || inst == nil {
		return fmt.Errorf("wasmplugin: unknown action %q", ev.ActionUUID)
	}
	if curState, _ := inst.snapshotState(); curState != StatusRunning || inst.eventFn == nil {
		return fmt.Errorf("wasmplugin: plugin %q is not running", inst.manifest.Name)
	}

	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}

	rc, err := inst.callWithBytesCtx(ctx, inst.eventFn, raw)
	if err != nil {
		return err
	}
	if rc != 0 {
		return fmt.Errorf("wasmplugin: action %q failed (code %d)", ev.ActionUUID, rc)
	}
	return nil
}

// OnGlobalSettingsChanged implements plugin.GlobalSettingsListener by invoking the optional
// pc_on_global_settings(ptr, len) export when present on the target Wasm module.
func (p *Provider) OnGlobalSettingsChanged(_ context.Context, pluginUUID string, settings map[string]any) error {
	p.mu.RLock()
	inst := p.instances[strings.TrimSpace(pluginUUID)]
	p.mu.RUnlock()
	if inst == nil {
		return nil
	}
	if curState, _ := inst.snapshotState(); curState != StatusRunning || inst.globalSettingsFn == nil {
		return nil
	}
	if settings == nil {
		settings = map[string]any{}
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = inst.callWithBytes(inst.globalSettingsFn, raw)
	return err
}

// OnConfigAction implements plugin.ConfigActionHandler by invoking the optional
// pc_on_config_action(ptr, len) export when present on the target Wasm module.
func (p *Provider) OnConfigAction(_ context.Context, pluginUUID, actionKey string, settings map[string]any) error {
	pid := strings.TrimSpace(pluginUUID)
	actKey := strings.TrimSpace(actionKey)
	if pid == "" {
		return errors.New("wasmplugin: plugin UUID cannot be empty")
	}
	if actKey == "" {
		return errors.New("wasmplugin: config action key cannot be empty")
	}

	p.mu.RLock()
	inst := p.instances[pid]
	p.mu.RUnlock()
	if inst == nil {
		return fmt.Errorf("wasmplugin: unknown plugin %q", pid)
	}
	if curState, _ := inst.snapshotState(); curState != StatusRunning {
		return fmt.Errorf("wasmplugin: plugin %q is not running", inst.manifest.Name)
	}
	if inst.configActionFn == nil {
		return fmt.Errorf("wasmplugin: plugin %q does not export pc_on_config_action", inst.manifest.Name)
	}

	if settings == nil {
		settings = map[string]any{}
	}
	raw, err := json.Marshal(GuestConfigActionEvent{
		Action:   actKey,
		Settings: settings,
	})
	if err != nil {
		return err
	}

	timeout := max(p.callTimeout, maxHTTPTimeout+5*time.Second)
	rc, err := inst.callWithBytesTimeout(inst.configActionFn, raw, timeout)
	if err != nil {
		return err
	}
	if rc != 0 {
		return fmt.Errorf("wasmplugin: config action %q failed (code %d)", actKey, rc)
	}
	return nil
}

// DynamicOptions implements plugin.DynamicOptionsProvider by returning host-cached
// inspector choices pushed by running, enabled Wasm plugins via pc_set_dynamic_options.
func (p *Provider) DynamicOptions(_ context.Context, optionsKey string, _ map[string]any) []plugin.SelectOption {
	key := strings.TrimSpace(optionsKey)
	if key == "" {
		return nil
	}
	p.mu.RLock()
	uuids := make([]string, 0, len(p.instances))
	for pid := range p.instances {
		if !p.disabled[pid] {
			uuids = append(uuids, pid)
		}
	}
	slices.Sort(uuids)
	candidates := make([]*wasmInstance, 0, len(uuids))
	for _, pid := range uuids {
		if inst := p.instances[pid]; inst != nil {
			candidates = append(candidates, inst)
		}
	}
	p.mu.RUnlock()

	for _, inst := range candidates {
		if st, _ := inst.snapshotState(); st != StatusRunning {
			continue
		}
		if opts := inst.getDynamicOptions(key); len(opts) > 0 {
			return opts
		}
	}
	return nil
}

// SetDisabledPlugins replaces the provider's disabled plugin set and unloads any
// currently active runtimes belonging to newly disabled plugins while preserving
// their manifest metadata so the UI can display and re-enable them.
func (p *Provider) SetDisabledPlugins(uuids []string) {
	p.reloadMu.Lock()
	defer p.reloadMu.Unlock()

	next := make(map[string]bool, len(uuids))
	for _, raw := range uuids {
		if id := strings.TrimSpace(raw); id != "" {
			next[id] = true
		}
	}

	p.mu.Lock()
	p.disabled = next
	var toUnload []*wasmInstance
	toCancel := make([]string, 0, len(next))
	for pid := range next {
		toCancel = append(toCancel, pid)
		if inst := p.instances[pid]; inst != nil {
			toUnload = append(toUnload, inst)
		}
	}
	statusCB := p.opts.OnStatusChange
	dynCB := p.opts.OnDynamicOptionsChanged
	p.mu.Unlock()

	for _, pid := range toCancel {
		p.cancelRestart(pid)
	}
	var hadDyn bool
	for _, inst := range toUnload {
		if inst.unloadRuntime() {
			hadDyn = true
		}
	}

	p.mu.Lock()
	p.rebuildCatalogLocked()
	p.mu.Unlock()

	if len(toUnload) > 0 {
		if statusCB != nil {
			go statusCB()
		}
		if hadDyn && dynCB != nil {
			go dynCB()
		}
	}
}

// SetPluginEnabled implements plugin.PluginLifecycleListener by unloading the wazero
// runtime when disabled (preserving manifest metadata) and reloading + running
// pc_on_start when re-enabled.
func (p *Provider) SetPluginEnabled(_ context.Context, pluginUUID string, enabled bool) error {
	pid := strings.TrimSpace(pluginUUID)
	if pid == "" {
		return nil
	}

	p.reloadMu.Lock()
	defer p.reloadMu.Unlock()

	if !enabled {
		p.cancelRestart(pid)

		p.mu.Lock()
		p.disabled[pid] = true
		inst := p.instances[pid]
		statusCB := p.opts.OnStatusChange
		dynCB := p.opts.OnDynamicOptionsChanged
		p.mu.Unlock()

		var hadDyn bool
		if inst != nil {
			hadDyn = inst.unloadRuntime()
			p.mu.Lock()
			p.rebuildCatalogLocked()
			p.mu.Unlock()
			if statusCB != nil {
				go statusCB()
			}
			if hadDyn && dynCB != nil {
				go dynCB()
			}
		}
		return nil
	}

	p.mu.Lock()
	delete(p.disabled, pid)
	inst := p.instances[pid]
	closed := p.closed
	p.mu.Unlock()

	if closed || inst == nil {
		return nil
	}

	if st, _ := inst.snapshotState(); st == StatusRunning {
		if inst.startFn != nil {
			go func(in *wasmInstance) {
				if _, err := in.callNoArgsTimeout(in.startFn, p.callTimeout); err != nil {
					p.logHost(in.manifest.UUID, "pc_on_start error after enable: "+err.Error())
				}
			}(inst)
		}
		return nil
	}

	newInst := p.loadInstance(inst.path)
	if newInst.manifest.UUID == "" {
		newInst.manifest = inst.manifest
		newInst.allowedHosts = slices.Clone(inst.allowedHosts)
	}

	p.mu.Lock()
	if p.closed || p.instances[pid] != inst || p.disabled[pid] {
		p.mu.Unlock()
		newInst.closeInstance()
		return nil
	}
	p.instances[pid] = newInst
	p.rebuildCatalogLocked()
	statusCB := p.opts.OnStatusChange
	actionsCB := p.opts.OnActionsChanged
	p.mu.Unlock()

	st, errMsg := newInst.snapshotState()
	if st == StatusRunning {
		p.restartMu.Lock()
		p.lastStartAt[pid] = time.Now()
		p.restartMu.Unlock()

		if statusCB != nil {
			go statusCB()
		}
		if actionsCB != nil {
			go actionsCB()
		}
		if newInst.startFn != nil {
			go func(in *wasmInstance) {
				if _, err := in.callNoArgsTimeout(in.startFn, p.callTimeout); err != nil {
					p.logHost(in.manifest.UUID, "pc_on_start error after enable: "+err.Error())
				}
			}(newInst)
		}
		return nil
	}
	if statusCB != nil {
		go statusCB()
	}
	return fmt.Errorf("wasmplugin: failed to start %s: %s", newInst.manifest.Name, errMsg)
}

// Close implements plugin.Provider, canceling timers, closing all wazero runtimes,
// and closing the shared compilation cache once active runtimes drain.
func (p *Provider) Close() error {
	p.reloadMu.Lock()
	defer p.reloadMu.Unlock()

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()

	p.markWasmCacheClosed()
	p.stopAllInstances()
	return p.closeWasmCompilationCache()
}

func (p *Provider) stopAllInstances() {
	p.cancelAllRestarts(true)

	p.mu.Lock()
	old := p.instances
	p.instances = make(map[string]*wasmInstance)
	p.actionToPlugin = make(map[string]string)
	p.manifests = nil
	p.actions = nil
	p.mu.Unlock()

	for _, inst := range old {
		inst.closeInstance()
	}
}

func (p *Provider) cancelRestart(key string) {
	p.restartMu.Lock()
	if cancel := p.restartCancels[key]; cancel != nil {
		cancel()
		delete(p.restartCancels, key)
	}
	p.restartMu.Unlock()
}

func (p *Provider) cancelAllRestarts(resetAttempts bool) {
	p.restartMu.Lock()
	for key, cancel := range p.restartCancels {
		if cancel != nil {
			cancel()
		}
		delete(p.restartCancels, key)
	}
	if resetAttempts {
		clear(p.restartAttempts)
		clear(p.lastStartAt)
	}
	p.restartMu.Unlock()
}

func (p *Provider) restartBackoffSchedule() []time.Duration {
	if len(p.opts.RestartBackoffs) > 0 {
		return p.opts.RestartBackoffs
	}
	return defaultRestartBackoffs
}

func (p *Provider) healthyResetWindow() time.Duration {
	if p.opts.RestartHealthyReset > 0 {
		return p.opts.RestartHealthyReset
	}
	return defaultHealthyRestartReset
}

func (p *Provider) logHost(pluginUUID, msg string) {
	p.mu.RLock()
	host := p.host
	p.mu.RUnlock()
	if host != nil {
		host.Log(pluginUUID, msg)
	}
}

func (p *Provider) scheduleRestart(key, path string, failedInst *wasmInstance) {
	if p == nil || p.opts.DisableAutoRestart || key == "" || path == "" || failedInst == nil {
		return
	}
	backoffs := p.restartBackoffSchedule()
	if len(backoffs) == 0 {
		return
	}

	p.mu.RLock()
	closed := p.closed
	cur := p.instances[key]
	disabled := p.disabled[key]
	p.mu.RUnlock()
	if closed || cur != failedInst || disabled {
		return
	}

	healthyReset := p.healthyResetWindow()
	p.restartMu.Lock()
	if prev := p.restartCancels[key]; prev != nil {
		prev()
		delete(p.restartCancels, key)
	}
	if started := p.lastStartAt[key]; !started.IsZero() && time.Since(started) >= healthyReset {
		p.restartAttempts[key] = 0
	}
	attempt := p.restartAttempts[key]
	if attempt >= len(backoffs) {
		p.restartMu.Unlock()
		p.logHost(key, "auto-restart limit reached; reload plugins manually to retry")
		return
	}
	delay := max(backoffs[attempt], 10*time.Millisecond)
	p.restartAttempts[key] = attempt + 1
	rCtx, rCancel := context.WithCancel(context.Background())
	p.restartCancels[key] = rCancel
	p.restartMu.Unlock()

	p.logHost(key, fmt.Sprintf("scheduling auto-restart in %s (attempt %d/%d)", delay, attempt+1, len(backoffs)))

	go func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-rCtx.Done():
			return
		case <-timer.C:
			p.restartInstance(key, path, failedInst)
		}
	}()
}

func (p *Provider) restartInstance(key, path string, failedInst *wasmInstance) {
	p.reloadMu.Lock()
	defer p.reloadMu.Unlock()

	p.restartMu.Lock()
	delete(p.restartCancels, key)
	p.restartMu.Unlock()

	p.mu.RLock()
	closed := p.closed
	cur := p.instances[key]
	disabled := p.disabled[key]
	p.mu.RUnlock()
	if closed || cur != failedInst || disabled {
		return
	}

	p.logHost(key, "restarting failed WebAssembly plugin")
	failedInst.closeInstance()

	newInst := p.loadInstance(path)

	p.mu.Lock()
	if p.closed || p.instances[key] != failedInst || p.disabled[key] {
		p.mu.Unlock()
		newInst.closeInstance()
		return
	}
	p.instances[key] = newInst
	p.rebuildCatalogLocked()
	statusCB := p.opts.OnStatusChange
	actionsCB := p.opts.OnActionsChanged
	isDisabled := p.disabled[newInst.manifest.UUID]
	p.mu.Unlock()

	if st, _ := newInst.snapshotState(); st == StatusRunning {
		p.restartMu.Lock()
		p.lastStartAt[key] = time.Now()
		p.restartMu.Unlock()
		p.logHost(key, "WebAssembly plugin restarted successfully")
	}

	if statusCB != nil {
		go statusCB()
	}
	if actionsCB != nil {
		go actionsCB()
	}

	if st, _ := newInst.snapshotState(); st == StatusRunning {
		if newInst.startFn != nil && !isDisabled {
			go func(in *wasmInstance) {
				if _, err := in.callNoArgsTimeout(in.startFn, p.callTimeout); err != nil {
					p.logHost(in.manifest.UUID, "pc_on_start error after restart: "+err.Error())
				}
			}(newInst)
		}
		return
	}

	p.scheduleRestart(key, path, newInst)
}

func (p *Provider) loadInstance(path string) *wasmInstance {
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	inst := &wasmInstance{
		provider:       p,
		path:           path,
		state:          StatusError,
		lifeCtx:        lifeCtx,
		lifeCancel:     lifeCancel,
		timers:         make(map[string]timerHandle),
		wsConns:        make(map[string]*wsConnHandle),
		dynamicOptions: make(map[string][]plugin.SelectOption),
	}

	wasmBytes, err := os.ReadFile(path)
	if err != nil {
		inst.errMsg = fmt.Sprintf("read wasm file: %v", err)
		return inst
	}

	rtCfg := wazero.NewRuntimeConfig().
		WithMemoryLimitPages(maxMemoryPages).
		WithCloseOnContextDone(true)
	cache, releaseCache := p.acquireWasmCompilationCache()
	if cache == nil {
		inst.errMsg = "wasm plugin provider is closed"
		return inst
	}
	rtCfg = rtCfg.WithCompilationCache(cache)
	inst.releaseCache = releaseCache

	primeWazeroOnce()
	rt := wazero.NewRuntimeWithConfig(lifeCtx, rtCfg)
	inst.rt = rt

	if _, err := wasi_snapshot_preview1.Instantiate(lifeCtx, rt); err != nil {
		inst.errMsg = fmt.Sprintf("wasi init failed: %v", err)
		inst.closeInstance()
		return inst
	}
	if err := p.instantiateHostModule(lifeCtx, rt, inst); err != nil {
		inst.errMsg = fmt.Sprintf("host module init failed: %v", err)
		inst.closeInstance()
		return inst
	}

	compiled, err := rt.CompileModule(lifeCtx, wasmBytes)
	if err != nil {
		inst.errMsg = fmt.Sprintf("compile wasm: %v", err)
		inst.closeInstance()
		return inst
	}
	inst.compiled = compiled

	modCfg := wazero.NewModuleConfig().
		WithName(filepath.Base(path)).
		WithStartFunctions("_initialize").
		WithSysWalltime().
		WithSysNanotime().
		WithSysNanosleep().
		WithRandSource(rand.Reader)

	initCtx, initCancel := context.WithTimeout(lifeCtx, p.callTimeout)
	defer initCancel()

	mod, err := rt.InstantiateModule(initCtx, compiled, modCfg)
	if err != nil {
		inst.errMsg = fmt.Sprintf("instantiate wasm: %v", err)
		inst.closeInstance()
		return inst
	}

	inst.mod = mod
	if mod.ExportedFunction("_initialize") == nil && mod.ExportedFunction("_start") != nil {
		inst.errMsg = "wasm module exports WASI command _start instead of reactor _initialize (for Go plugins, build with: GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared)"
		inst.closeInstance()
		return inst
	}
	inst.allocFn = mod.ExportedFunction("pc_alloc")
	inst.freeFn = mod.ExportedFunction("pc_free")
	manifestFn := mod.ExportedFunction("pc_manifest")
	inst.eventFn = mod.ExportedFunction("pc_handle_event")
	inst.timerFn = mod.ExportedFunction("pc_on_timer")
	inst.globalSettingsFn = mod.ExportedFunction("pc_on_global_settings")
	inst.configActionFn = mod.ExportedFunction("pc_on_config_action")
	inst.startFn = mod.ExportedFunction("pc_on_start")
	inst.wsEventFn = mod.ExportedFunction("pc_on_ws_event")

	if manifestFn == nil || inst.eventFn == nil {
		inst.errMsg = "missing required PoundControl exports (pc_manifest, pc_handle_event)"
		inst.closeInstance()
		return inst
	}

	gm, err := inst.readManifest(manifestFn)
	if err != nil {
		inst.errMsg = err.Error()
		inst.closeInstance()
		return inst
	}

	pm := gm.toPluginManifest(filepath.Dir(path))
	if err := pm.Validate(); err != nil {
		inst.errMsg = fmt.Sprintf("invalid manifest: %v", err)
		inst.closeInstance()
		return inst
	}

	inst.manifest = pm
	inst.allowedHosts = cleanHostList(gm.Permissions.AllowedHosts)
	inst.state = StatusRunning
	return inst
}

func (p *Provider) instantiateHostModule(ctx context.Context, rt wazero.Runtime, inst *wasmInstance) error {
	builder := rt.NewHostModuleBuilder(HostModuleName)

	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, m api.Module, ctxPtr, ctxLen, patchPtr, patchLen uint32) int32 {
			ctxBytes, ok1 := readGuestBytes(m, ctxPtr, ctxLen)
			patchBytes, ok2 := readGuestBytes(m, patchPtr, patchLen)
			if !ok1 || !ok2 {
				return -1
			}
			var patch plugin.VisualPatch
			if err := json.Unmarshal(patchBytes, &patch); err != nil {
				return -2
			}
			if patch.ImageURI != nil && *patch.ImageURI != "" {
				sanitized := sanitizeWasmImageURI(*patch.ImageURI, filepath.Dir(inst.path))
				if sanitized == "" {
					patch.ImageURI = nil
				} else {
					*patch.ImageURI = sanitized
				}
			}
			p.mu.RLock()
			host := p.host
			p.mu.RUnlock()
			if host != nil {
				host.UpdateVisual(string(ctxBytes), patch)
			}
			return 0
		}).
		Export("pc_update_visual")

	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, m api.Module, ctxPtr, ctxLen, jsonPtr, jsonLen uint32) int32 {
			ctxBytes, ok1 := readGuestBytes(m, ctxPtr, ctxLen)
			rawJSON, ok2 := readGuestBytes(m, jsonPtr, jsonLen)
			if !ok1 || !ok2 {
				return -1
			}
			var settings map[string]any
			if err := json.Unmarshal(rawJSON, &settings); err != nil {
				return -2
			}
			p.mu.RLock()
			host := p.host
			p.mu.RUnlock()
			if host == nil {
				return -3
			}
			if err := host.SaveSettings(string(ctxBytes), settings); err != nil {
				return -4
			}
			return 0
		}).
		Export("pc_save_settings")

	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, m api.Module, outPtr, outCap uint32) int32 {
			p.mu.RLock()
			host := p.host
			p.mu.RUnlock()
			var gs map[string]any
			if host != nil && inst.manifest.UUID != "" {
				gs = host.GetGlobalSettings(inst.manifest.UUID)
			}
			if gs == nil {
				gs = map[string]any{}
			}
			encoded, err := json.Marshal(gs)
			if err != nil {
				return -1
			}
			return writeGuestResponse(m, outPtr, outCap, encoded)
		}).
		Export("pc_get_global_settings")

	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, m api.Module, jsonPtr, jsonLen uint32) int32 {
			rawJSON, ok := readGuestBytes(m, jsonPtr, jsonLen)
			if !ok {
				return -1
			}
			var gs map[string]any
			if err := json.Unmarshal(rawJSON, &gs); err != nil {
				return -2
			}
			p.mu.RLock()
			host := p.host
			p.mu.RUnlock()
			if host == nil || inst.manifest.UUID == "" {
				return -3
			}
			if err := host.SaveGlobalSettings(inst.manifest.UUID, gs); err != nil {
				return -4
			}
			return 0
		}).
		Export("pc_save_global_settings")

	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, m api.Module, msgPtr, msgLen uint32) {
			msgBytes, ok := readGuestBytes(m, msgPtr, msgLen)
			if !ok {
				return
			}
			p.mu.RLock()
			host := p.host
			p.mu.RUnlock()
			if host != nil {
				pid := inst.manifest.UUID
				if pid == "" {
					pid = filepath.Base(inst.path)
				}
				host.Log(pid, string(msgBytes))
			}
		}).
		Export("pc_log")

	builder.NewFunctionBuilder().
		WithFunc(func(callCtx context.Context, m api.Module, reqPtr, reqLen, respPtr, respCap uint32) int32 {
			reqBytes, ok := readGuestBytes(m, reqPtr, reqLen)
			if !ok {
				return -1
			}
			var req GuestHTTPRequest
			if err := json.Unmarshal(reqBytes, &req); err != nil {
				return writeGuestJSON(m, respPtr, respCap, GuestHTTPResponse{
					Status: http.StatusBadRequest,
					Error:  "invalid HTTP request JSON: " + err.Error(),
				})
			}
			resp := p.executeSandboxedHTTP(callCtx, inst.effectiveAllowedHosts(), req)
			return writeGuestJSON(m, respPtr, respCap, resp)
		}).
		Export("pc_http_request")

	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, m api.Module, reqPtr, reqLen uint32) int32 {
			reqBytes, ok := readGuestBytes(m, reqPtr, reqLen)
			if !ok {
				return -1
			}
			var req GuestWSConnectRequest
			if err := json.Unmarshal(reqBytes, &req); err != nil {
				return -2
			}
			return inst.connectWS(req)
		}).
		Export("pc_ws_connect")

	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, m api.Module, idPtr, idLen, msgPtr, msgLen uint32) int32 {
			idBytes, ok1 := readGuestBytes(m, idPtr, idLen)
			msgBytes, ok2 := readGuestBytes(m, msgPtr, msgLen)
			if !ok1 || !ok2 {
				return -1
			}
			connID := strings.TrimSpace(string(idBytes))
			if connID == "" {
				return -2
			}
			return inst.sendWS(connID, msgBytes)
		}).
		Export("pc_ws_send")

	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, m api.Module, idPtr, idLen uint32) int32 {
			idBytes, ok := readGuestBytes(m, idPtr, idLen)
			if !ok {
				return -1
			}
			connID := strings.TrimSpace(string(idBytes))
			if connID == "" {
				return -2
			}
			return inst.closeWS(connID)
		}).
		Export("pc_ws_close")

	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, m api.Module, keyPtr, keyLen, optsPtr, optsLen uint32) int32 {
			keyBytes, ok1 := readGuestBytes(m, keyPtr, keyLen)
			optsBytes, ok2 := readGuestBytes(m, optsPtr, optsLen)
			if !ok1 || !ok2 {
				return -1
			}
			key := strings.TrimSpace(string(keyBytes))
			if key == "" {
				return -2
			}
			var rawOpts []plugin.SelectOption
			if err := json.Unmarshal(optsBytes, &rawOpts); err != nil {
				return -2
			}
			return inst.setDynamicOptions(key, rawOpts)
		}).
		Export("pc_set_dynamic_options")

	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, m api.Module, idPtr, idLen, ctxPtr, ctxLen, intervalMs uint32) int32 {
			idBytes, ok1 := readGuestBytes(m, idPtr, idLen)
			ctxBytes, ok2 := readGuestBytes(m, ctxPtr, ctxLen)
			if !ok1 || !ok2 {
				return -1
			}
			timerID := strings.TrimSpace(string(idBytes))
			if timerID == "" {
				return -2
			}
			if err := inst.configureTimer(timerID, string(ctxBytes), intervalMs); err != nil {
				return -3
			}
			return 0
		}).
		Export("pc_set_timer")

	builder.NewFunctionBuilder().
		WithFunc(func(callCtx context.Context, m api.Module, cmdPtr, cmdLen uint32) int32 {
			raw, ok := readGuestBytes(m, cmdPtr, cmdLen)
			if !ok {
				return -1
			}
			var cmd GuestNavCommand
			if err := json.Unmarshal(raw, &cmd); err != nil {
				return -2
			}
			p.mu.RLock()
			host := p.host
			p.mu.RUnlock()
			deckCtrl := plugin.DeckForContext(host, callCtx)
			if deckCtrl == nil {
				return -3
			}
			var err error
			switch cmd.Action {
			case "nextPage":
				err = deckCtrl.NextPage(true)
			case "prevPage":
				err = deckCtrl.PrevPage(true)
			case "goToPage":
				err = deckCtrl.GoToPage(cmd.Page)
			case "openFolder":
				err = deckCtrl.OpenFolder(cmd.FolderID, cmd.FolderName)
			case "closeFolder":
				err = deckCtrl.CloseFolder()
			case "switchProfile":
				err = deckCtrl.SwitchProfile(cmd.ProfileRef)
			default:
				return -4
			}
			if err != nil {
				return -5
			}
			return 0
		}).
		Export("pc_deck_nav")

	builder.NewFunctionBuilder().
		WithFunc(func(_ context.Context, m api.Module, actionsPtr, actionsLen uint32) int32 {
			raw, ok := readGuestBytes(m, actionsPtr, actionsLen)
			if !ok {
				return -1
			}
			var guestActions []GuestAction
			if err := json.Unmarshal(raw, &guestActions); err != nil {
				return -2
			}
			if err := p.updateInstanceActions(inst, guestActions); err != nil {
				return -3
			}
			return 0
		}).
		Export("pc_register_actions")

	_, err := builder.Instantiate(ctx)
	return err
}

func (p *Provider) executeSandboxedHTTP(ctx context.Context, allowedHosts []string, req GuestHTTPRequest) GuestHTTPResponse {
	if !isHostAllowed(req.URL, allowedHosts) {
		return GuestHTTPResponse{
			Status: http.StatusForbidden,
			Error:  "URL blocked by WebAssembly plugin permissions.allowedHosts sandbox",
		}
	}

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}

	timeout := defaultHTTPTimeout
	if req.TimeoutMs > 0 {
		timeout = min(time.Duration(req.TimeoutMs)*time.Millisecond, maxHTTPTimeout)
	}
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining > 0 {
			headroom := min(httpCallHeadroom, remaining/4)
			effective := max(remaining-headroom, minEffectiveHTTPTimeout)
			if remaining < minEffectiveHTTPTimeout {
				effective = max(remaining/2, time.Millisecond)
			}
			timeout = min(timeout, effective)
		}
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var bodyReader io.Reader
	if req.Body != "" {
		bodyReader = strings.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(reqCtx, method, req.URL, bodyReader)
	if err != nil {
		return GuestHTTPResponse{Status: 0, Error: err.Error()}
	}
	for k, v := range req.Headers {
		httpReq.Header.Set(k, v)
	}

	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return GuestHTTPResponse{Status: 0, Error: err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponseBytes))
	if err != nil {
		return GuestHTTPResponse{Status: resp.StatusCode, Error: err.Error()}
	}

	hdrs := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		if len(vals) > 0 {
			hdrs[k] = vals[0]
		}
	}
	return GuestHTTPResponse{
		Status:  resp.StatusCode,
		Headers: hdrs,
		Body:    string(bodyBytes),
	}
}

func (inst *wasmInstance) readManifest(manifestFn api.Function) (GuestManifest, error) {
	inst.callMu.Lock()
	defer inst.callMu.Unlock()

	ctx, cancel := context.WithTimeout(inst.lifeCtx, inst.provider.callTimeout)
	defer cancel()

	res, err := manifestFn.Call(ctx)
	if err != nil {
		return GuestManifest{}, fmt.Errorf("pc_manifest failed: %w", err)
	}
	if len(res) == 0 {
		return GuestManifest{}, errors.New("pc_manifest returned no pointer/length")
	}
	packed := res[0]
	ptr := uint32(packed >> 32)
	size := uint32(packed & 0xffffffff)
	if ptr == 0 || size == 0 || size > maxGuestPayloadBytes {
		return GuestManifest{}, fmt.Errorf("pc_manifest returned invalid region ptr=%d len=%d", ptr, size)
	}

	raw, ok := readGuestBytes(inst.mod, ptr, size)
	if inst.freeFn != nil {
		_, _ = inst.freeFn.Call(ctx, uint64(ptr))
	}
	if !ok {
		return GuestManifest{}, errors.New("pc_manifest memory region out of bounds")
	}

	var gm GuestManifest
	if err := json.Unmarshal(raw, &gm); err != nil {
		return GuestManifest{}, fmt.Errorf("decode pc_manifest JSON: %w", err)
	}
	return gm, nil
}

func (inst *wasmInstance) callWithBytes(fn api.Function, payload []byte) (int32, error) {
	return inst.callWithBytesCtx(context.Background(), fn, payload)
}

func (inst *wasmInstance) callWithBytesCtx(callerCtx context.Context, fn api.Function, payload []byte) (int32, error) {
	var timeout time.Duration
	if inst.provider != nil {
		timeout = inst.provider.callTimeout
	}
	return inst.callWithBytesTimeoutCtx(callerCtx, fn, payload, timeout)
}

func (inst *wasmInstance) callWithBytesTimeout(fn api.Function, payload []byte, timeout time.Duration) (int32, error) {
	return inst.callWithBytesTimeoutCtx(context.Background(), fn, payload, timeout)
}

func (inst *wasmInstance) callWithBytesTimeoutCtx(callerCtx context.Context, fn api.Function, payload []byte, timeout time.Duration) (int32, error) {
	if timeout <= 0 {
		timeout = defaultCallTimeout
	}
	inst.callMu.Lock()
	defer inst.callMu.Unlock()

	if curState, _ := inst.snapshotState(); curState != StatusRunning || inst.mod == nil || inst.allocFn == nil || fn == nil {
		return -1, errors.New("wasm module cannot accept calls")
	}

	ctx, cancel := context.WithTimeout(inst.lifeCtx, timeout)
	defer cancel()
	if vpID := plugin.ViewportFromContext(callerCtx); vpID != "" {
		ctx = plugin.WithViewport(ctx, vpID)
	}

	allocRes, err := inst.allocFn.Call(ctx, uint64(len(payload)))
	if err != nil || len(allocRes) == 0 || allocRes[0] == 0 {
		inst.failLocked("pc_alloc failed: " + errString(err))
		return -1, fmt.Errorf("pc_alloc failed: %w", err)
	}
	ptr := uint32(allocRes[0])
	defer func() {
		if inst.freeFn != nil && inst.mod != nil {
			freeCtx, freeCancel := context.WithTimeout(inst.lifeCtx, time.Second)
			_, _ = inst.freeFn.Call(freeCtx, uint64(ptr))
			freeCancel()
		}
	}()

	mem := inst.mod.Memory()
	if mem == nil || !mem.Write(ptr, payload) {
		return -1, errors.New("failed writing payload to guest linear memory")
	}

	res, err := fn.Call(ctx, uint64(ptr), uint64(len(payload)))
	if err != nil {
		inst.failLocked(err.Error())
		return -1, err
	}
	if len(res) > 0 {
		return int32(res[0]), nil
	}
	return 0, nil
}

func (inst *wasmInstance) callNoArgsTimeout(fn api.Function, timeout time.Duration) (int32, error) {
	if timeout <= 0 {
		timeout = defaultCallTimeout
	}
	inst.callMu.Lock()
	defer inst.callMu.Unlock()

	if curState, _ := inst.snapshotState(); curState != StatusRunning || inst.mod == nil || fn == nil {
		return -1, errors.New("wasm module cannot accept calls")
	}

	ctx, cancel := context.WithTimeout(inst.lifeCtx, timeout)
	defer cancel()

	res, err := fn.Call(ctx)
	if err != nil {
		inst.failLocked(err.Error())
		return -1, err
	}
	if len(res) > 0 {
		return int32(res[0]), nil
	}
	return 0, nil
}

func (inst *wasmInstance) failLocked(msg string) {
	inst.setState(StatusError, msg)
	inst.stopTimers()
	inst.closeAllWS()
	if inst.provider != nil {
		if pid := inst.manifest.UUID; pid != "" {
			inst.provider.logHost(pid, "wasm plugin failed: "+msg)
			inst.provider.scheduleRestart(pid, inst.path, inst)
		}
		if inst.provider.opts.OnStatusChange != nil {
			go inst.provider.opts.OnStatusChange()
		}
	}
}

func (inst *wasmInstance) configureTimer(timerID, slotCtx string, intervalMs uint32) error {
	inst.timersMu.Lock()
	if existing, ok := inst.timers[timerID]; ok {
		existing.cancel()
		delete(inst.timers, timerID)
	}
	if intervalMs == 0 {
		inst.timersMu.Unlock()
		return nil
	}
	if len(inst.timers) >= maxTimersPerPlugin {
		inst.timersMu.Unlock()
		return fmt.Errorf("maximum active timers (%d) reached", maxTimersPerPlugin)
	}

	interval := max(time.Duration(intervalMs)*time.Millisecond, minTimerInterval)
	tCtx, tCancel := context.WithCancel(inst.lifeCtx)
	inst.timers[timerID] = timerHandle{cancel: tCancel}
	inst.timersMu.Unlock()

	payload, _ := json.Marshal(GuestTimerEvent{
		TimerID: timerID,
		Context: slotCtx,
	})

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-tCtx.Done():
				return
			case <-ticker.C:
				if inst.timerFn == nil {
					return
				}
				if _, err := inst.callWithBytes(inst.timerFn, payload); err != nil {
					return
				}
			}
		}
	}()
	return nil
}

func (inst *wasmInstance) stopTimers() {
	inst.timersMu.Lock()
	for id, h := range inst.timers {
		h.cancel()
		delete(inst.timers, id)
	}
	inst.timersMu.Unlock()
}

func (inst *wasmInstance) releaseWasmCacheLocked() {
	if inst.releaseCache != nil {
		release := inst.releaseCache
		inst.releaseCache = nil
		release()
	}
}

func (inst *wasmInstance) unloadRuntime() bool {
	inst.stopTimers()
	inst.closeAllWS()

	inst.dynOptMu.Lock()
	hadDyn := len(inst.dynamicOptions) > 0
	clear(inst.dynamicOptions)
	inst.dynOptMu.Unlock()

	if inst.lifeCancel != nil {
		inst.lifeCancel()
	}
	inst.callMu.Lock()
	inst.setState(StatusStopped, "")
	if inst.rt != nil {
		_ = inst.rt.Close(context.Background())
		inst.rt = nil
	}
	if inst.compiled != nil {
		_ = inst.compiled.Close(context.Background())
		inst.compiled = nil
	}
	inst.releaseWasmCacheLocked()
	inst.mod = nil
	inst.allocFn = nil
	inst.freeFn = nil
	inst.eventFn = nil
	inst.timerFn = nil
	inst.globalSettingsFn = nil
	inst.configActionFn = nil
	inst.startFn = nil
	inst.wsEventFn = nil
	inst.callMu.Unlock()
	return hadDyn
}

func (inst *wasmInstance) closeInstance() {
	inst.stopTimers()
	inst.closeAllWS()
	if inst.lifeCancel != nil {
		inst.lifeCancel()
	}
	inst.callMu.Lock()
	if curState, _ := inst.snapshotState(); curState == StatusRunning {
		inst.setState(StatusStopped, "")
	}
	if inst.rt != nil {
		_ = inst.rt.Close(context.Background())
		inst.rt = nil
	}
	if inst.compiled != nil {
		_ = inst.compiled.Close(context.Background())
		inst.compiled = nil
	}
	inst.releaseWasmCacheLocked()
	inst.mod = nil
	inst.callMu.Unlock()
}

func readGuestBytes(m api.Module, ptr, size uint32) ([]byte, bool) {
	if size == 0 {
		return nil, true
	}
	if size > maxGuestPayloadBytes || m == nil {
		return nil, false
	}
	mem := m.Memory()
	if mem == nil {
		return nil, false
	}
	raw, ok := mem.Read(ptr, size)
	if !ok {
		return nil, false
	}
	// Copy out immediately so subsequent memory writes cannot mutate our slice view.
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp, true
}

func writeGuestResponse(m api.Module, outPtr, outCap uint32, data []byte) int32 {
	if len(data) > int(outCap) {
		return -int32(len(data))
	}
	if m == nil || m.Memory() == nil || !m.Memory().Write(outPtr, data) {
		return -1
	}
	return int32(len(data))
}

func writeGuestJSON(m api.Module, outPtr, outCap uint32, v any) int32 {
	encoded, err := json.Marshal(v)
	if err != nil {
		return -1
	}
	return writeGuestResponse(m, outPtr, outCap, encoded)
}

func discoverWasmFiles(defaultDir string, extraPaths []string) []string {
	candidates := make([]string, 0, len(extraPaths)+1)
	if t := strings.TrimSpace(defaultDir); t != "" {
		candidates = append(candidates, t)
	}
	candidates = append(candidates, extraPaths...)

	var files []string
	seen := make(map[string]struct{})
	addFile := func(p string) {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = filepath.Clean(p)
		}
		key := abs
		if runtime.GOOS == "windows" {
			key = strings.ToLower(abs)
		}
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		files = append(files, abs)
	}

	for _, root := range candidates {
		info, err := os.Stat(root)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			if strings.EqualFold(filepath.Ext(root), ".wasm") {
				addFile(root)
			}
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			full := filepath.Join(root, entry.Name())
			if !entry.IsDir() {
				if strings.EqualFold(filepath.Ext(entry.Name()), ".wasm") {
					addFile(full)
				}
				continue
			}
			subEntries, subErr := os.ReadDir(full)
			if subErr != nil {
				continue
			}
			for _, sub := range subEntries {
				if !sub.IsDir() && strings.EqualFold(filepath.Ext(sub.Name()), ".wasm") {
					addFile(filepath.Join(full, sub.Name()))
				}
			}
		}
	}

	slices.SortFunc(files, func(a, b string) int {
		return cmp.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	return files
}

func cleanPathList(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, s := range raw {
		t := strings.TrimSpace(s)
		if t == "" {
			continue
		}
		key := t
		if runtime.GOOS == "windows" {
			key = strings.ToLower(t)
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, t)
	}
	return out
}

func cleanHostList(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, s := range raw {
		t := strings.ToLower(strings.TrimSpace(s))
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func cleanExtraHostsMap(raw map[string][]string) map[string][]string {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string][]string)
	for k, hosts := range raw {
		pid := strings.TrimSpace(k)
		if pid == "" {
			continue
		}
		cleaned := cleanHostList(hosts)
		if len(cleaned) == 0 {
			continue
		}
		out[pid] = cleaned
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneExtraHostsMap(raw map[string][]string) map[string][]string {
	if len(raw) == 0 {
		return make(map[string][]string)
	}
	out := make(map[string][]string, len(raw))
	for k, v := range raw {
		out[k] = slices.Clone(v)
	}
	return out
}

func (inst *wasmInstance) getDynamicOptions(key string) []plugin.SelectOption {
	inst.dynOptMu.RLock()
	opts := inst.dynamicOptions[key]
	inst.dynOptMu.RUnlock()
	return slices.Clone(opts)
}

func (inst *wasmInstance) setDynamicOptions(key string, rawOpts []plugin.SelectOption) int32 {
	cleaned := make([]plugin.SelectOption, 0, len(rawOpts))
	for _, opt := range rawOpts {
		val := strings.TrimSpace(opt.Value)
		lbl := strings.TrimSpace(opt.Label)
		if lbl == "" {
			lbl = val
		}
		if val == "" && lbl == "" {
			continue
		}
		if val == "" {
			val = lbl
		}
		cleaned = append(cleaned, plugin.SelectOption{
			Label: lbl,
			Value: val,
		})
	}
	if len(cleaned) > maxDynamicOptionsPerKey {
		return -3
	}

	inst.dynOptMu.Lock()
	if len(cleaned) == 0 {
		delete(inst.dynamicOptions, key)
	} else {
		if _, exists := inst.dynamicOptions[key]; !exists && len(inst.dynamicOptions) >= maxDynamicOptionKeys {
			inst.dynOptMu.Unlock()
			return -3
		}
		inst.dynamicOptions[key] = cleaned
	}
	inst.dynOptMu.Unlock()

	if inst.provider != nil {
		inst.provider.mu.RLock()
		cb := inst.provider.opts.OnDynamicOptionsChanged
		inst.provider.mu.RUnlock()
		if cb != nil {
			go cb()
		}
	}
	return 0
}

func (inst *wasmInstance) connectWS(req GuestWSConnectRequest) int32 {
	connID := strings.TrimSpace(req.ConnID)
	if connID == "" {
		return -2
	}
	if !isWSHostAllowed(req.URL, inst.effectiveAllowedHosts()) {
		return -3
	}
	parsed, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil {
		return -2
	}
	scheme := strings.ToLower(parsed.Scheme)
	hostname := parsed.Hostname()
	port := parsed.Port()
	if port == "" {
		if scheme == "wss" {
			port = "443"
		} else {
			port = "80"
		}
	}
	dialAddr := net.JoinHostPort(hostname, port)

	var replaced *wsConnHandle
	inst.wsMu.Lock()
	if cur, ok := inst.wsConns[connID]; ok && cur != nil {
		cur.manualClose.Store(true)
		delete(inst.wsConns, connID)
		replaced = cur
	}
	if len(inst.wsConns) >= maxWSConnsPerPlugin {
		inst.wsMu.Unlock()
		if replaced != nil {
			replaced.closeHandle()
		}
		return -4
	}
	inst.wsSeq++
	connCtx, connCancel := context.WithCancel(inst.lifeCtx)
	handle := &wsConnHandle{
		id:     connID,
		gen:    inst.wsSeq,
		cancel: connCancel,
	}
	inst.wsConns[connID] = handle
	inst.wsMu.Unlock()

	if replaced != nil {
		replaced.closeHandle()
	}

	go inst.runWSConn(connCtx, handle, req, parsed, dialAddr)
	return 0
}

func (h *wsConnHandle) closeHandle() {
	if h == nil {
		return
	}
	h.manualClose.Store(true)
	if h.cancel != nil {
		h.cancel()
	}
	h.writeMu.Lock()
	conn := h.conn
	h.writeMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (inst *wasmInstance) runWSConn(connCtx context.Context, handle *wsConnHandle, req GuestWSConnectRequest, parsed *url.URL, dialAddr string) {
	dialTimeout := defaultWSDialTimeout
	if req.TimeoutMs > 0 {
		dialTimeout = min(time.Duration(req.TimeoutMs)*time.Millisecond, maxWSDialTimeout)
	}
	dialCtx, dialCancel := context.WithTimeout(connCtx, dialTimeout)
	defer dialCancel()

	scheme := strings.ToLower(parsed.Scheme)
	originScheme := "http"
	if scheme == "wss" {
		originScheme = "https"
	}
	origin := "http://localhost"
	if parsed.Host != "" {
		origin = originScheme + "://" + parsed.Host
	}

	wsCfg, err := websocket.NewConfig(strings.TrimSpace(req.URL), origin)
	if err != nil {
		inst.finishFailedWSDial(handle, err)
		return
	}
	if wsCfg.Header == nil {
		wsCfg.Header = make(http.Header)
	}
	for k, v := range req.Headers {
		if tk := strings.TrimSpace(k); tk != "" {
			wsCfg.Header.Set(tk, v)
		}
	}

	var rawConn net.Conn
	tcpDialer := &net.Dialer{Timeout: dialTimeout}
	if scheme == "wss" {
		tlsDialer := &tls.Dialer{
			NetDialer: tcpDialer,
			Config: &tls.Config{
				ServerName: parsed.Hostname(),
			},
		}
		rawConn, err = tlsDialer.DialContext(dialCtx, "tcp", dialAddr)
	} else {
		rawConn, err = tcpDialer.DialContext(dialCtx, "tcp", dialAddr)
	}
	if err != nil {
		inst.finishFailedWSDial(handle, err)
		return
	}

	handshakeDeadline := time.Now().Add(dialTimeout)
	if dl, ok := dialCtx.Deadline(); ok && dl.Before(handshakeDeadline) {
		handshakeDeadline = dl
	}
	_ = rawConn.SetDeadline(handshakeDeadline)
	conn, err := websocket.NewClient(wsCfg, rawConn)
	if err != nil {
		_ = rawConn.Close()
		inst.finishFailedWSDial(handle, err)
		return
	}
	_ = conn.SetDeadline(time.Time{})
	conn.MaxPayloadBytes = maxWSMessageBytes

	inst.wsMu.Lock()
	if inst.wsConns[handle.id] != handle || handle.manualClose.Load() || inst.lifeCtx.Err() != nil {
		inst.wsMu.Unlock()
		_ = conn.Close()
		return
	}
	handle.writeMu.Lock()
	handle.conn = conn
	handle.writeMu.Unlock()
	inst.wsMu.Unlock()

	if !inst.dispatchWSEvent(GuestWSEvent{ConnID: handle.id, Event: "open"}) {
		inst.removeWSHandleIfCurrent(handle)
		handle.closeHandle()
		return
	}

	for {
		var msg string
		recvErr := websocket.Message.Receive(conn, &msg)
		if recvErr != nil {
			inst.removeWSHandleIfCurrent(handle)
			_ = conn.Close()
			if !handle.manualClose.Load() && inst.lifeCtx.Err() == nil {
				if !errors.Is(recvErr, io.EOF) {
					inst.dispatchWSEvent(GuestWSEvent{
						ConnID: handle.id,
						Event:  "error",
						Error:  recvErr.Error(),
					})
					inst.dispatchWSEvent(GuestWSEvent{
						ConnID: handle.id,
						Event:  "closed",
						Error:  recvErr.Error(),
					})
				} else {
					inst.dispatchWSEvent(GuestWSEvent{
						ConnID: handle.id,
						Event:  "closed",
					})
				}
			}
			return
		}
		if !inst.dispatchWSEvent(GuestWSEvent{
			ConnID: handle.id,
			Event:  "message",
			Data:   msg,
		}) {
			inst.removeWSHandleIfCurrent(handle)
			handle.closeHandle()
			return
		}
	}
}

func (inst *wasmInstance) finishFailedWSDial(handle *wsConnHandle, err error) {
	inst.removeWSHandleIfCurrent(handle)
	if handle.manualClose.Load() || inst.lifeCtx.Err() != nil {
		return
	}
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	inst.dispatchWSEvent(GuestWSEvent{
		ConnID: handle.id,
		Event:  "error",
		Error:  errStr,
	})
	inst.dispatchWSEvent(GuestWSEvent{
		ConnID: handle.id,
		Event:  "closed",
		Error:  errStr,
	})
}

func (inst *wasmInstance) removeWSHandleIfCurrent(handle *wsConnHandle) {
	if handle == nil {
		return
	}
	inst.wsMu.Lock()
	if cur, ok := inst.wsConns[handle.id]; ok && cur == handle {
		delete(inst.wsConns, handle.id)
	}
	inst.wsMu.Unlock()
}

func (inst *wasmInstance) dispatchWSEvent(ev GuestWSEvent) bool {
	if inst.wsEventFn == nil {
		return true
	}
	if st, _ := inst.snapshotState(); st != StatusRunning || inst.lifeCtx.Err() != nil {
		return false
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return false
	}
	_, err = inst.callWithBytes(inst.wsEventFn, raw)
	return err == nil
}

func (inst *wasmInstance) sendWS(connID string, data []byte) int32 {
	if len(data) > maxWSMessageBytes {
		return -5
	}
	inst.wsMu.Lock()
	handle := inst.wsConns[connID]
	inst.wsMu.Unlock()
	if handle == nil {
		return -3
	}

	handle.writeMu.Lock()
	defer handle.writeMu.Unlock()
	if handle.conn == nil {
		return -3
	}
	_ = handle.conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
	err := websocket.Message.Send(handle.conn, string(data))
	_ = handle.conn.SetWriteDeadline(time.Time{})
	if err != nil {
		return -4
	}
	return 0
}

func (inst *wasmInstance) closeWS(connID string) int32 {
	inst.wsMu.Lock()
	handle := inst.wsConns[connID]
	if handle != nil {
		handle.manualClose.Store(true)
		delete(inst.wsConns, connID)
	}
	inst.wsMu.Unlock()
	if handle != nil {
		handle.closeHandle()
	}
	return 0
}

func (inst *wasmInstance) closeAllWS() {
	inst.wsMu.Lock()
	handles := make([]*wsConnHandle, 0, len(inst.wsConns))
	for id, handle := range inst.wsConns {
		if handle != nil {
			handle.manualClose.Store(true)
			handles = append(handles, handle)
		}
		delete(inst.wsConns, id)
	}
	inst.wsMu.Unlock()
	for _, handle := range handles {
		handle.closeHandle()
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
