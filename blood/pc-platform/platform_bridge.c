// PoundControl native platform C bridge:
//   - Global hotkeys (Windows RegisterHotKey message thread; Linux stub)
//   - Screen-lock monitor (Windows WTSQuerySessionInformationW + OpenInputDesktop +
//     WTSRegisterSessionNotification; Linux stub returning -1)
//   - Single-instance lock (Windows named mutex + AllowSetForegroundWindow; Linux flock)
//   - App/URL/hotkey/text/media/clipboard driver (Windows ShellExecuteW / CreateProcessW /
//     SendInput; Linux clean stubs for Blood Process fallback)
//   - System tray icon & menu event queue (Windows Shell_NotifyIconW; Linux stub)
//   - Native file/folder picker dialog (Windows GetOpenFileNameW / GetSaveFileNameW /
//     IFileOpenDialog; Linux returns -2 so Blood uses zenity/kdialog)

#ifndef _CRT_SECURE_NO_WARNINGS
#define _CRT_SECURE_NO_WARNINGS
#endif
#include <math.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#ifdef _WIN32
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <winsock2.h>
#include <ws2tcpip.h>
#include <iphlpapi.h>
#include <windows.h>
#include <commdlg.h>
#include <objbase.h>
#include <shellapi.h>
#include <shobjidl.h>
#include <wtsapi32.h>
#include "app_icon_png.h"

static WCHAR *pc_plat_utf8_to_wide(const uint8_t *s, int32_t len) {
    if (!s || len <= 0) {
        WCHAR *e = (WCHAR *)malloc(sizeof(WCHAR));
        if (e) e[0] = L'\0';
        return e;
    }
    int wn = MultiByteToWideChar(CP_UTF8, 0, (const char *)s, len, NULL, 0);
    if (wn <= 0) return NULL;
    WCHAR *ws = (WCHAR *)malloc((size_t)(wn + 1) * sizeof(WCHAR));
    if (!ws) return NULL;
    MultiByteToWideChar(CP_UTF8, 0, (const char *)s, len, ws, wn);
    ws[wn] = L'\0';
    return ws;
}

static int32_t pc_plat_wide_to_utf8(LPCWSTR ws, uint8_t *out, int32_t cap) {
    if (!ws || !out || cap <= 0) return 0;
    int n = WideCharToMultiByte(CP_UTF8, 0, ws, -1, (char *)out, cap, NULL, NULL);
    if (n <= 1) return 0;
    return n - 1;
}

// =========================================================================
// Global Hotkeys (RegisterHotKey thread + ring buffer)
// =========================================================================

#define PC_MAX_HOTKEYS 128
#define PC_HK_RING_SIZE 64

typedef struct {
    int32_t id;
    uint32_t mod;
    uint32_t vk;
} PcHkSpec;

static SRWLOCK g_hk_mu = SRWLOCK_INIT;
static PcHkSpec g_hk_specs[PC_MAX_HOTKEYS];
static int32_t g_hk_spec_count = 0;
static int32_t g_hk_reg_count = 0;
static int32_t g_hk_ring[PC_HK_RING_SIZE];
static int32_t g_hk_head = 0;
static int32_t g_hk_tail = 0;
static HANDLE g_hk_thread = NULL;
static DWORD g_hk_tid = 0;
static HANDLE g_hk_ready = NULL;

int32_t pc_hotkey_available(void) { return 1; }

int32_t pc_hotkey_clear(void) {
    AcquireSRWLockExclusive(&g_hk_mu);
    g_hk_spec_count = 0;
    ReleaseSRWLockExclusive(&g_hk_mu);
    return 1;
}

int32_t pc_hotkey_add(int32_t id, uint32_t mod, uint32_t vk) {
    AcquireSRWLockExclusive(&g_hk_mu);
    if (g_hk_spec_count >= PC_MAX_HOTKEYS) {
        ReleaseSRWLockExclusive(&g_hk_mu);
        return 0;
    }
    g_hk_specs[g_hk_spec_count].id = id;
    g_hk_specs[g_hk_spec_count].mod = mod;
    g_hk_specs[g_hk_spec_count].vk = vk;
    g_hk_spec_count++;
    ReleaseSRWLockExclusive(&g_hk_mu);
    return 1;
}

static DWORD WINAPI pc_hk_thread_proc(LPVOID param) {
    (void)param;
    DWORD tid = GetCurrentThreadId();
    int32_t registered_ids[PC_MAX_HOTKEYS];
    int32_t reg_n = 0;

    MSG peek_msg;
    PeekMessageW(&peek_msg, NULL, WM_USER, WM_USER, PM_NOREMOVE);

    AcquireSRWLockExclusive(&g_hk_mu);
    g_hk_tid = tid;
    int32_t count = g_hk_spec_count;
    PcHkSpec local[PC_MAX_HOTKEYS];
    memcpy(local, g_hk_specs, (size_t)count * sizeof(PcHkSpec));
    ReleaseSRWLockExclusive(&g_hk_mu);

    for (int32_t i = 0; i < count; i++) {
        if (RegisterHotKey(NULL, local[i].id, local[i].mod, local[i].vk)) {
            registered_ids[reg_n++] = local[i].id;
        }
    }

    AcquireSRWLockExclusive(&g_hk_mu);
    g_hk_reg_count = reg_n;
    if (g_hk_ready) SetEvent(g_hk_ready);
    ReleaseSRWLockExclusive(&g_hk_mu);

    if (reg_n > 0) {
        MSG msg;
        while (GetMessageW(&msg, NULL, 0, 0) > 0) {
            if (msg.message == WM_HOTKEY) {
                AcquireSRWLockExclusive(&g_hk_mu);
                int32_t next = (g_hk_head + 1) % PC_HK_RING_SIZE;
                if (next != g_hk_tail) {
                    g_hk_ring[g_hk_head] = (int32_t)msg.wParam;
                    g_hk_head = next;
                }
                ReleaseSRWLockExclusive(&g_hk_mu);
            }
        }
    }

    for (int32_t i = 0; i < reg_n; i++) {
        UnregisterHotKey(NULL, registered_ids[i]);
    }
    AcquireSRWLockExclusive(&g_hk_mu);
    g_hk_reg_count = 0;
    g_hk_tid = 0;
    ReleaseSRWLockExclusive(&g_hk_mu);
    return 0;
}

int32_t pc_hotkey_stop(void) {
    AcquireSRWLockExclusive(&g_hk_mu);
    DWORD tid = g_hk_tid;
    HANDLE th = g_hk_thread;
    g_hk_thread = NULL;
    g_hk_tid = 0;
    ReleaseSRWLockExclusive(&g_hk_mu);

    if (tid != 0) PostThreadMessageW(tid, WM_QUIT, 0, 0);
    if (th != NULL) {
        WaitForSingleObject(th, 3000);
        CloseHandle(th);
    }
    AcquireSRWLockExclusive(&g_hk_mu);
    g_hk_head = 0;
    g_hk_tail = 0;
    g_hk_reg_count = 0;
    if (g_hk_ready) { CloseHandle(g_hk_ready); g_hk_ready = NULL; }
    ReleaseSRWLockExclusive(&g_hk_mu);
    return 1;
}

int32_t pc_hotkey_start(void) {
    pc_hotkey_stop();
    AcquireSRWLockExclusive(&g_hk_mu);
    if (g_hk_spec_count == 0) {
        ReleaseSRWLockExclusive(&g_hk_mu);
        return 0;
    }
    g_hk_ready = CreateEventW(NULL, TRUE, FALSE, NULL);
    HANDLE th = CreateThread(NULL, 0, pc_hk_thread_proc, NULL, 0, NULL);
    g_hk_thread = th;
    HANDLE ev = g_hk_ready;
    ReleaseSRWLockExclusive(&g_hk_mu);

    if (!th) return 0;
    if (ev) WaitForSingleObject(ev, 3000);
    AcquireSRWLockShared(&g_hk_mu);
    int32_t reg = g_hk_reg_count;
    ReleaseSRWLockShared(&g_hk_mu);
    return reg;
}

int32_t pc_hotkey_registered_count(void) {
    AcquireSRWLockShared(&g_hk_mu);
    int32_t reg = g_hk_reg_count;
    ReleaseSRWLockShared(&g_hk_mu);
    return reg;
}

int32_t pc_hotkey_poll(void) {
    int32_t id = -1;
    AcquireSRWLockExclusive(&g_hk_mu);
    if (g_hk_tail != g_hk_head) {
        id = g_hk_ring[g_hk_tail];
        g_hk_tail = (g_hk_tail + 1) % PC_HK_RING_SIZE;
    }
    ReleaseSRWLockExclusive(&g_hk_mu);
    return id;
}

// =========================================================================
// Screen-Lock Monitor (WTSQuerySessionInformationW + WTSRegisterSessionNotification)
// =========================================================================

#ifndef NOTIFY_FOR_THIS_SESSION
#define NOTIFY_FOR_THIS_SESSION 0
#endif
#ifndef WM_WTSSESSION_CHANGE
#define WM_WTSSESSION_CHANGE 0x02B1
#endif
#ifndef WTS_SESSION_LOCK
#define WTS_SESSION_LOCK 0x7
#endif
#ifndef WTS_SESSION_UNLOCK
#define WTS_SESSION_UNLOCK 0x8
#endif

static SRWLOCK g_sl_mu = SRWLOCK_INIT;
static HANDLE g_sl_thread = NULL;
static HWND g_sl_hwnd = NULL;
static int32_t g_sl_event = 0; // 0=none, 1=locked, 2=unlocked

int32_t pc_screenlock_available(void) { return 1; }

int32_t pc_screenlock_is_locked(void) {
    LPWSTR buf = NULL;
    DWORD bytes = 0;
    if (WTSQuerySessionInformationW(WTS_CURRENT_SERVER_HANDLE, WTS_CURRENT_SESSION, WTSSessionInfoEx, &buf, &bytes) && buf) {
        if (bytes >= sizeof(WTSINFOEXW)) {
            const WTSINFOEXW *info = (const WTSINFOEXW *)(const void *)buf;
            if (info->Level == 1) {
                LONG flags = info->Data.WTSInfoExLevel1.SessionFlags;
                WTSFreeMemory(buf);
                if (flags == 0) return 1; // WTS_SESSIONSTATE_LOCK
                if (flags == 1) return 0; // WTS_SESSIONSTATE_UNLOCK
            } else {
                WTSFreeMemory(buf);
            }
        } else {
            WTSFreeMemory(buf);
        }
    }
    HDESK desk = OpenInputDesktop(0, FALSE, DESKTOP_READOBJECTS);
    if (!desk) {
        return (GetLastError() == ERROR_ACCESS_DENIED) ? 1 : -1;
    }
    WCHAR name[256];
    DWORD needed = 0;
    int32_t locked = -1;
    if (GetUserObjectInformationW(desk, UOI_NAME, name, sizeof(name), &needed)) {
        if (_wcsicmp(name, L"winlogon") == 0 || _wcsicmp(name, L"screen-saver") == 0) {
            locked = 1;
        } else {
            locked = 0;
        }
    }
    CloseDesktop(desk);
    return locked;
}

static LRESULT CALLBACK pc_sl_wndproc(HWND hwnd, UINT umsg, WPARAM wp, LPARAM lp) {
    if (umsg == WM_WTSSESSION_CHANGE) {
        AcquireSRWLockExclusive(&g_sl_mu);
        if (wp == WTS_SESSION_LOCK) g_sl_event = 1;
        else if (wp == WTS_SESSION_UNLOCK) g_sl_event = 2;
        ReleaseSRWLockExclusive(&g_sl_mu);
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

static DWORD WINAPI pc_sl_thread_proc(LPVOID param) {
    (void)param;
    HINSTANCE hinst = GetModuleHandleW(NULL);
    WNDCLASSEXW wc;
    memset(&wc, 0, sizeof(wc));
    wc.cbSize = sizeof(wc);
    wc.lpfnWndProc = pc_sl_wndproc;
    wc.hInstance = hinst;
    wc.lpszClassName = L"PoundControlScreenLockMsg";
    RegisterClassExW(&wc);

    HWND hwnd = CreateWindowExW(0, wc.lpszClassName, L"", 0, 0, 0, 0, 0, HWND_MESSAGE, NULL, hinst, NULL);
    if (!hwnd) return 0;
    WTSRegisterSessionNotification(hwnd, NOTIFY_FOR_THIS_SESSION);

    AcquireSRWLockExclusive(&g_sl_mu);
    g_sl_hwnd = hwnd;
    ReleaseSRWLockExclusive(&g_sl_mu);

    MSG m;
    while (GetMessageW(&m, NULL, 0, 0) > 0) {
        TranslateMessage(&m);
        DispatchMessageW(&m);
    }

    WTSUnRegisterSessionNotification(hwnd);
    AcquireSRWLockExclusive(&g_sl_mu);
    g_sl_hwnd = NULL;
    ReleaseSRWLockExclusive(&g_sl_mu);
    return 0;
}

int32_t pc_screenlock_start_monitor(void) {
    AcquireSRWLockExclusive(&g_sl_mu);
    if (g_sl_thread != NULL) {
        ReleaseSRWLockExclusive(&g_sl_mu);
        return 1;
    }
    g_sl_thread = CreateThread(NULL, 0, pc_sl_thread_proc, NULL, 0, NULL);
    int32_t ok = g_sl_thread != NULL ? 1 : 0;
    ReleaseSRWLockExclusive(&g_sl_mu);
    return ok;
}

int32_t pc_screenlock_stop_monitor(void) {
    AcquireSRWLockExclusive(&g_sl_mu);
    HWND hw = g_sl_hwnd;
    HANDLE th = g_sl_thread;
    g_sl_thread = NULL;
    ReleaseSRWLockExclusive(&g_sl_mu);
    if (hw) PostMessageW(hw, WM_CLOSE, 0, 0);
    if (th) {
        WaitForSingleObject(th, 2000);
        CloseHandle(th);
    }
    return 1;
}

int32_t pc_screenlock_poll_event(void) {
    AcquireSRWLockExclusive(&g_sl_mu);
    int32_t ev = g_sl_event;
    g_sl_event = 0;
    ReleaseSRWLockExclusive(&g_sl_mu);
    return ev;
}

// =========================================================================
// Single-instance lock (named mutex)
// =========================================================================

static HANDLE g_inst_mutex = NULL;

int32_t pc_singleinstance_try_lock(const char *name) {
    if (g_inst_mutex) return 1;
    const char *mname = (name && name[0]) ? name : "Local\\PoundControl-Blood-SingleInstance";
    HANDLE h = CreateMutexA(NULL, TRUE, mname);
    if (!h) return 0;
    if (GetLastError() == ERROR_ALREADY_EXISTS) {
        CloseHandle(h);
        return 0;
    }
    g_inst_mutex = h;
    return 1;
}

int32_t pc_singleinstance_unlock(void) {
    if (g_inst_mutex) {
        CloseHandle(g_inst_mutex);
        g_inst_mutex = NULL;
    }
    return 1;
}

int32_t pc_singleinstance_allow_foreground(int32_t pid) {
    if (pid <= 0) return 0;
    return AllowSetForegroundWindow((DWORD)pid) ? 1 : 0;
}

// =========================================================================
// App / URL / SendInput / Media / Clipboard driver
// =========================================================================

int32_t pc_platform_open_url(const uint8_t *utf8, int32_t len) {
    if (!utf8 || len <= 0) return 0;
    WCHAR *wurl = pc_plat_utf8_to_wide(utf8, len);
    if (!wurl || !wurl[0]) { free(wurl); return 0; }
    HINSTANCE r = ShellExecuteW(NULL, L"open", wurl, NULL, NULL, SW_SHOWNORMAL);
    free(wurl);
    return ((intptr_t)r > 32) ? 1 : 0;
}

int32_t pc_platform_spawn(const uint8_t *cmdline_utf8, int32_t cmd_len, const uint8_t *cwd_utf8, int32_t cwd_len, int32_t hide_window) {
    if (!cmdline_utf8 || cmd_len <= 0) return 0;
    WCHAR *wcmd = pc_plat_utf8_to_wide(cmdline_utf8, cmd_len);
    WCHAR *wcwd = (cwd_utf8 && cwd_len > 0) ? pc_plat_utf8_to_wide(cwd_utf8, cwd_len) : NULL;
    if (!wcmd) { free(wcwd); return 0; }
    STARTUPINFOW si;
    PROCESS_INFORMATION pi;
    memset(&si, 0, sizeof(si));
    memset(&pi, 0, sizeof(pi));
    si.cb = sizeof(si);
    DWORD flags = hide_window ? CREATE_NO_WINDOW : 0;
    BOOL ok = CreateProcessW(NULL, wcmd, NULL, NULL, FALSE, flags, NULL, wcwd, &si, &pi);
    free(wcmd);
    free(wcwd);
    if (!ok) return 0;
    CloseHandle(pi.hThread);
    CloseHandle(pi.hProcess);
    return 1;
}

static INPUT pc_vk_input(uint16_t vk, int ext, int up) {
    INPUT in;
    memset(&in, 0, sizeof(in));
    in.type = INPUT_KEYBOARD;
    in.ki.wVk = vk;
    in.ki.dwFlags = (ext ? KEYEVENTF_EXTENDEDKEY : 0) | (up ? KEYEVENTF_KEYUP : 0);
    return in;
}

int32_t pc_platform_send_hotkey(int32_t ctrl, int32_t shift, int32_t alt, int32_t win, uint32_t vk, int32_t ext) {
    INPUT inputs[10];
    uint16_t mods[4];
    int nm = 0, n = 0;
    if (ctrl) mods[nm++] = VK_CONTROL;
    if (shift) mods[nm++] = VK_SHIFT;
    if (alt) mods[nm++] = VK_MENU;
    if (win) mods[nm++] = VK_LWIN;
    for (int i = 0; i < nm; i++) inputs[n++] = pc_vk_input(mods[i], 0, 0);
    inputs[n++] = pc_vk_input((uint16_t)vk, ext, 0);
    inputs[n++] = pc_vk_input((uint16_t)vk, ext, 1);
    for (int i = nm - 1; i >= 0; i--) inputs[n++] = pc_vk_input(mods[i], 0, 1);
    return SendInput((UINT)n, inputs, sizeof(INPUT)) > 0 ? 1 : 0;
}

int32_t pc_platform_type_text(const uint8_t *utf8, int32_t len) {
    if (!utf8 || len <= 0) return 1;
    WCHAR *ws = pc_plat_utf8_to_wide(utf8, len);
    if (!ws) return 0;
    size_t wlen = wcslen(ws);
    INPUT *inputs = (INPUT *)calloc(wlen * 2 + 1, sizeof(INPUT));
    if (!inputs) { free(ws); return 0; }
    UINT n = 0;
    for (size_t i = 0; i < wlen; i++) {
        WCHAR c = ws[i];
        if (c == L'\r') continue;
        if (c == L'\n') {
            inputs[n++] = pc_vk_input(VK_RETURN, 0, 0);
            inputs[n++] = pc_vk_input(VK_RETURN, 0, 1);
        } else {
            inputs[n].type = INPUT_KEYBOARD;
            inputs[n].ki.wScan = (WORD)c;
            inputs[n].ki.dwFlags = KEYEVENTF_UNICODE;
            n++;
            inputs[n].type = INPUT_KEYBOARD;
            inputs[n].ki.wScan = (WORD)c;
            inputs[n].ki.dwFlags = KEYEVENTF_UNICODE | KEYEVENTF_KEYUP;
            n++;
        }
    }
    free(ws);
    int32_t ok = (n == 0 || SendInput(n, inputs, sizeof(INPUT)) > 0) ? 1 : 0;
    free(inputs);
    return ok;
}

int32_t pc_platform_send_media(int32_t cmd_id) {
    uint16_t vk = 0;
    switch (cmd_id) {
        case 1: vk = VK_MEDIA_PLAY_PAUSE; break;
        case 2: vk = VK_MEDIA_NEXT_TRACK; break;
        case 3: vk = VK_MEDIA_PREV_TRACK; break;
        case 4: vk = VK_MEDIA_STOP; break;
        case 5: vk = VK_VOLUME_UP; break;
        case 6: vk = VK_VOLUME_DOWN; break;
        case 7: vk = VK_VOLUME_MUTE; break;
        default: return 0;
    }
    INPUT inputs[2] = { pc_vk_input(vk, 1, 0), pc_vk_input(vk, 1, 1) };
    return SendInput(2, inputs, sizeof(INPUT)) > 0 ? 1 : 0;
}

int32_t pc_platform_clipboard_set(const uint8_t *utf8, int32_t len) {
    if (!utf8 || len < 0) return 0;
    int wlen = MultiByteToWideChar(CP_UTF8, 0, (const char *)utf8, len, NULL, 0);
    if (wlen < 0) return 0;
    HGLOBAL hmem = GlobalAlloc(GMEM_MOVEABLE, (SIZE_T)(wlen + 1) * sizeof(WCHAR));
    if (!hmem) return 0;
    WCHAR *dst = (WCHAR *)GlobalLock(hmem);
    if (!dst) { GlobalFree(hmem); return 0; }
    if (wlen > 0) MultiByteToWideChar(CP_UTF8, 0, (const char *)utf8, len, dst, wlen);
    dst[wlen] = L'\0';
    GlobalUnlock(hmem);
    if (!OpenClipboard(NULL)) { GlobalFree(hmem); return 0; }
    EmptyClipboard();
    if (!SetClipboardData(CF_UNICODETEXT, hmem)) {
        CloseClipboard();
        GlobalFree(hmem);
        return 0;
    }
    CloseClipboard();
    return 1;
}

// =========================================================================
// System Tray (Shell_NotifyIconW + hidden message window + event queue)
// =========================================================================

#define PC_WM_TRAY (WM_APP + 21)
#define PC_TRAY_ID_SHOW 1001
#define PC_TRAY_ID_PAD  1002
#define PC_TRAY_ID_QUIT 1003

static SRWLOCK g_tray_mu = SRWLOCK_INIT;
static HANDLE g_tray_thread = NULL;
static HWND g_tray_hwnd = NULL;
static HICON g_tray_icon = NULL;
static int g_tray_icon_owned = 0;
static HWND g_main_hwnd = NULL;
static WNDPROC g_orig_main_wndproc = NULL;
static HICON g_main_icon_big = NULL;
static HICON g_main_icon_small = NULL;
static volatile LONG g_keep_in_tray = 0;
static NOTIFYICONDATAW g_tray_nid;
static int32_t g_tray_ring[32];
static int32_t g_tray_head = 0;
static int32_t g_tray_tail = 0;
static WCHAR g_tray_tip[128] = L"PoundControl";

static HICON pc_plat_create_app_icon(int size_px, int *out_owned) {
    HICON icon = CreateIconFromResourceEx(
        (PBYTE)pc_app_icon_png,
        (DWORD)pc_app_icon_png_len,
        TRUE,
        0x00030000u,
        size_px,
        size_px,
        LR_DEFAULTCOLOR
    );
    if (icon != NULL) {
        if (out_owned) *out_owned = 1;
        return icon;
    }
    if (out_owned) *out_owned = 0;
    return LoadIconW(NULL, MAKEINTRESOURCEW(32512));
}

static LRESULT CALLBACK pc_main_wndproc_hook(HWND hwnd, UINT umsg, WPARAM wp, LPARAM lp) {
    if (umsg == WM_CLOSE) {
        AcquireSRWLockShared(&g_tray_mu);
        HWND tray_hw = g_tray_hwnd;
        ReleaseSRWLockShared(&g_tray_mu);
        if (InterlockedCompareExchange(&g_keep_in_tray, 0, 0) != 0 && tray_hw != NULL) {
            ShowWindow(hwnd, SW_HIDE);
            return 0;
        }
    }
    WNDPROC orig = g_orig_main_wndproc;
    if (orig != NULL) {
        return CallWindowProcW(orig, hwnd, umsg, wp, lp);
    }
    return DefWindowProcW(hwnd, umsg, wp, lp);
}

typedef struct {
    const WCHAR *target_title;
    HWND matched;
    HWND fallback;
} PcFindMainWndCtx;

static BOOL CALLBACK pc_find_main_wnd_proc(HWND hwnd, LPARAM lp) {
    PcFindMainWndCtx *ctx = (PcFindMainWndCtx *)lp;
    if (GetWindow(hwnd, GW_OWNER) != NULL) return TRUE;
    WCHAR title[256];
    title[0] = L'\0';
    GetWindowTextW(hwnd, title, 256);
    if (ctx->target_title && ctx->target_title[0] != L'\0' && wcscmp(title, ctx->target_title) == 0) {
        ctx->matched = hwnd;
        return FALSE;
    }
    if (!ctx->fallback && IsWindowVisible(hwnd)) {
        ctx->fallback = hwnd;
    }
    return TRUE;
}

static void pc_tray_push_event(int32_t ev) {
    AcquireSRWLockExclusive(&g_tray_mu);
    int32_t next = (g_tray_head + 1) % 32;
    if (next != g_tray_tail) {
        g_tray_ring[g_tray_head] = ev;
        g_tray_head = next;
    }
    ReleaseSRWLockExclusive(&g_tray_mu);
}

static LRESULT CALLBACK pc_tray_wndproc(HWND hwnd, UINT umsg, WPARAM wp, LPARAM lp) {
    if (umsg == PC_WM_TRAY) {
        if (lp == WM_LBUTTONUP || lp == WM_LBUTTONDBLCLK) {
            pc_tray_push_event(1); // ShowWindow
        } else if (lp == WM_RBUTTONUP || lp == WM_CONTEXTMENU) {
            POINT pt;
            GetCursorPos(&pt);
            HMENU menu = CreatePopupMenu();
            if (menu) {
                AppendMenuW(menu, MF_STRING, PC_TRAY_ID_SHOW, L"Show PoundControl");
                AppendMenuW(menu, MF_STRING, PC_TRAY_ID_PAD, L"Open Pop-Out Pad");
                AppendMenuW(menu, MF_SEPARATOR, 0, NULL);
                AppendMenuW(menu, MF_STRING, PC_TRAY_ID_QUIT, L"Quit");
                SetForegroundWindow(hwnd);
                UINT cmd = (UINT)TrackPopupMenu(menu, TPM_RETURNCMD | TPM_NONOTIFY, pt.x, pt.y, 0, hwnd, NULL);
                DestroyMenu(menu);
                if (cmd == PC_TRAY_ID_SHOW) pc_tray_push_event(1);
                else if (cmd == PC_TRAY_ID_PAD) pc_tray_push_event(2);
                else if (cmd == PC_TRAY_ID_QUIT) pc_tray_push_event(3);
            }
        }
        return 0;
    }
    if (umsg == WM_CLOSE) {
        Shell_NotifyIconW(NIM_DELETE, &g_tray_nid);
        if (g_tray_icon_owned && g_tray_icon != NULL) {
            DestroyIcon(g_tray_icon);
        }
        g_tray_icon = NULL;
        g_tray_icon_owned = 0;
        DestroyWindow(hwnd);
        return 0;
    }
    if (umsg == WM_DESTROY) {
        PostQuitMessage(0);
        return 0;
    }
    return DefWindowProcW(hwnd, umsg, wp, lp);
}

static DWORD WINAPI pc_tray_thread_proc(LPVOID param) {
    (void)param;
    HINSTANCE hinst = GetModuleHandleW(NULL);
    WNDCLASSEXW wc;
    memset(&wc, 0, sizeof(wc));
    wc.cbSize = sizeof(wc);
    wc.lpfnWndProc = pc_tray_wndproc;
    wc.hInstance = hinst;
    wc.lpszClassName = L"PoundControlTrayMsg";
    RegisterClassExW(&wc);

    HWND hwnd = CreateWindowExW(0, wc.lpszClassName, L"PoundControl", 0, 0, 0, 0, 0, NULL, NULL, hinst, NULL);
    if (!hwnd) return 0;

    memset(&g_tray_nid, 0, sizeof(g_tray_nid));
    g_tray_nid.cbSize = sizeof(g_tray_nid);
    g_tray_nid.hWnd = hwnd;
    g_tray_nid.uID = 1;
    g_tray_nid.uFlags = NIF_MESSAGE | NIF_ICON | NIF_TIP;
    g_tray_nid.uCallbackMessage = PC_WM_TRAY;
    g_tray_icon = pc_plat_create_app_icon(32, &g_tray_icon_owned);
    g_tray_nid.hIcon = g_tray_icon;
    AcquireSRWLockShared(&g_tray_mu);
    wcsncpy(g_tray_nid.szTip, g_tray_tip, 127);
    ReleaseSRWLockShared(&g_tray_mu);
    Shell_NotifyIconW(NIM_ADD, &g_tray_nid);

    AcquireSRWLockExclusive(&g_tray_mu);
    g_tray_hwnd = hwnd;
    ReleaseSRWLockExclusive(&g_tray_mu);

    MSG m;
    while (GetMessageW(&m, NULL, 0, 0) > 0) {
        TranslateMessage(&m);
        DispatchMessageW(&m);
    }
    AcquireSRWLockExclusive(&g_tray_mu);
    g_tray_hwnd = NULL;
    ReleaseSRWLockExclusive(&g_tray_mu);
    return 0;
}

int32_t pc_tray_available(void) { return 1; }

int32_t pc_tray_start(const uint8_t *tooltip_utf8, int32_t tip_len) {
    AcquireSRWLockExclusive(&g_tray_mu);
    if (tooltip_utf8 && tip_len > 0) {
        WCHAR *wt = pc_plat_utf8_to_wide(tooltip_utf8, tip_len);
        if (wt) {
            wcsncpy(g_tray_tip, wt, 127);
            g_tray_tip[127] = L'\0';
            free(wt);
        }
    }
    if (g_tray_thread != NULL) {
        ReleaseSRWLockExclusive(&g_tray_mu);
        return 1;
    }
    g_tray_thread = CreateThread(NULL, 0, pc_tray_thread_proc, NULL, 0, NULL);
    int32_t ok = g_tray_thread != NULL ? 1 : 0;
    ReleaseSRWLockExclusive(&g_tray_mu);
    return ok;
}

int32_t pc_tray_set_tooltip(const uint8_t *tooltip_utf8, int32_t tip_len) {
    if (!tooltip_utf8 || tip_len <= 0) return 0;
    WCHAR *wt = pc_plat_utf8_to_wide(tooltip_utf8, tip_len);
    if (!wt) return 0;
    AcquireSRWLockExclusive(&g_tray_mu);
    wcsncpy(g_tray_tip, wt, 127);
    g_tray_tip[127] = L'\0';
    HWND hw = g_tray_hwnd;
    if (hw) {
        wcsncpy(g_tray_nid.szTip, g_tray_tip, 127);
        g_tray_nid.szTip[127] = L'\0';
        g_tray_nid.uFlags = NIF_TIP;
        Shell_NotifyIconW(NIM_MODIFY, &g_tray_nid);
    }
    ReleaseSRWLockExclusive(&g_tray_mu);
    free(wt);
    return 1;
}

int32_t pc_tray_stop(void) {
    AcquireSRWLockExclusive(&g_tray_mu);
    HWND hw = g_tray_hwnd;
    HANDLE th = g_tray_thread;
    g_tray_thread = NULL;
    g_tray_head = 0;
    g_tray_tail = 0;
    ReleaseSRWLockExclusive(&g_tray_mu);
    if (hw) PostMessageW(hw, WM_CLOSE, 0, 0);
    if (th) {
        WaitForSingleObject(th, 2000);
        CloseHandle(th);
    }
    return 1;
}

int32_t pc_tray_poll_event(void) {
    int32_t ev = 0;
    AcquireSRWLockExclusive(&g_tray_mu);
    if (g_tray_tail != g_tray_head) {
        ev = g_tray_ring[g_tray_tail];
        g_tray_tail = (g_tray_tail + 1) % 32;
    }
    ReleaseSRWLockExclusive(&g_tray_mu);
    return ev;
}

int32_t pc_platform_attach_window_tray(const uint8_t *title_utf8, int32_t title_len, int32_t keep_in_tray, int32_t start_minimized) {
    WCHAR *wtitle = (title_utf8 && title_len > 0) ? pc_plat_utf8_to_wide(title_utf8, title_len) : NULL;
    PcFindMainWndCtx ctx;
    memset(&ctx, 0, sizeof(ctx));
    ctx.target_title = wtitle;
    EnumThreadWindows(GetCurrentThreadId(), pc_find_main_wnd_proc, (LPARAM)&ctx);
    free(wtitle);

    HWND hw = ctx.matched ? ctx.matched : ctx.fallback;
    if (!hw) return 0;

    int owned_big = 0;
    int owned_small = 0;
    HICON icon_big = pc_plat_create_app_icon(32, &owned_big);
    HICON icon_small = pc_plat_create_app_icon(16, &owned_small);
    if (icon_big) {
        SendMessageW(hw, WM_SETICON, ICON_BIG, (LPARAM)icon_big);
    }
    if (icon_small) {
        SendMessageW(hw, WM_SETICON, ICON_SMALL, (LPARAM)icon_small);
    }

    AcquireSRWLockExclusive(&g_tray_mu);
    g_main_hwnd = hw;
    if (owned_big) {
        if (g_main_icon_big && g_main_icon_big != icon_big) DestroyIcon(g_main_icon_big);
        g_main_icon_big = icon_big;
    }
    if (owned_small) {
        if (g_main_icon_small && g_main_icon_small != icon_small) DestroyIcon(g_main_icon_small);
        g_main_icon_small = icon_small;
    }
    WNDPROC cur = (WNDPROC)GetWindowLongPtrW(hw, GWLP_WNDPROC);
    if (cur != pc_main_wndproc_hook) {
        g_orig_main_wndproc = (WNDPROC)SetWindowLongPtrW(hw, GWLP_WNDPROC, (LONG_PTR)pc_main_wndproc_hook);
    }
    ReleaseSRWLockExclusive(&g_tray_mu);

    InterlockedExchange(&g_keep_in_tray, keep_in_tray ? 1 : 0);
    if (start_minimized) {
        ShowWindow(hw, SW_HIDE);
    }
    return 1;
}

int32_t pc_platform_set_window_icon(const uint8_t *title_utf8, int32_t title_len) {
    WCHAR *wtitle = (title_utf8 && title_len > 0) ? pc_plat_utf8_to_wide(title_utf8, title_len) : NULL;
    PcFindMainWndCtx ctx;
    memset(&ctx, 0, sizeof(ctx));
    ctx.target_title = wtitle;
    EnumThreadWindows(GetCurrentThreadId(), pc_find_main_wnd_proc, (LPARAM)&ctx);
    free(wtitle);

    HWND hw = ctx.matched;
    if (!hw) return 0;

    int owned_big = 0;
    int owned_small = 0;
    HICON icon_big = pc_plat_create_app_icon(32, &owned_big);
    HICON icon_small = pc_plat_create_app_icon(16, &owned_small);
    if (icon_big) {
        SendMessageW(hw, WM_SETICON, ICON_BIG, (LPARAM)icon_big);
    }
    if (icon_small) {
        SendMessageW(hw, WM_SETICON, ICON_SMALL, (LPARAM)icon_small);
    }
    return 1;
}

int32_t pc_platform_draw_text_rgba(
    uint8_t *rgba,
    int32_t w,
    int32_t h,
    const uint8_t *text_utf8,
    int32_t text_len,
    float x,
    float y,
    float font_px,
    int32_t bold,
    uint8_t r,
    uint8_t g,
    uint8_t b,
    uint8_t a,
    int32_t anchor
) {
    if (!rgba || w <= 0 || h <= 0 || !text_utf8 || text_len <= 0 || font_px <= 0.0f || a == 0) {
        return 0;
    }
    WCHAR *wtxt = pc_plat_utf8_to_wide(text_utf8, text_len);
    if (!wtxt || wtxt[0] == L'\0') {
        free(wtxt);
        return 0;
    }
    int wlen = (int)wcslen(wtxt);

    const int ss = 2;
    float eff_px = font_px;
    if (eff_px < 6.0f) eff_px = 6.0f;
    if (eff_px > 128.0f) eff_px = 128.0f;
    int lf_h = (int)floorf(eff_px * (float)ss + 0.5f);
    if (lf_h < 6) lf_h = 6;

    HDC hdc = CreateCompatibleDC(NULL);
    if (!hdc) {
        free(wtxt);
        return 0;
    }
    HFONT hf = CreateFontW(
        -lf_h,
        0,
        0,
        0,
        bold ? FW_BOLD : FW_NORMAL,
        FALSE,
        FALSE,
        FALSE,
        DEFAULT_CHARSET,
        OUT_DEFAULT_PRECIS,
        CLIP_DEFAULT_PRECIS,
        ANTIALIASED_QUALITY,
        DEFAULT_PITCH | FF_DONTCARE,
        L"Segoe UI"
    );
    if (!hf) {
        DeleteDC(hdc);
        free(wtxt);
        return 0;
    }
    HGDIOBJ old_font = SelectObject(hdc, hf);

    SIZE sz;
    memset(&sz, 0, sizeof(sz));
    GetTextExtentPoint32W(hdc, wtxt, wlen, &sz);
    TEXTMETRICW tm;
    memset(&tm, 0, sizeof(tm));
    GetTextMetricsW(hdc, &tm);

    int bmp_w = (int)sz.cx + 8;
    int bmp_h = (int)tm.tmHeight + 8;
    if (bmp_w <= 0 || bmp_h <= 0 || bmp_w > 4096 || bmp_h > 4096) {
        SelectObject(hdc, old_font);
        DeleteObject(hf);
        DeleteDC(hdc);
        free(wtxt);
        return 0;
    }

    BITMAPINFO bmi;
    memset(&bmi, 0, sizeof(bmi));
    bmi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
    bmi.bmiHeader.biWidth = bmp_w;
    bmi.bmiHeader.biHeight = -bmp_h; // top-down
    bmi.bmiHeader.biPlanes = 1;
    bmi.bmiHeader.biBitCount = 32;
    bmi.bmiHeader.biCompression = BI_RGB;

    void *bits = NULL;
    HBITMAP hbmp = CreateDIBSection(hdc, &bmi, DIB_RGB_COLORS, &bits, NULL, 0);
    if (!hbmp || !bits) {
        if (hbmp) DeleteObject(hbmp);
        SelectObject(hdc, old_font);
        DeleteObject(hf);
        DeleteDC(hdc);
        free(wtxt);
        return 0;
    }
    memset(bits, 0, (size_t)bmp_w * (size_t)bmp_h * 4u);

    HGDIOBJ old_bmp = SelectObject(hdc, hbmp);
    SetBkMode(hdc, TRANSPARENT);
    SetTextColor(hdc, RGB(255, 255, 255));
    TextOutW(hdc, 4, 4, wtxt, wlen);
    GdiFlush();

    float adv = (float)sz.cx / (float)ss;
    float draw_x = x;
    if (anchor == 1) draw_x = x - adv * 0.5f;
    else if (anchor == 2) draw_x = x - adv;

    float baseline_in_bmp = (float)(4 + tm.tmAscent) / (float)ss;
    int dst_x0 = (int)floorf(draw_x - 2.0f + 0.5f);
    int dst_y0 = (int)floorf(y - baseline_in_bmp + 0.5f);

    int out_w = (bmp_w + ss - 1) / ss;
    int out_h = (bmp_h + ss - 1) / ss;
    const uint8_t *src_bgra = (const uint8_t *)bits;
    float base_a = (float)a / 255.0f;

    for (int oy = 0; oy < out_h; oy++) {
        int dy = dst_y0 + oy;
        if (dy < 0 || dy >= h) continue;
        for (int ox = 0; ox < out_w; ox++) {
            int dx = dst_x0 + ox;
            if (dx < 0 || dx >= w) continue;

            uint32_t sum = 0;
            uint32_t count = 0;
            for (int sy = 0; sy < ss; sy++) {
                int py = oy * ss + sy;
                if (py >= bmp_h) continue;
                for (int sx = 0; sx < ss; sx++) {
                    int px = ox * ss + sx;
                    if (px >= bmp_w) continue;
                    const uint8_t *sp = src_bgra + ((size_t)py * (size_t)bmp_w + (size_t)px) * 4u;
                    uint32_t lum = ((uint32_t)sp[0] + (uint32_t)sp[1] + (uint32_t)sp[2]) / 3u;
                    sum += lum;
                    count++;
                }
            }
            if (count == 0 || sum == 0) continue;

            float cov = ((float)sum / (float)count) / 255.0f;
            float sa = base_a * cov;
            if (sa <= 0.0f) continue;

            uint8_t *dp = rgba + ((size_t)dy * (size_t)w + (size_t)dx) * 4u;
            float da = (float)dp[3] / 255.0f;
            float out_a = sa + da * (1.0f - sa);
            if (out_a <= 0.0f) continue;

            float inv_out = 1.0f / out_a;
            float or_f = ((float)r * sa + (float)dp[0] * da * (1.0f - sa)) * inv_out;
            float og_f = ((float)g * sa + (float)dp[1] * da * (1.0f - sa)) * inv_out;
            float ob_f = ((float)b * sa + (float)dp[2] * da * (1.0f - sa)) * inv_out;
            if (or_f > 255.0f) or_f = 255.0f;
            if (og_f > 255.0f) og_f = 255.0f;
            if (ob_f > 255.0f) ob_f = 255.0f;
            float oa_f = out_a * 255.0f;
            if (oa_f > 255.0f) oa_f = 255.0f;
            dp[0] = (uint8_t)floorf(or_f + 0.5f);
            dp[1] = (uint8_t)floorf(og_f + 0.5f);
            dp[2] = (uint8_t)floorf(ob_f + 0.5f);
            dp[3] = (uint8_t)floorf(oa_f + 0.5f);
        }
    }

    SelectObject(hdc, old_bmp);
    DeleteObject(hbmp);
    SelectObject(hdc, old_font);
    DeleteObject(hf);
    DeleteDC(hdc);
    free(wtxt);
    return 1;
}

int32_t pc_platform_set_keep_in_tray(int32_t keep_in_tray) {
    InterlockedExchange(&g_keep_in_tray, keep_in_tray ? 1 : 0);
    return 1;
}

int32_t pc_platform_show_window(void) {
    AcquireSRWLockShared(&g_tray_mu);
    HWND hw = g_main_hwnd;
    ReleaseSRWLockShared(&g_tray_mu);
    if (!hw) return 0;
    if (IsIconic(hw)) {
        ShowWindow(hw, SW_RESTORE);
    } else {
        ShowWindow(hw, SW_SHOW);
    }
    SetForegroundWindow(hw);
    return 1;
}

int32_t pc_platform_hide_window(void) {
    AcquireSRWLockShared(&g_tray_mu);
    HWND hw = g_main_hwnd;
    ReleaseSRWLockShared(&g_tray_mu);
    if (!hw) return 0;
    ShowWindow(hw, SW_HIDE);
    return 1;
}

// =========================================================================
// Native File / Folder Picker Dialogs
// =========================================================================

int32_t pc_dialog_open_file(const uint8_t *title_utf8, int32_t title_len, uint8_t *out_utf8, int32_t out_cap) {
    if (!out_utf8 || out_cap <= 0) return -1;
    WCHAR wfile[4096];
    wfile[0] = L'\0';
    WCHAR *wtitle = (title_utf8 && title_len > 0) ? pc_plat_utf8_to_wide(title_utf8, title_len) : NULL;
    OPENFILENAMEW ofn;
    memset(&ofn, 0, sizeof(ofn));
    ofn.lStructSize = sizeof(ofn);
    ofn.lpstrTitle = wtitle;
    ofn.lpstrFilter = L"All Files\0*.*\0\0";
    ofn.lpstrFile = wfile;
    ofn.nMaxFile = 4096;
    ofn.Flags = OFN_FILEMUSTEXIST | OFN_PATHMUSTEXIST | OFN_NOCHANGEDIR;
    BOOL ok = GetOpenFileNameW(&ofn);
    free(wtitle);
    if (!ok) return 0; // canceled
    return pc_plat_wide_to_utf8(wfile, out_utf8, out_cap);
}

int32_t pc_dialog_save_file(const uint8_t *title_utf8, int32_t title_len, const uint8_t *default_name_utf8, int32_t name_len, uint8_t *out_utf8, int32_t out_cap) {
    if (!out_utf8 || out_cap <= 0) return -1;
    WCHAR wfile[4096];
    wfile[0] = L'\0';
    if (default_name_utf8 && name_len > 0) {
        WCHAR *wn = pc_plat_utf8_to_wide(default_name_utf8, name_len);
        if (wn) {
            wcsncpy(wfile, wn, 4095);
            wfile[4095] = L'\0';
            free(wn);
        }
    }
    WCHAR *wtitle = (title_utf8 && title_len > 0) ? pc_plat_utf8_to_wide(title_utf8, title_len) : NULL;
    OPENFILENAMEW ofn;
    memset(&ofn, 0, sizeof(ofn));
    ofn.lStructSize = sizeof(ofn);
    ofn.lpstrTitle = wtitle;
    ofn.lpstrFilter = L"All Files\0*.*\0\0";
    ofn.lpstrFile = wfile;
    ofn.nMaxFile = 4096;
    ofn.Flags = OFN_OVERWRITEPROMPT | OFN_PATHMUSTEXIST | OFN_NOCHANGEDIR;
    BOOL ok = GetSaveFileNameW(&ofn);
    free(wtitle);
    if (!ok) return 0;
    return pc_plat_wide_to_utf8(wfile, out_utf8, out_cap);
}

static const GUID PC_CLSID_FileOpenDialog = { 0xDC1C5A9C, 0xE88A, 0x4DDE, { 0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7 } };
static const GUID PC_IID_IFileOpenDialog  = { 0xD57C7288, 0xD4AD, 0x4768, { 0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60 } };

typedef struct { void **vtbl; } PcDlgCom;

int32_t pc_dialog_open_folder(const uint8_t *title_utf8, int32_t title_len, uint8_t *out_utf8, int32_t out_cap) {
    if (!out_utf8 || out_cap <= 0) return -1;
    HRESULT co_hr = CoInitializeEx(NULL, COINIT_APARTMENTTHREADED);
    int did_co = (co_hr == S_OK || co_hr == S_FALSE);
    PcDlgCom *dlg = NULL;
    HRESULT hr = CoCreateInstance(&PC_CLSID_FileOpenDialog, NULL, CLSCTX_INPROC_SERVER, &PC_IID_IFileOpenDialog, (void **)&dlg);
    if (FAILED(hr) || !dlg) {
        if (did_co) CoUninitialize();
        return -2;
    }
    DWORD opts = 0;
    (void)((HRESULT (STDMETHODCALLTYPE *)(void *, DWORD *))dlg->vtbl[10])(dlg, &opts); // GetOptions
    (void)((HRESULT (STDMETHODCALLTYPE *)(void *, DWORD))dlg->vtbl[9])(dlg, opts | 0x20 /* FOS_PICKFOLDERS */ | 0x40 /* FOS_FORCEFILESYSTEM */);
    if (title_utf8 && title_len > 0) {
        WCHAR *wt = pc_plat_utf8_to_wide(title_utf8, title_len);
        if (wt) {
            (void)((HRESULT (STDMETHODCALLTYPE *)(void *, LPCWSTR))dlg->vtbl[17])(dlg, wt); // SetTitle
            free(wt);
        }
    }
    hr = ((HRESULT (STDMETHODCALLTYPE *)(void *, HWND))dlg->vtbl[3])(dlg, NULL); // Show
    int32_t result = 0;
    if (SUCCEEDED(hr)) {
        PcDlgCom *item = NULL;
        if (SUCCEEDED(((HRESULT (STDMETHODCALLTYPE *)(void *, PcDlgCom **))dlg->vtbl[20])(dlg, &item)) && item) { // GetResult
            LPWSTR wpath = NULL;
            if (SUCCEEDED(((HRESULT (STDMETHODCALLTYPE *)(void *, DWORD, LPWSTR *))item->vtbl[5])(item, 0x80058000u /* SIGDN_FILESYSPATH */, &wpath)) && wpath) {
                result = pc_plat_wide_to_utf8(wpath, out_utf8, out_cap);
                CoTaskMemFree(wpath);
            }
            ((ULONG (STDMETHODCALLTYPE *)(void *))item->vtbl[2])(item);
        }
    }
    ((ULONG (STDMETHODCALLTYPE *)(void *))dlg->vtbl[2])(dlg);
    if (did_co) CoUninitialize();
    return result;
}

// =========================================================================
// LAN IPv4 Interface Enumeration & GUI stderr redirection
// =========================================================================

static int pc_plat_is_skip_ipv4(const char *ip) {
    return strncmp(ip, "127.", 4) == 0 || strncmp(ip, "169.254.", 8) == 0;
}

static void pc_plat_sanitize_iface_name(uint8_t *buf, int32_t len) {
    for (int32_t i = 0; i < len; i++) {
        if (buf[i] == '\t' || buf[i] == '\r' || buf[i] == '\n') {
            buf[i] = ' ';
        }
    }
}

static void pc_plat_detect_outbound_ipv4(char out_ip[INET_ADDRSTRLEN]) {
    out_ip[0] = '\0';
    WSADATA wsa;
    if (WSAStartup(MAKEWORD(2, 2), &wsa) != 0) return;
    SOCKET s = socket(AF_INET, SOCK_DGRAM, 0);
    if (s != INVALID_SOCKET) {
        struct sockaddr_in dst;
        memset(&dst, 0, sizeof(dst));
        dst.sin_family = AF_INET;
        dst.sin_port = htons(80);
        if (inet_pton(AF_INET, "1.1.1.1", &dst.sin_addr) == 1) {
            if (connect(s, (struct sockaddr *)&dst, (int)sizeof(dst)) != SOCKET_ERROR) {
                struct sockaddr_in local;
                int local_len = (int)sizeof(local);
                if (getsockname(s, (struct sockaddr *)&local, &local_len) == 0 &&
                    local.sin_family == AF_INET) {
                    char tmp[INET_ADDRSTRLEN];
                    if (inet_ntop(AF_INET, &local.sin_addr, tmp, sizeof(tmp)) &&
                        strncmp(tmp, "127.", 4) != 0) {
                        strncpy(out_ip, tmp, INET_ADDRSTRLEN - 1);
                        out_ip[INET_ADDRSTRLEN - 1] = '\0';
                    }
                }
            }
        }
        closesocket(s);
    }
    WSACleanup();
}

int32_t pc_platform_list_lan_ipv4(uint8_t *out, int32_t cap) {
    if (!out || cap <= 0) return 0;
    char outbound_ip[INET_ADDRSTRLEN];
    pc_plat_detect_outbound_ipv4(outbound_ip);
    ULONG buf_len = 16384;
    PIP_ADAPTER_ADDRESSES addrs = NULL;
    ULONG rc = ERROR_BUFFER_OVERFLOW;
    for (int attempt = 0; attempt < 3; attempt++) {
        free(addrs);
        addrs = (PIP_ADAPTER_ADDRESSES)malloc((size_t)buf_len);
        if (!addrs) return 0;
        rc = GetAdaptersAddresses(
            AF_INET,
            GAA_FLAG_SKIP_ANYCAST | GAA_FLAG_SKIP_MULTICAST | GAA_FLAG_SKIP_DNS_SERVER,
            NULL,
            addrs,
            &buf_len
        );
        if (rc != ERROR_BUFFER_OVERFLOW) break;
    }
    if (rc != NO_ERROR) {
        free(addrs);
        return 0;
    }

    int32_t written = 0;
    for (PIP_ADAPTER_ADDRESSES ad = addrs; ad != NULL; ad = ad->Next) {
        if (ad->OperStatus != IfOperStatusUp) continue;
        if (ad->IfType == IF_TYPE_SOFTWARE_LOOPBACK) continue;

        uint8_t name_utf8[256];
        int32_t name_len = 0;
        if (ad->FriendlyName) {
            name_len = pc_plat_wide_to_utf8(ad->FriendlyName, name_utf8, (int32_t)sizeof(name_utf8) - 1);
            pc_plat_sanitize_iface_name(name_utf8, name_len);
        }
        if (name_len <= 0) {
            memcpy(name_utf8, "LAN", 3);
            name_len = 3;
        }

        for (PIP_ADAPTER_UNICAST_ADDRESS ua = ad->FirstUnicastAddress; ua != NULL; ua = ua->Next) {
            if (!ua->Address.lpSockaddr || ua->Address.lpSockaddr->sa_family != AF_INET) continue;
            struct sockaddr_in *sin = (struct sockaddr_in *)ua->Address.lpSockaddr;
            char ip_buf[INET_ADDRSTRLEN];
            if (!inet_ntop(AF_INET, &sin->sin_addr, ip_buf, sizeof(ip_buf))) continue;
            if (pc_plat_is_skip_ipv4(ip_buf)) continue;
            int is_primary = (outbound_ip[0] != '\0' && strcmp(ip_buf, outbound_ip) == 0);
            int32_t ip_len = (int32_t)strlen(ip_buf);
            int32_t need = name_len + 1 + ip_len + 3;
            if (written + need > cap) continue;
            memcpy(out + written, name_utf8, (size_t)name_len);
            written += name_len;
            out[written++] = '\t';
            memcpy(out + written, ip_buf, (size_t)ip_len);
            written += ip_len;
            out[written++] = '\t';
            out[written++] = is_primary ? '1' : '0';
            out[written++] = '\n';
        }
    }
    free(addrs);
    return written;
}

int32_t pc_platform_redirect_gui_stderr(const uint8_t *path_utf8, int32_t len) {
    if (GetConsoleWindow() != NULL) return 0;
    if (!path_utf8 || len <= 0) return 0;
    WCHAR *wpath = pc_plat_utf8_to_wide(path_utf8, len);
    if (!wpath) return 0;
    FILE *fp = _wfreopen(wpath, L"a", stderr);
    free(wpath);
    if (!fp) return 0;
    setvbuf(stderr, NULL, _IONBF, 0);
    return 1;
}

#else
// =========================================================================
// Linux / POSIX implementations & stubs
// =========================================================================

#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <ifaddrs.h>
#include <net/if.h>
#include <netinet/in.h>
#include <sys/file.h>
#include <sys/socket.h>
#include <unistd.h>

int32_t pc_hotkey_available(void) { return 0; }
int32_t pc_hotkey_clear(void) { return 1; }
int32_t pc_hotkey_add(int32_t id, uint32_t mod, uint32_t vk) { (void)id; (void)mod; (void)vk; return 0; }
int32_t pc_hotkey_start(void) { return 0; }
int32_t pc_hotkey_stop(void) { return 1; }
int32_t pc_hotkey_poll(void) { return -1; }
int32_t pc_hotkey_registered_count(void) { return 0; }

int32_t pc_screenlock_available(void) { return 0; }
int32_t pc_screenlock_is_locked(void) { return -1; } // unsupported -> fail open
int32_t pc_screenlock_start_monitor(void) { return 0; }
int32_t pc_screenlock_stop_monitor(void) { return 1; }
int32_t pc_screenlock_poll_event(void) { return 0; }

static int g_lock_fd = -1;

int32_t pc_singleinstance_try_lock(const char *path) {
    if (g_lock_fd >= 0) return 1;
    if (!path || !path[0]) return 0;
    int fd = open(path, O_CREAT | O_RDWR, 0600);
    if (fd < 0) return 0;
    if (flock(fd, LOCK_EX | LOCK_NB) != 0) {
        close(fd);
        return 0;
    }
    g_lock_fd = fd;
    return 1;
}

int32_t pc_singleinstance_unlock(void) {
    if (g_lock_fd >= 0) {
        flock(g_lock_fd, LOCK_UN);
        close(g_lock_fd);
        g_lock_fd = -1;
    }
    return 1;
}

int32_t pc_singleinstance_allow_foreground(int32_t pid) { (void)pid; return 1; }

int32_t pc_platform_open_url(const uint8_t *utf8, int32_t len) { (void)utf8; (void)len; return -2; }
int32_t pc_platform_spawn(const uint8_t *cmdline_utf8, int32_t cmd_len, const uint8_t *cwd_utf8, int32_t cwd_len, int32_t hide_window) {
    (void)cmdline_utf8; (void)cmd_len; (void)cwd_utf8; (void)cwd_len; (void)hide_window; return -2;
}
int32_t pc_platform_send_hotkey(int32_t ctrl, int32_t shift, int32_t alt, int32_t win, uint32_t vk, int32_t ext) {
    (void)ctrl; (void)shift; (void)alt; (void)win; (void)vk; (void)ext; return -2;
}
int32_t pc_platform_type_text(const uint8_t *utf8, int32_t len) { (void)utf8; (void)len; return -2; }
int32_t pc_platform_send_media(int32_t cmd_id) { (void)cmd_id; return -2; }
int32_t pc_platform_clipboard_set(const uint8_t *utf8, int32_t len) { (void)utf8; (void)len; return -2; }

int32_t pc_tray_available(void) { return 0; }
int32_t pc_tray_start(const uint8_t *tooltip_utf8, int32_t tip_len) { (void)tooltip_utf8; (void)tip_len; return 0; }
int32_t pc_tray_stop(void) { return 1; }
int32_t pc_tray_set_tooltip(const uint8_t *tooltip_utf8, int32_t tip_len) { (void)tooltip_utf8; (void)tip_len; return 0; }
int32_t pc_tray_poll_event(void) { return 0; }
int32_t pc_platform_attach_window_tray(const uint8_t *title_utf8, int32_t title_len, int32_t keep_in_tray, int32_t start_minimized) {
    (void)title_utf8; (void)title_len; (void)keep_in_tray; (void)start_minimized; return 0;
}
int32_t pc_platform_set_window_icon(const uint8_t *title_utf8, int32_t title_len) {
    (void)title_utf8; (void)title_len; return 0;
}
int32_t pc_platform_draw_text_rgba(
    uint8_t *rgba,
    int32_t w,
    int32_t h,
    const uint8_t *text_utf8,
    int32_t text_len,
    float x,
    float y,
    float font_px,
    int32_t bold,
    uint8_t r,
    uint8_t g,
    uint8_t b,
    uint8_t a,
    int32_t anchor
) {
    (void)rgba; (void)w; (void)h; (void)text_utf8; (void)text_len;
    (void)x; (void)y; (void)font_px; (void)bold;
    (void)r; (void)g; (void)b; (void)a; (void)anchor;
    return 0;
}
int32_t pc_platform_set_keep_in_tray(int32_t keep_in_tray) { (void)keep_in_tray; return 0; }
int32_t pc_platform_show_window(void) { return 0; }
int32_t pc_platform_hide_window(void) { return 0; }

// Return -2 so Blood layer delegates cleanly to zenity / kdialog via argv-safe Process.run.
int32_t pc_dialog_open_file(const uint8_t *title_utf8, int32_t title_len, uint8_t *out_utf8, int32_t out_cap) {
    (void)title_utf8; (void)title_len; (void)out_utf8; (void)out_cap; return -2;
}
int32_t pc_dialog_save_file(const uint8_t *title_utf8, int32_t title_len, const uint8_t *default_name_utf8, int32_t name_len, uint8_t *out_utf8, int32_t out_cap) {
    (void)title_utf8; (void)title_len; (void)default_name_utf8; (void)name_len; (void)out_utf8; (void)out_cap; return -2;
}
int32_t pc_dialog_open_folder(const uint8_t *title_utf8, int32_t title_len, uint8_t *out_utf8, int32_t out_cap) {
    (void)title_utf8; (void)title_len; (void)out_utf8; (void)out_cap; return -2;
}

static void pc_plat_detect_outbound_ipv4(char out_ip[INET_ADDRSTRLEN]) {
    out_ip[0] = '\0';
    int s = socket(AF_INET, SOCK_DGRAM, 0);
    if (s < 0) return;
    struct sockaddr_in dst;
    memset(&dst, 0, sizeof(dst));
    dst.sin_family = AF_INET;
    dst.sin_port = htons(80);
    if (inet_pton(AF_INET, "1.1.1.1", &dst.sin_addr) == 1) {
        if (connect(s, (struct sockaddr *)&dst, (socklen_t)sizeof(dst)) == 0) {
            struct sockaddr_in local;
            socklen_t local_len = (socklen_t)sizeof(local);
            if (getsockname(s, (struct sockaddr *)&local, &local_len) == 0 &&
                local.sin_family == AF_INET) {
                char tmp[INET_ADDRSTRLEN];
                if (inet_ntop(AF_INET, &local.sin_addr, tmp, sizeof(tmp)) &&
                    strncmp(tmp, "127.", 4) != 0) {
                    strncpy(out_ip, tmp, INET_ADDRSTRLEN - 1);
                    out_ip[INET_ADDRSTRLEN - 1] = '\0';
                }
            }
        }
    }
    close(s);
}

int32_t pc_platform_list_lan_ipv4(uint8_t *out, int32_t cap) {
    if (!out || cap <= 0) return 0;
    char outbound_ip[INET_ADDRSTRLEN];
    pc_plat_detect_outbound_ipv4(outbound_ip);
    struct ifaddrs *ifap = NULL;
    if (getifaddrs(&ifap) != 0 || !ifap) return 0;

    int32_t written = 0;
    for (struct ifaddrs *ifa = ifap; ifa != NULL; ifa = ifa->ifa_next) {
        if (!ifa->ifa_addr || ifa->ifa_addr->sa_family != AF_INET) continue;
        if (!(ifa->ifa_flags & IFF_UP) || (ifa->ifa_flags & IFF_LOOPBACK)) continue;
        struct sockaddr_in *sin = (struct sockaddr_in *)ifa->ifa_addr;
        char ip_buf[INET_ADDRSTRLEN];
        if (!inet_ntop(AF_INET, &sin->sin_addr, ip_buf, sizeof(ip_buf))) continue;
        if (strncmp(ip_buf, "127.", 4) == 0 || strncmp(ip_buf, "169.254.", 8) == 0) continue;

        int is_primary = (outbound_ip[0] != '\0' && strcmp(ip_buf, outbound_ip) == 0);
        const char *name = (ifa->ifa_name && ifa->ifa_name[0]) ? ifa->ifa_name : "LAN";
        int32_t name_len = (int32_t)strlen(name);
        int32_t ip_len = (int32_t)strlen(ip_buf);
        int32_t need = name_len + 1 + ip_len + 3;
        if (written + need > cap) continue;
        for (int32_t i = 0; i < name_len; i++) {
            uint8_t ch = (uint8_t)name[i];
            out[written++] = (ch == '\t' || ch == '\r' || ch == '\n') ? ' ' : ch;
        }
        out[written++] = '\t';
        memcpy(out + written, ip_buf, (size_t)ip_len);
        written += ip_len;
        out[written++] = '\t';
        out[written++] = is_primary ? '1' : '0';
        out[written++] = '\n';
    }
    freeifaddrs(ifap);
    return written;
}

int32_t pc_platform_redirect_gui_stderr(const uint8_t *path_utf8, int32_t len) {
    (void)path_utf8; (void)len; return 0;
}

#endif
