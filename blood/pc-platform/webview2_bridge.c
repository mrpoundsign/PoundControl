/* Zero-DLL Windows Edge WebView2 COM bridge for PoundControl Property Inspector.
 *
 * Adapted from CrowdDJ/blood/cdj-ytauth/webview2_bridge.c:
 * - Discovers EmbeddedBrowserWebView.dll via EdgeUpdate registry keys (HKLM then HKCU,
 *   KEY_READ | KEY_WOW64_32KEY, channels stable/beta/dev/canary, EBWebView value ->
 *   <dir>\EBWebView\<arch>\EmbeddedBrowserWebView.dll, version >= 86.0.616) with
 *   WebView2Loader.dll fallback.
 * - Runs a self-contained STA Win32 message loop using raw C COM vtables verified
 *   against go-webview2 v1.0.23.
 * - Keeps images enabled so HTML Property Inspector forms & icons render properly.
 * - Applies WebView2 feature-reduction flags and retries with empty/default args on
 *   HRESULT 0x8007139F (ERROR_INVALID_STATE) when reusing an existing UDF.
 * - Supports reusable single PI window with PostMessageW re-navigation + Win32
 *   foreground focus helpers matching internal/ui/pi_viewer_windows.go.
 * - Linux/non-Windows: clean stubs returning unsupported (0 / -1).
 */

#ifndef _CRT_SECURE_NO_WARNINGS
#define _CRT_SECURE_NO_WARNINGS
#endif
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#ifdef _WIN32
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>
#include <objbase.h>
#include <shlwapi.h>
#include <winreg.h>

#define PC_WM_NAVIGATE (WM_APP + 11)

/* Required WebView2 feature-reduction flags for Property Inspector.
 * NOTE: Images stay enabled (no --blink-settings=imagesEnabled=false). */
static const WCHAR kPIFeatureReductionArgs[] =
    L"--disable-extensions --disable-background-networking --disable-sync "
    L"--disable-component-update --disable-default-apps --disable-translate "
    L"--renderer-process-limit=1 --js-flags=--max-old-space-size=128 "
    L"--disable-features=Translate,BackForwardCache,MediaRouter,OptimizationHints,"
    L"PreloadMediaEngagementData,SpareRendererForSitePerProcess,"
    L"msEdgeShoppingAssist,msEdgeSidebarV2,msEdgeCollections";

static const WCHAR kPIDefaultArgs[] = L"";

#if defined(_MSC_VER)
static __declspec(thread) char g_wv2_err[512];
#else
static _Thread_local char g_wv2_err[512];
#endif

static void pc_wv2_set_err(const char *msg) {
    if (!msg) {
        g_wv2_err[0] = '\0';
        return;
    }
    size_t n = strlen(msg);
    if (n >= sizeof(g_wv2_err)) n = sizeof(g_wv2_err) - 1;
    memcpy(g_wv2_err, msg, n);
    g_wv2_err[n] = '\0';
}

/* ---------- Verified WebView2 GUIDs (go-webview2 v1.0.23) ---------- */
static const GUID PC_IID_IUnknown = {
    0x00000000, 0x0000, 0x0000, { 0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46 }
};
static const GUID PC_IID_ICoreWebView2Environment = {
    0xb96d755e, 0x0319, 0x4e92, { 0xa2, 0x96, 0x23, 0x43, 0x6f, 0x46, 0xa1, 0xfc }
};
static const GUID PC_IID_ICoreWebView2EnvironmentOptions = {
    0x2fde08a8, 0x1e9a, 0x4766, { 0x8c, 0x05, 0x95, 0xa9, 0xce, 0xb9, 0xd1, 0xc5 }
};
static const GUID PC_IID_ICoreWebView2EnvironmentOptions2 = {
    0xff85c98a, 0x1ba7, 0x4a6b, { 0x90, 0xc8, 0x2b, 0x75, 0x2c, 0x89, 0xe9, 0xe2 }
};

/* ---------- String & directory helpers ---------- */
static WCHAR *pc_utf8_to_wide_len(const uint8_t *s, int32_t len) {
    if (!s || len <= 0) {
        WCHAR *empty = (WCHAR *)malloc(sizeof(WCHAR));
        if (empty) empty[0] = L'\0';
        return empty;
    }
    int wn = MultiByteToWideChar(CP_UTF8, 0, (const char *)s, len, NULL, 0);
    if (wn <= 0) return NULL;
    WCHAR *ws = (WCHAR *)malloc((size_t)(wn + 1) * sizeof(WCHAR));
    if (!ws) return NULL;
    MultiByteToWideChar(CP_UTF8, 0, (const char *)s, len, ws, wn);
    ws[wn] = L'\0';
    return ws;
}

static WCHAR *pc_ole_dup_wstr(LPCWSTR s) {
    if (!s) s = L"";
    size_t n = wcslen(s) + 1;
    WCHAR *p = (WCHAR *)CoTaskMemAlloc(n * sizeof(WCHAR));
    if (p) memcpy(p, s, n * sizeof(WCHAR));
    return p;
}

static void pc_ensure_dir_wide(LPCWSTR wdir) {
    if (!wdir || !wdir[0]) return;
    WCHAR tmp[MAX_PATH * 2];
    size_t n = wcslen(wdir);
    if (n >= (sizeof(tmp) / sizeof(tmp[0]))) return;
    memcpy(tmp, wdir, (n + 1) * sizeof(WCHAR));
    for (WCHAR *p = tmp + 1; *p; p++) {
        if (*p == L'\\' || *p == L'/') {
            WCHAR save = *p;
            *p = L'\0';
            if (wcslen(tmp) > 2) CreateDirectoryW(tmp, NULL);
            *p = save;
        }
    }
    CreateDirectoryW(tmp, NULL);
}

/* ---------- Foreground focus helpers (matching pi_viewer_windows.go) ---------- */
int32_t pc_wv2_bring_to_foreground(int64_t hwnd_raw) {
    if (hwnd_raw == 0) return 0;
    HWND hwnd = (HWND)(uintptr_t)hwnd_raw;
    DWORD pid = GetCurrentProcessId();
    if (pid != 0) {
        AllowSetForegroundWindow(pid);
    }
    if (IsIconic(hwnd)) {
        ShowWindow(hwnd, SW_RESTORE);
    } else {
        ShowWindow(hwnd, SW_SHOW);
    }
    BringWindowToTop(hwnd);
    SetForegroundWindow(hwnd);
    SetActiveWindow(hwnd);
    return 1;
}

/* ---------- EdgeUpdate Registry Discovery ---------- */
typedef HRESULT (STDAPICALLTYPE *PFN_CreateWebViewEnvInternal)(
    int32_t unknown,
    int32_t runtime_type,
    LPCWSTR user_data_folder,
    void *env_options,
    void *env_completed_handler
);

typedef HRESULT (STDAPICALLTYPE *PFN_CreateCoreWebView2EnvWithOptions)(
    LPCWSTR browser_exe_folder,
    LPCWSTR user_data_folder,
    void *env_options,
    void *env_completed_handler
);

static int pc_parse_ver_ge_min(LPCWSTR ver_str) {
    unsigned a = 0, b = 0, c = 0, d = 0;
    if (swscanf(ver_str, L"%u.%u.%u.%u", &a, &b, &c, &d) < 3) return 0;
    if (a != 86) return a > 86;
    if (b != 0) return b > 0;
    return c >= 616;
}

static int pc_find_embedded_dll_in_folder(LPCWSTR folder, WCHAR *out_path, size_t out_cap) {
#if defined(_M_ARM64) || defined(__aarch64__)
    const WCHAR *arch = L"arm64";
#elif defined(_M_X64) || defined(__x86_64__)
    const WCHAR *arch = L"x64";
#else
    const WCHAR *arch = L"x86";
#endif
    int n = _snwprintf(out_path, out_cap, L"%s\\EBWebView\\%s\\EmbeddedBrowserWebView.dll", folder, arch);
    if (n <= 0 || (size_t)n >= out_cap) return 0;
    DWORD attr = GetFileAttributesW(out_path);
    return (attr != INVALID_FILE_ATTRIBUTES && !(attr & FILE_ATTRIBUTE_DIRECTORY)) ? 1 : 0;
}

static int pc_find_installed_embedded_dll(WCHAR *out_path, size_t out_cap) {
    static const LPCWSTR kChannels[4] = {
        L"Software\\Microsoft\\EdgeUpdate\\ClientState\\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}",
        L"Software\\Microsoft\\EdgeUpdate\\ClientState\\{2CD8A007-E189-409D-A2C8-9AF4EF3C72AA}",
        L"Software\\Microsoft\\EdgeUpdate\\ClientState\\{0D50BFEC-CD6A-4F9A-964C-C7416E3ACB10}",
        L"Software\\Microsoft\\EdgeUpdate\\ClientState\\{65C35B14-6C1D-4122-AC46-7148CC9D6497}"
    };
    static const HKEY kRoots[2] = { HKEY_LOCAL_MACHINE, HKEY_CURRENT_USER };
    for (int ch = 0; ch < 4; ch++) {
        for (int r = 0; r < 2; r++) {
            HKEY hk = NULL;
            if (RegOpenKeyExW(kRoots[r], kChannels[ch], 0, KEY_READ | KEY_WOW64_32KEY, &hk) != ERROR_SUCCESS) {
                continue;
            }
            WCHAR folder[MAX_PATH * 2];
            DWORD fbytes = sizeof(folder) - sizeof(WCHAR);
            DWORD ftype = 0;
            LONG q = RegQueryValueExW(hk, L"EBWebView", NULL, &ftype, (LPBYTE)folder, &fbytes);
            RegCloseKey(hk);
            if (q != ERROR_SUCCESS || (ftype != REG_SZ && ftype != REG_EXPAND_SZ)) {
                continue;
            }
            folder[fbytes / sizeof(WCHAR)] = L'\0';
            if (!folder[0]) continue;
            const WCHAR *base = wcsrchr(folder, L'\\');
            base = base ? (base + 1) : folder;
            if (!pc_parse_ver_ge_min(base)) continue;
            if (pc_find_embedded_dll_in_folder(folder, out_path, out_cap)) {
                return 1;
            }
        }
    }
    return 0;
}

static HMODULE g_wv2_dll = NULL;
static PFN_CreateWebViewEnvInternal g_create_internal = NULL;
static PFN_CreateCoreWebView2EnvWithOptions g_create_loader = NULL;
static int g_wv2_probed = 0;

static int pc_load_webview2_runtime(void) {
    if (g_wv2_probed) {
        return (g_create_internal != NULL || g_create_loader != NULL) ? 1 : 0;
    }
    g_wv2_probed = 1;
    WCHAR dll_path[MAX_PATH * 2];
    if (pc_find_installed_embedded_dll(dll_path, MAX_PATH * 2)) {
        g_wv2_dll = LoadLibraryW(dll_path);
        if (g_wv2_dll) {
            g_create_internal = (PFN_CreateWebViewEnvInternal)(void *)
                GetProcAddress(g_wv2_dll, "CreateWebViewEnvironmentWithOptionsInternal");
            if (g_create_internal) return 1;
            FreeLibrary(g_wv2_dll);
            g_wv2_dll = NULL;
        }
    }
    g_wv2_dll = LoadLibraryA("WebView2Loader.dll");
    if (g_wv2_dll) {
        g_create_loader = (PFN_CreateCoreWebView2EnvWithOptions)(void *)
            GetProcAddress(g_wv2_dll, "CreateCoreWebView2EnvironmentWithOptions");
        if (g_create_loader) return 1;
        FreeLibrary(g_wv2_dll);
        g_wv2_dll = NULL;
    }
    pc_wv2_set_err("Microsoft Edge WebView2 Runtime (EmbeddedBrowserWebView.dll) not found");
    return 0;
}

/* ---------- Minimal raw COM vtable wrappers ---------- */
typedef struct { void **vtbl; } PcComObj;

#define PC_COM_CALL0(obj, idx, ret_t) \
    (((ret_t (STDMETHODCALLTYPE *)(void *))(((PcComObj *)(obj))->vtbl[idx]))(obj))
#define PC_COM_CALL1(obj, idx, ret_t, t1, a1) \
    (((ret_t (STDMETHODCALLTYPE *)(void *, t1))(((PcComObj *)(obj))->vtbl[idx]))(obj, a1))
#define PC_COM_CALL2(obj, idx, ret_t, t1, a1, t2, a2) \
    (((ret_t (STDMETHODCALLTYPE *)(void *, t1, t2))(((PcComObj *)(obj))->vtbl[idx]))(obj, a1, a2))

static ULONG pc_com_addref(void *o) { return o ? PC_COM_CALL0(o, 1, ULONG) : 0; }
static ULONG pc_com_release(void *o) { return o ? PC_COM_CALL0(o, 2, ULONG) : 0; }
static HRESULT pc_com_qi(void *o, const GUID *iid, void **out) {
    return PC_COM_CALL2(o, 0, HRESULT, const GUID *, iid, void **, out);
}

/* ---------- ICoreWebView2EnvironmentOptions + Options2 ---------- */
typedef struct {
    void **vtbl;
    void **vtbl2;
    LONG refs;
    WCHAR *args;
} PcEnvOptions;

static HRESULT STDMETHODCALLTYPE pc_opt_qi(void *this_, const GUID *iid, void **ppv) {
    if (!ppv) return E_POINTER;
    PcEnvOptions *o = (PcEnvOptions *)this_;
    if (IsEqualGUID(iid, &PC_IID_IUnknown) || IsEqualGUID(iid, &PC_IID_ICoreWebView2EnvironmentOptions)) {
        o->refs++;
        *ppv = &o->vtbl;
        return S_OK;
    }
    if (IsEqualGUID(iid, &PC_IID_ICoreWebView2EnvironmentOptions2)) {
        o->refs++;
        *ppv = &o->vtbl2;
        return S_OK;
    }
    *ppv = NULL;
    return E_NOINTERFACE;
}
static ULONG STDMETHODCALLTYPE pc_opt_addref(void *this_) {
    return (ULONG)InterlockedIncrement(&((PcEnvOptions *)this_)->refs);
}
static ULONG STDMETHODCALLTYPE pc_opt_release(void *this_) {
    return (ULONG)InterlockedDecrement(&((PcEnvOptions *)this_)->refs);
}
static HRESULT STDMETHODCALLTYPE pc_opt_get_args(void *this_, LPWSTR *val) {
    *val = pc_ole_dup_wstr(((PcEnvOptions *)this_)->args);
    return S_OK;
}
static HRESULT STDMETHODCALLTYPE pc_opt_nop(void *this_) { (void)this_; return S_FALSE; }
static HRESULT STDMETHODCALLTYPE pc_opt_get_lang(void *this_, LPWSTR *val) {
    (void)this_;
    *val = pc_ole_dup_wstr(L"");
    return S_OK;
}
static HRESULT STDMETHODCALLTYPE pc_opt_get_ver(void *this_, LPWSTR *val) {
    (void)this_;
    *val = pc_ole_dup_wstr(L"86.0.616.0");
    return S_OK;
}
static HRESULT STDMETHODCALLTYPE pc_opt_get_sso(void *this_, BOOL *val) {
    (void)this_;
    *val = FALSE;
    return S_OK;
}
static HRESULT STDMETHODCALLTYPE pc_opt2_qi(void *this_, const GUID *iid, void **ppv) {
    PcEnvOptions *o = (PcEnvOptions *)((uint8_t *)this_ - sizeof(void **));
    return pc_opt_qi(o, iid, ppv);
}
static ULONG STDMETHODCALLTYPE pc_opt2_addref(void *this_) {
    PcEnvOptions *o = (PcEnvOptions *)((uint8_t *)this_ - sizeof(void **));
    return pc_opt_addref(o);
}
static ULONG STDMETHODCALLTYPE pc_opt2_release(void *this_) {
    PcEnvOptions *o = (PcEnvOptions *)((uint8_t *)this_ - sizeof(void **));
    return pc_opt_release(o);
}
static HRESULT STDMETHODCALLTYPE pc_opt2_get_excl(void *this_, BOOL *val) {
    (void)this_;
    *val = FALSE;
    return S_OK;
}

static void *g_pc_env_opt_vtbl[11] = {
    (void *)pc_opt_qi, (void *)pc_opt_addref, (void *)pc_opt_release,
    (void *)pc_opt_get_args, (void *)pc_opt_nop,
    (void *)pc_opt_get_lang, (void *)pc_opt_nop,
    (void *)pc_opt_get_ver,  (void *)pc_opt_nop,
    (void *)pc_opt_get_sso,  (void *)pc_opt_nop
};
static void *g_pc_env_opt2_vtbl[5] = {
    (void *)pc_opt2_qi, (void *)pc_opt2_addref, (void *)pc_opt2_release,
    (void *)pc_opt2_get_excl, (void *)pc_opt_nop
};

/* ---------- Persistent reusable PI window state ---------- */
typedef struct PcPISession PcPISession;

typedef struct {
    void **vtbl;
    PcPISession *sess;
} PcPIHandler;

struct PcPISession {
    HWND hwnd;
    void *env;
    void *ctrl;
    void *wv;
    int width;
    int height;
    WCHAR *wdir;
    WCHAR *initial_title;
    WCHAR *initial_url;
    HANDLE ready_ev;
    int ready_ok;
    char err_msg[512];
    PcPIHandler env_h;
    PcPIHandler ctrl_h;
};

static SRWLOCK g_pi_mu = SRWLOCK_INIT;
static HANDLE g_pi_thread = NULL;
static HWND g_pi_hwnd = NULL;
static PcPISession *g_pi_sess = NULL;
static WCHAR *g_pending_title = NULL;
static WCHAR *g_pending_url = NULL;
static int g_pi_closing = 0;

static void pc_pi_resize(PcPISession *s) {
    if (!s || !s->ctrl || !s->hwnd) return;
    RECT rc;
    if (GetClientRect(s->hwnd, &rc)) {
        (void)PC_COM_CALL1(s->ctrl, 6, HRESULT, RECT, rc); /* put_Bounds slot 6 */
    }
}

static void pc_pi_signal_ready(PcPISession *s, int ok, const char *err) {
    if (!s) return;
    if (!ok && err && err[0] && s->err_msg[0] == '\0') {
        snprintf(s->err_msg, sizeof(s->err_msg), "%s", err);
    }
    s->ready_ok = ok;
    if (s->ready_ev) {
        SetEvent(s->ready_ev);
    }
}

static HRESULT STDMETHODCALLTYPE pc_h_qi(void *this_, const GUID *iid, void **ppv) {
    (void)iid;
    if (ppv) *ppv = this_;
    return S_OK;
}
static ULONG STDMETHODCALLTYPE pc_h_addref(void *this_) { (void)this_; return 1; }
static ULONG STDMETHODCALLTYPE pc_h_release(void *this_) { (void)this_; return 1; }

static HRESULT STDMETHODCALLTYPE pc_ctrl_invoke(void *this_, HRESULT hr, void *ctrl) {
    PcPISession *s = ((PcPIHandler *)this_)->sess;
    if (FAILED(hr) || !ctrl) {
        pc_pi_signal_ready(s, 0, "Failed creating WebView2 controller");
        if (s && s->hwnd) PostMessageW(s->hwnd, WM_CLOSE, 0, 0);
        return S_OK;
    }
    pc_com_addref(ctrl);
    s->ctrl = ctrl;
    void *wv = NULL;
    if (FAILED(PC_COM_CALL1(ctrl, 25, HRESULT, void **, &wv)) || !wv) { /* get_CoreWebView2 slot 25 */
        pc_pi_signal_ready(s, 0, "Failed obtaining CoreWebView2");
        PostMessageW(s->hwnd, WM_CLOSE, 0, 0);
        return S_OK;
    }
    s->wv = wv;

    (void)PC_COM_CALL1(ctrl, 4, HRESULT, BOOL, TRUE); /* put_IsVisible slot 4 */
    pc_pi_resize(s);
    ShowWindow(s->hwnd, SW_SHOW);
    UpdateWindow(s->hwnd);
    pc_wv2_bring_to_foreground((int64_t)(uintptr_t)s->hwnd);

    if (s->initial_url && s->initial_url[0]) {
        (void)PC_COM_CALL1(wv, 5, HRESULT, LPCWSTR, s->initial_url); /* Navigate slot 5 */
    }
    pc_pi_signal_ready(s, 1, NULL);
    return S_OK;
}
static void *g_pc_ctrl_vtbl[4] = {
    (void *)pc_h_qi, (void *)pc_h_addref, (void *)pc_h_release, (void *)pc_ctrl_invoke
};

static HRESULT STDMETHODCALLTYPE pc_env_invoke(void *this_, HRESULT hr, void *env) {
    PcPISession *s = ((PcPIHandler *)this_)->sess;
    if (FAILED(hr) || !env) {
        pc_pi_signal_ready(s, 0, "Failed creating WebView2 environment");
        if (s && s->hwnd) PostMessageW(s->hwnd, WM_CLOSE, 0, 0);
        return S_OK;
    }
    void *qi_env = NULL;
    if (SUCCEEDED(pc_com_qi(env, &PC_IID_ICoreWebView2Environment, &qi_env)) && qi_env) {
        s->env = qi_env;
    } else {
        pc_com_addref(env);
        s->env = env;
    }
    s->ctrl_h.vtbl = g_pc_ctrl_vtbl;
    s->ctrl_h.sess = s;
    HRESULT chr = PC_COM_CALL2(s->env, 3, HRESULT, HWND, s->hwnd, void *, &s->ctrl_h); /* CreateCoreWebView2Controller slot 3 */
    if (FAILED(chr)) {
        pc_pi_signal_ready(s, 0, "CreateCoreWebView2Controller failed");
        PostMessageW(s->hwnd, WM_CLOSE, 0, 0);
    }
    return S_OK;
}
static void *g_pc_env_vtbl[4] = {
    (void *)pc_h_qi, (void *)pc_h_addref, (void *)pc_h_release, (void *)pc_env_invoke
};

static LRESULT CALLBACK pc_wv2_wndproc(HWND hwnd, UINT umsg, WPARAM wp, LPARAM lp) {
    AcquireSRWLockShared(&g_pi_mu);
    PcPISession *s = g_pi_sess;
    ReleaseSRWLockShared(&g_pi_mu);

    if (umsg == WM_SIZE && s && s->hwnd == hwnd) {
        pc_pi_resize(s);
        return 0;
    }
    if (umsg == PC_WM_NAVIGATE && s && s->hwnd == hwnd) {
        AcquireSRWLockExclusive(&g_pi_mu);
        WCHAR *wtitle = g_pending_title;
        WCHAR *wurl = g_pending_url;
        g_pending_title = NULL;
        g_pending_url = NULL;
        ReleaseSRWLockExclusive(&g_pi_mu);

        if (wtitle && wtitle[0]) {
            SetWindowTextW(hwnd, wtitle);
        }
        if (wurl && wurl[0] && s->wv) {
            (void)PC_COM_CALL1(s->wv, 5, HRESULT, LPCWSTR, wurl); /* Navigate slot 5 */
        }
        pc_wv2_bring_to_foreground((int64_t)(uintptr_t)hwnd);
        free(wtitle);
        free(wurl);
        return 0;
    }
    if (umsg == WM_CLOSE) {
        DestroyWindow(hwnd);
        return 0;
    }
    if (umsg == WM_DESTROY) {
        PostQuitMessage(0);
        return 0;
    }
    return DefWindowProcW(hwnd, umsg, wp, lp);
}

static int pc_ensure_wv2_class(HINSTANCE hinst) {
    static int registered = 0;
    if (registered) return 1;
    WNDCLASSEXW wc;
    memset(&wc, 0, sizeof(wc));
    wc.cbSize = sizeof(wc);
    wc.lpfnWndProc = pc_wv2_wndproc;
    wc.hInstance = hinst;
    wc.hCursor = LoadCursorW(NULL, MAKEINTRESOURCEW(32512));
    wc.lpszClassName = L"PoundControlBloodWebView2PI";
    if (!RegisterClassExW(&wc) && GetLastError() != ERROR_CLASS_ALREADY_EXISTS) {
        return 0;
    }
    registered = 1;
    return 1;
}

static DWORD WINAPI pc_pi_sta_thread(LPVOID param) {
    PcPISession *s = (PcPISession *)param;
    HRESULT co_hr = CoInitializeEx(NULL, COINIT_APARTMENTTHREADED);
    int did_co = (co_hr == S_OK || co_hr == S_FALSE);
    if (FAILED(co_hr) && co_hr != S_FALSE) {
        pc_pi_signal_ready(s, 0, "CoInitializeEx(COINIT_APARTMENTTHREADED) failed");
        goto cleanup;
    }

    HINSTANCE hinst = GetModuleHandleW(NULL);
    if (!pc_ensure_wv2_class(hinst)) {
        pc_pi_signal_ready(s, 0, "RegisterClassExW failed");
        goto cleanup;
    }

    int w = s->width > 120 ? s->width : 440;
    int h = s->height > 120 ? s->height : 640;
    int sx = GetSystemMetrics(SM_CXSCREEN);
    int sy = GetSystemMetrics(SM_CYSCREEN);
    int px = (sx > w) ? (sx - w) / 2 : CW_USEDEFAULT;
    int py = (sy > h) ? (sy - h) / 2 : CW_USEDEFAULT;

    LPCWSTR title = (s->initial_title && s->initial_title[0])
        ? s->initial_title
        : L"Property Inspector — PoundControl";

    HWND hwnd = CreateWindowExW(
        0, L"PoundControlBloodWebView2PI", title, WS_OVERLAPPEDWINDOW,
        px, py, w, h, NULL, NULL, hinst, NULL);
    if (!hwnd) {
        pc_pi_signal_ready(s, 0, "CreateWindowExW failed");
        goto cleanup;
    }
    s->hwnd = hwnd;

    AcquireSRWLockExclusive(&g_pi_mu);
    int closing_early = g_pi_closing;
    if (!closing_early) {
        g_pi_hwnd = hwnd;
        g_pi_sess = s;
    }
    ReleaseSRWLockExclusive(&g_pi_mu);

    if (closing_early) {
        DestroyWindow(hwnd);
        pc_pi_signal_ready(s, 0, "closed before startup");
        goto cleanup;
    }

    s->env_h.vtbl = g_pc_env_vtbl;
    s->env_h.sess = s;

    PcEnvOptions opts = {
        g_pc_env_opt_vtbl, g_pc_env_opt2_vtbl, 1,
        (WCHAR *)kPIFeatureReductionArgs
    };

    HRESULT hr = E_FAIL;
    if (g_create_internal) {
        hr = g_create_internal(1, 0, s->wdir, &opts, &s->env_h);
    } else if (g_create_loader) {
        hr = g_create_loader(NULL, s->wdir, &opts, &s->env_h);
    }
    /* Required fallback: existing UDF environment created with different args returns 0x8007139F. */
    if (hr == (HRESULT)0x8007139F) {
        opts.args = (WCHAR *)kPIDefaultArgs;
        if (g_create_internal) {
            hr = g_create_internal(1, 0, s->wdir, &opts, &s->env_h);
        } else if (g_create_loader) {
            hr = g_create_loader(NULL, s->wdir, &opts, &s->env_h);
        }
    }
    if (FAILED(hr)) {
        AcquireSRWLockExclusive(&g_pi_mu);
        if (g_pi_hwnd == hwnd) g_pi_hwnd = NULL;
        if (g_pi_sess == s) g_pi_sess = NULL;
        ReleaseSRWLockExclusive(&g_pi_mu);
        DestroyWindow(hwnd);
        pc_pi_signal_ready(s, 0, "CreateWebViewEnvironmentWithOptionsInternal failed");
        goto cleanup;
    }

    MSG m;
    while (GetMessageW(&m, NULL, 0, 0) > 0) {
        TranslateMessage(&m);
        DispatchMessageW(&m);
    }

cleanup:
    AcquireSRWLockExclusive(&g_pi_mu);
    if (g_pi_sess == s) {
        g_pi_sess = NULL;
        g_pi_hwnd = NULL;
    }
    if (g_pi_thread != NULL) {
        CloseHandle(g_pi_thread);
        g_pi_thread = NULL;
    }
    free(g_pending_title); g_pending_title = NULL;
    free(g_pending_url); g_pending_url = NULL;
    ReleaseSRWLockExclusive(&g_pi_mu);

    if (s->ctrl) { (void)PC_COM_CALL0(s->ctrl, 24, HRESULT); pc_com_release(s->ctrl); } /* Close slot 24 */
    if (s->wv) pc_com_release(s->wv);
    if (s->env) pc_com_release(s->env);
    if (did_co) CoUninitialize();
    free(s->wdir);
    free(s->initial_title);
    free(s->initial_url);
    if (s->ready_ev) CloseHandle(s->ready_ev);
    free(s);
    return 0;
}

int32_t pc_wv2_available(void) {
    return pc_load_webview2_runtime() ? 1 : 0;
}

int32_t pc_wv2_is_open(void) {
    AcquireSRWLockShared(&g_pi_mu);
    int open = (g_pi_hwnd != NULL) ? 1 : 0;
    ReleaseSRWLockShared(&g_pi_mu);
    return open;
}

int32_t pc_wv2_open(
    const uint8_t *title_utf8, int32_t title_len,
    const uint8_t *url_utf8, int32_t url_len,
    int32_t width, int32_t height,
    const uint8_t *data_dir_utf8, int32_t dir_len
) {
    if (!pc_load_webview2_runtime()) return 0;
    if (!url_utf8 || url_len <= 0) {
        pc_wv2_set_err("empty Property Inspector URL");
        return 0;
    }

    WCHAR *wtitle = pc_utf8_to_wide_len(title_utf8, title_len);
    WCHAR *wurl = pc_utf8_to_wide_len(url_utf8, url_len);
    if (!wurl || !wurl[0]) {
        free(wtitle);
        free(wurl);
        pc_wv2_set_err("invalid UTF-8 Property Inspector URL");
        return 0;
    }

    AcquireSRWLockExclusive(&g_pi_mu);
    if (g_pi_hwnd != NULL && IsWindow(g_pi_hwnd)) {
        free(g_pending_title);
        free(g_pending_url);
        g_pending_title = wtitle;
        g_pending_url = wurl;
        HWND hw = g_pi_hwnd;
        ReleaseSRWLockExclusive(&g_pi_mu);
        PostMessageW(hw, PC_WM_NAVIGATE, 0, 0);
        return 1;
    }
    g_pi_closing = 0;
    ReleaseSRWLockExclusive(&g_pi_mu);

    WCHAR *wdir = pc_utf8_to_wide_len(data_dir_utf8, dir_len);
    if (!wdir || !wdir[0]) {
        free(wdir);
        WCHAR tmp[MAX_PATH];
        GetTempPathW(MAX_PATH, tmp);
        wdir = (WCHAR *)malloc(MAX_PATH * 2 * sizeof(WCHAR));
        if (wdir) {
            _snwprintf(wdir, MAX_PATH * 2, L"%sPoundControl-WebView2", tmp);
        }
    }
    if (wdir) pc_ensure_dir_wide(wdir);

    PcPISession *s = (PcPISession *)calloc(1, sizeof(PcPISession));
    if (!s) {
        free(wtitle);
        free(wurl);
        free(wdir);
        pc_wv2_set_err("out of memory creating WebView2 session");
        return 0;
    }
    s->width = width;
    s->height = height;
    s->wdir = wdir;
    s->initial_title = wtitle;
    s->initial_url = wurl;
    s->ready_ev = CreateEventW(NULL, TRUE, FALSE, NULL);

    HANDLE th = CreateThread(NULL, 0, pc_pi_sta_thread, s, 0, NULL);
    if (!th) {
        free(s->wdir);
        free(s->initial_title);
        free(s->initial_url);
        if (s->ready_ev) CloseHandle(s->ready_ev);
        free(s);
        pc_wv2_set_err("CreateThread for WebView2 PI failed");
        return 0;
    }

    AcquireSRWLockExclusive(&g_pi_mu);
    g_pi_thread = th;
    ReleaseSRWLockExclusive(&g_pi_mu);

    if (s->ready_ev) {
        WaitForSingleObject(s->ready_ev, 10000);
    }
    int ok = s->ready_ok;
    if (!ok && s->err_msg[0]) {
        pc_wv2_set_err(s->err_msg);
    }
    return ok ? 1 : 0;
}

int32_t pc_wv2_close_all(void) {
    AcquireSRWLockExclusive(&g_pi_mu);
    g_pi_closing = 1;
    HWND hw = g_pi_hwnd;
    ReleaseSRWLockExclusive(&g_pi_mu);
    if (hw != NULL) {
        PostMessageW(hw, WM_CLOSE, 0, 0);
    }
    return 1;
}

int32_t pc_wv2_last_error(uint8_t *out, int32_t cap) {
    if (!out || cap <= 0) return 0;
    size_t n = strlen(g_wv2_err);
    if ((int32_t)n > cap) n = (size_t)cap;
    if (n > 0) memcpy(out, g_wv2_err, n);
    return (int32_t)n;
}

#else
/* ---------- Linux / non-Windows stubs ---------- */

static _Thread_local char g_wv2_err[512];

static void pc_wv2_set_err(const char *msg) {
    if (!msg) {
        g_wv2_err[0] = '\0';
        return;
    }
    size_t n = strlen(msg);
    if (n >= sizeof(g_wv2_err)) n = sizeof(g_wv2_err) - 1;
    memcpy(g_wv2_err, msg, n);
    g_wv2_err[n] = '\0';
}

int32_t pc_wv2_available(void) {
    pc_wv2_set_err("WebView2 Property Inspector is only supported on Windows");
    return 0;
}

int32_t pc_wv2_open(
    const uint8_t *title_utf8, int32_t title_len,
    const uint8_t *url_utf8, int32_t url_len,
    int32_t width, int32_t height,
    const uint8_t *data_dir_utf8, int32_t dir_len
) {
    (void)title_utf8; (void)title_len;
    (void)url_utf8; (void)url_len;
    (void)width; (void)height;
    (void)data_dir_utf8; (void)dir_len;
    pc_wv2_set_err("WebView2 Property Inspector is not supported on this platform");
    return 0;
}

int32_t pc_wv2_close_all(void) {
    return 1;
}

int32_t pc_wv2_is_open(void) {
    return 0;
}

int32_t pc_wv2_last_error(uint8_t *out, int32_t cap) {
    if (!out || cap <= 0) return 0;
    size_t n = strlen(g_wv2_err);
    if ((int32_t)n > cap) n = (size_t)cap;
    if (n > 0) memcpy(out, g_wv2_err, n);
    return (int32_t)n;
}

int32_t pc_wv2_bring_to_foreground(int64_t hwnd_raw) {
    (void)hwnd_raw;
    return 0;
}

#endif
