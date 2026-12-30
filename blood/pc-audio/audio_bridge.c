// PoundControl native audio C bridge.
//
// Windows:
//   - winmm 48 kHz stereo float32 playback (with PCM16 + WAVE_MAPPER fallback)
//   - Windows Media Foundation IMFSourceReader local-file decoder
//     (MP4/M4A/AAC, MP3, WAV, FLAC -> 48 kHz stereo float32)
//   - Dynamic LoadLibraryA("opus.dll") Opus decoder
// Linux:
//   - Dynamic dlopen("libpulse-simple.so.0") 48 kHz stereo float32 playback
//   - Dynamic dlopen("libopus.so.0") Opus decoder
//   - Clean stubs returning 0/-1 for Windows-only APIs

#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static int32_t pc_copy_cstr(const char *src, uint8_t *dst, int32_t cap) {
    if (!src || !dst || cap <= 0) return 0;
    size_t len = strlen(src);
    if (len > (size_t)cap) len = (size_t)cap;
    if (len > 0) memcpy(dst, src, len);
    return (int32_t)len;
}

#ifdef _WIN32
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <ctype.h>
#include <windows.h>
#include <mmsystem.h>
#include <objbase.h>

#ifndef WAVE_FORMAT_IEEE_FLOAT
#define WAVE_FORMAT_IEEE_FLOAT 3
#endif

// =========================================================================
// Windows winmm 48 kHz stereo float32 output
// =========================================================================

#define PC_RING_SLOTS 6

static SRWLOCK g_out_mu = SRWLOCK_INIT;
static HWAVEOUT g_hwo = NULL;
static WAVEHDR g_out_hdrs[PC_RING_SLOTS];
static uint8_t *g_out_bufs[PC_RING_SLOTS];
static size_t g_out_caps[PC_RING_SLOTS];
static int g_out_next = 0;
static int g_out_is_pcm16 = 0;
static char g_out_last_err[256] = "";
static char g_out_active_info[256] = "";
static volatile LONG g_out_abort = 0;

static int pc_str_eq_ci(const char *a, const char *b) {
    if (!a || !b) return 0;
    while (*a && *b) {
        if (tolower((unsigned char)*a) != tolower((unsigned char)*b)) return 0;
        a++;
        b++;
    }
    return (*a == '\0' && *b == '\0') ? 1 : 0;
}

static int pc_str_contains_ci(const char *hay, const char *needle) {
    if (!hay || !needle || !needle[0]) return 1;
    size_t nlen = strlen(needle);
    for (const char *p = hay; *p; p++) {
        size_t i = 0;
        while (i < nlen && p[i] && tolower((unsigned char)p[i]) == tolower((unsigned char)needle[i])) {
            i++;
        }
        if (i == nlen) return 1;
    }
    return 0;
}

int32_t pc_winaudio_available(void) {
    return 1;
}

int32_t pc_winaudio_device_count(void) {
    return (int32_t)waveOutGetNumDevs();
}

int32_t pc_winaudio_device_name(int32_t idx, uint8_t *dst, int32_t cap) {
    if (!dst || cap <= 0 || idx < 0) return 0;
    WAVEOUTCAPSA caps;
    memset(&caps, 0, sizeof(caps));
    if (waveOutGetDevCapsA((UINT_PTR)idx, &caps, sizeof(caps)) != MMSYSERR_NOERROR) {
        return 0;
    }
    return pc_copy_cstr(caps.szPname, dst, cap);
}

static void pc_close_out_locked(void) {
    if (!g_hwo) return;
    waveOutReset(g_hwo);
    for (int i = 0; i < PC_RING_SLOTS; i++) {
        if (g_out_hdrs[i].dwFlags & WHDR_PREPARED) {
            waveOutUnprepareHeader(g_hwo, &g_out_hdrs[i], sizeof(WAVEHDR));
        }
        if (g_out_bufs[i]) {
            free(g_out_bufs[i]);
            g_out_bufs[i] = NULL;
        }
        g_out_caps[i] = 0;
        memset(&g_out_hdrs[i], 0, sizeof(WAVEHDR));
    }
    waveOutClose(g_hwo);
    g_hwo = NULL;
    g_out_next = 0;
}

static MMRESULT pc_open_waveout_handle(HWAVEOUT *out_hwo, UINT id, int32_t sample_rate, int pcm16) {
    WAVEFORMATEX wfx;
    memset(&wfx, 0, sizeof(wfx));
    wfx.wFormatTag = pcm16 ? WAVE_FORMAT_PCM : WAVE_FORMAT_IEEE_FLOAT;
    wfx.nChannels = 2;
    wfx.nSamplesPerSec = (DWORD)sample_rate;
    wfx.wBitsPerSample = pcm16 ? 16 : 32;
    wfx.nBlockAlign = (WORD)(wfx.nChannels * (wfx.wBitsPerSample / 8));
    wfx.nAvgBytesPerSec = wfx.nSamplesPerSec * wfx.nBlockAlign;
    return waveOutOpen(out_hwo, id, &wfx, 0, 0, CALLBACK_NULL);
}

static void pc_match_waveout_device(const char *req_name, UINT *out_dev_id, char *matched_name, size_t matched_cap) {
    *out_dev_id = WAVE_MAPPER;
    snprintf(matched_name, matched_cap, "%s", "WAVE_MAPPER");
    if (!req_name || !req_name[0] ||
        pc_str_eq_ci(req_name, "System Default") ||
        pc_str_eq_ci(req_name, "Default Audio Device")) {
        return;
    }
    UINT n = waveOutGetNumDevs();
    for (UINT i = 0; i < n; i++) {
        WAVEOUTCAPSA caps;
        memset(&caps, 0, sizeof(caps));
        if (waveOutGetDevCapsA(i, &caps, sizeof(caps)) == MMSYSERR_NOERROR) {
            if (pc_str_eq_ci(caps.szPname, req_name)) {
                *out_dev_id = i;
                snprintf(matched_name, matched_cap, "%s", caps.szPname);
                return;
            }
        }
    }
    for (UINT i = 0; i < n; i++) {
        WAVEOUTCAPSA caps;
        memset(&caps, 0, sizeof(caps));
        if (waveOutGetDevCapsA(i, &caps, sizeof(caps)) == MMSYSERR_NOERROR) {
            size_t plen = strlen(caps.szPname);
            if (pc_str_contains_ci(caps.szPname, req_name) ||
                (plen >= 8 && pc_str_contains_ci(req_name, caps.szPname))) {
                *out_dev_id = i;
                snprintf(matched_name, matched_cap, "%s", caps.szPname);
                return;
            }
        }
    }
}

int32_t pc_winaudio_last_error(uint8_t *dst, int32_t cap) {
    AcquireSRWLockExclusive(&g_out_mu);
    int32_t n = pc_copy_cstr(g_out_last_err, dst, cap);
    ReleaseSRWLockExclusive(&g_out_mu);
    return n;
}

int32_t pc_winaudio_active_info(uint8_t *dst, int32_t cap) {
    AcquireSRWLockExclusive(&g_out_mu);
    int32_t n = pc_copy_cstr(g_out_active_info, dst, cap);
    ReleaseSRWLockExclusive(&g_out_mu);
    return n;
}

int32_t pc_winaudio_open(const char *dev_name, int32_t sample_rate) {
    if (sample_rate <= 0) sample_rate = 48000;
    const char *req_name = (dev_name && dev_name[0]) ? dev_name : "";

    AcquireSRWLockExclusive(&g_out_mu);
    pc_close_out_locked();
    InterlockedExchange(&g_out_abort, 0);
    g_out_last_err[0] = '\0';
    g_out_active_info[0] = '\0';
    g_out_is_pcm16 = 0;

    UINT dev_id = WAVE_MAPPER;
    char matched_name[64];
    pc_match_waveout_device(req_name, &dev_id, matched_name, sizeof(matched_name));

    HWAVEOUT hwo = NULL;
    int is_pcm16 = 0;
    int opened = 0;
    int used_fallback = 0;

    MMRESULT rc1 = pc_open_waveout_handle(&hwo, dev_id, sample_rate, 0);
    if (rc1 == MMSYSERR_NOERROR) {
        opened = 1;
    } else {
        MMRESULT rc2 = pc_open_waveout_handle(&hwo, dev_id, sample_rate, 1);
        if (rc2 == MMSYSERR_NOERROR) {
            is_pcm16 = 1;
            opened = 1;
        } else if (dev_id != WAVE_MAPPER) {
            MMRESULT rc3 = pc_open_waveout_handle(&hwo, WAVE_MAPPER, sample_rate, 0);
            if (rc3 == MMSYSERR_NOERROR) {
                opened = 1;
                used_fallback = 1;
            } else {
                MMRESULT rc4 = pc_open_waveout_handle(&hwo, WAVE_MAPPER, sample_rate, 1);
                if (rc4 == MMSYSERR_NOERROR) {
                    is_pcm16 = 1;
                    opened = 1;
                    used_fallback = 1;
                } else {
                    snprintf(g_out_last_err, sizeof(g_out_last_err),
                        "waveOutOpen failed dev=\"%s\": f32=%u p16=%u map_f32=%u map_p16=%u",
                        matched_name, (unsigned)rc1, (unsigned)rc2, (unsigned)rc3, (unsigned)rc4);
                }
            }
        } else {
            snprintf(g_out_last_err, sizeof(g_out_last_err),
                "waveOutOpen failed WAVE_MAPPER: f32=%u p16=%u", (unsigned)rc1, (unsigned)rc2);
        }
    }

    if (!opened) {
        ReleaseSRWLockExclusive(&g_out_mu);
        return 0;
    }

    g_hwo = hwo;
    g_out_is_pcm16 = is_pcm16;
    if (used_fallback) {
        snprintf(g_out_active_info, sizeof(g_out_active_info),
            "dev=WAVE_MAPPER (fallback from \"%s\") fmt=%s rate=%d",
            matched_name, is_pcm16 ? "pcm16" : "f32", (int)sample_rate);
    } else {
        snprintf(g_out_active_info, sizeof(g_out_active_info),
            "dev=\"%s\" fmt=%s rate=%d",
            matched_name, is_pcm16 ? "pcm16" : "f32", (int)sample_rate);
    }

    for (int i = 0; i < PC_RING_SLOTS; i++) {
        memset(&g_out_hdrs[i], 0, sizeof(WAVEHDR));
        size_t init_bytes = 2048 * sizeof(float);
        g_out_bufs[i] = (uint8_t *)malloc(init_bytes);
        g_out_caps[i] = g_out_bufs[i] ? init_bytes : 0;
    }
    g_out_next = 0;
    ReleaseSRWLockExclusive(&g_out_mu);
    return 1;
}

int32_t pc_winaudio_clear_abort(void) {
    InterlockedExchange(&g_out_abort, 0);
    return 1;
}

int32_t pc_winaudio_write_f32(const float *stereo, int32_t num_floats) {
    if (!stereo || num_floats <= 0) return 0;
    if (InterlockedCompareExchange(&g_out_abort, 0, 0) != 0) return 0;

    for (;;) {
        if (InterlockedCompareExchange(&g_out_abort, 0, 0) != 0) return 0;
        AcquireSRWLockExclusive(&g_out_mu);
        if (!g_hwo) {
            ReleaseSRWLockExclusive(&g_out_mu);
            return 0;
        }
        int slot = g_out_next;
        if (!(g_out_hdrs[slot].dwFlags & WHDR_INQUEUE)) {
            if (g_out_hdrs[slot].dwFlags & WHDR_PREPARED) {
                waveOutUnprepareHeader(g_hwo, &g_out_hdrs[slot], sizeof(WAVEHDR));
            }
            size_t need_bytes = g_out_is_pcm16
                ? ((size_t)num_floats * sizeof(int16_t))
                : ((size_t)num_floats * sizeof(float));
            if (g_out_caps[slot] < need_bytes) {
                uint8_t *nb = (uint8_t *)realloc(g_out_bufs[slot], need_bytes);
                if (!nb) {
                    snprintf(g_out_last_err, sizeof(g_out_last_err), "realloc(%zu) failed", need_bytes);
                    ReleaseSRWLockExclusive(&g_out_mu);
                    return 0;
                }
                g_out_bufs[slot] = nb;
                g_out_caps[slot] = need_bytes;
            }
            if (g_out_is_pcm16) {
                int16_t *dst16 = (int16_t *)g_out_bufs[slot];
                for (int32_t i = 0; i < num_floats; i++) {
                    float v = stereo[i];
                    if (!(v == v) || (v - v) != 0.0f) v = 0.0f;
                    else if (v > 1.0f) v = 1.0f;
                    else if (v < -1.0f) v = -1.0f;
                    dst16[i] = (int16_t)(v * 32767.0f);
                }
            } else {
                memcpy(g_out_bufs[slot], stereo, need_bytes);
            }
            memset(&g_out_hdrs[slot], 0, sizeof(WAVEHDR));
            g_out_hdrs[slot].lpData = (LPSTR)g_out_bufs[slot];
            g_out_hdrs[slot].dwBufferLength = (DWORD)need_bytes;
            MMRESULT p_rc = waveOutPrepareHeader(g_hwo, &g_out_hdrs[slot], sizeof(WAVEHDR));
            if (p_rc != MMSYSERR_NOERROR) {
                snprintf(g_out_last_err, sizeof(g_out_last_err), "waveOutPrepareHeader rc=%u", (unsigned)p_rc);
                ReleaseSRWLockExclusive(&g_out_mu);
                return 0;
            }
            MMRESULT w_rc = waveOutWrite(g_hwo, &g_out_hdrs[slot], sizeof(WAVEHDR));
            if (w_rc != MMSYSERR_NOERROR) {
                snprintf(g_out_last_err, sizeof(g_out_last_err), "waveOutWrite rc=%u", (unsigned)w_rc);
                waveOutUnprepareHeader(g_hwo, &g_out_hdrs[slot], sizeof(WAVEHDR));
                ReleaseSRWLockExclusive(&g_out_mu);
                return 0;
            }
            g_out_next = (slot + 1) % PC_RING_SLOTS;
            ReleaseSRWLockExclusive(&g_out_mu);
            return 1;
        }
        ReleaseSRWLockExclusive(&g_out_mu);
        Sleep(2);
    }
}

int32_t pc_winaudio_pause(void) {
    AcquireSRWLockExclusive(&g_out_mu);
    int32_t ok = (g_hwo && waveOutPause(g_hwo) == MMSYSERR_NOERROR) ? 1 : 0;
    ReleaseSRWLockExclusive(&g_out_mu);
    return ok;
}

int32_t pc_winaudio_resume(void) {
    AcquireSRWLockExclusive(&g_out_mu);
    int32_t ok = (g_hwo && waveOutRestart(g_hwo) == MMSYSERR_NOERROR) ? 1 : 0;
    ReleaseSRWLockExclusive(&g_out_mu);
    return ok;
}

int32_t pc_winaudio_flush(void) {
    InterlockedExchange(&g_out_abort, 1);
    AcquireSRWLockExclusive(&g_out_mu);
    if (g_hwo) waveOutReset(g_hwo);
    ReleaseSRWLockExclusive(&g_out_mu);
    return 1;
}

int32_t pc_winaudio_drain(void) {
    for (;;) {
        if (InterlockedCompareExchange(&g_out_abort, 0, 0) != 0) return 0;
        AcquireSRWLockExclusive(&g_out_mu);
        if (!g_hwo) {
            ReleaseSRWLockExclusive(&g_out_mu);
            return 0;
        }
        int busy = 0;
        for (int i = 0; i < PC_RING_SLOTS; i++) {
            if (g_out_hdrs[i].dwFlags & WHDR_INQUEUE) {
                busy = 1;
                break;
            }
        }
        ReleaseSRWLockExclusive(&g_out_mu);
        if (!busy) return 1;
        Sleep(5);
    }
}

int32_t pc_winaudio_close(void) {
    InterlockedExchange(&g_out_abort, 1);
    AcquireSRWLockExclusive(&g_out_mu);
    pc_close_out_locked();
    ReleaseSRWLockExclusive(&g_out_mu);
    return 1;
}

// PulseAudio stubs on Windows
int32_t pc_pulse_available(void) { return 0; }
int32_t pc_pulse_open(const char *app_name, const char *sink_name, int32_t sample_rate) {
    (void)app_name; (void)sink_name; (void)sample_rate; return 0;
}
int32_t pc_pulse_write_f32(const float *stereo, int32_t num_floats) {
    (void)stereo; (void)num_floats; return 0;
}
int32_t pc_pulse_flush(void) { return 0; }
int32_t pc_pulse_drain(void) { return 0; }
int32_t pc_pulse_close(void) { return 0; }
int32_t pc_pulse_last_error(uint8_t *dst, int32_t cap) { (void)dst; (void)cap; return 0; }

// =========================================================================
// Windows Media Foundation IMFSourceReader decoder (MP4/AAC, MP3, WAV, FLAC)
// =========================================================================

typedef struct PcComObj {
    void **vtbl;
} PcComObj;

#define PC_MF_VERSION 0x00020070UL
#define PC_MF_STARTUP_NOSOCKET 0x1UL
#define PC_MF_SR_FIRST_AUDIO_STREAM 0xFFFFFFFDUL
#define PC_MF_SR_ALL_STREAMS        0xFFFFFFFEUL
#define PC_MF_SRF_ENDOFSTREAM             0x00000002UL
#define PC_MF_SRF_CURRENTMEDIATYPECHANGED 0x00000020UL

static const GUID PC_MF_MT_MAJOR_TYPE     = {0x48EBA18E, 0xF8C9, 0x4687, {0xBF, 0x11, 0x0A, 0x74, 0xC9, 0xF9, 0x6A, 0x8F}};
static const GUID PC_MF_MT_SUBTYPE        = {0xF7E34C9A, 0x42E8, 0x4714, {0xB7, 0x4B, 0xCB, 0x29, 0xD7, 0x2C, 0x35, 0xE5}};
static const GUID PC_MF_MT_AUDIO_CHANNELS = {0x37E48BF5, 0x645E, 0x4C5B, {0x89, 0xDE, 0xAD, 0xA9, 0xE2, 0x9B, 0x69, 0x6A}};
static const GUID PC_MF_MT_AUDIO_SR       = {0x5FAEEAE7, 0x0290, 0x4C31, {0x9E, 0x8A, 0xC5, 0x34, 0xF6, 0x8D, 0x9D, 0xBA}};
static const GUID PC_MF_MT_AUDIO_BPS      = {0xF2DEB57F, 0x40FA, 0x4764, {0xAA, 0x33, 0xED, 0x4F, 0x2D, 0x1F, 0xF6, 0x69}};
static const GUID PC_MF_MEDIATYPE_AUDIO   = {0x73647561, 0x0000, 0x0010, {0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}};
static const GUID PC_MF_AUDIO_FLOAT       = {0x00000003, 0x0000, 0x0010, {0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}};
static const GUID PC_MF_AUDIO_PCM         = {0x00000001, 0x0000, 0x0010, {0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}};
static const GUID PC_GUID_NULL            = {0, 0, 0, {0, 0, 0, 0, 0, 0, 0, 0}};

typedef HRESULT (WINAPI *fn_MFStartup)(ULONG, DWORD);
typedef HRESULT (WINAPI *fn_MFShutdown)(void);
typedef HRESULT (WINAPI *fn_MFCreateMediaType)(PcComObj **);
typedef HRESULT (WINAPI *fn_MFCreateSourceReaderFromURL)(LPCWSTR, PcComObj *, PcComObj **);

static HMODULE g_mfplat = NULL;
static HMODULE g_mfreadwrite = NULL;
static fn_MFStartup g_MFStartup = NULL;
static fn_MFShutdown g_MFShutdown = NULL;
static fn_MFCreateMediaType g_MFCreateMediaType = NULL;
static fn_MFCreateSourceReaderFromURL g_MFCreateSourceReaderFromURL = NULL;

static int pc_mf_load_dlls(void) {
    if (g_MFStartup && g_MFCreateMediaType && g_MFCreateSourceReaderFromURL) return 1;
    if (!g_mfplat) g_mfplat = LoadLibraryA("mfplat.dll");
    if (!g_mfreadwrite) g_mfreadwrite = LoadLibraryA("mfreadwrite.dll");
    if (!g_mfplat || !g_mfreadwrite) return 0;
    g_MFStartup = (fn_MFStartup)(void *)GetProcAddress(g_mfplat, "MFStartup");
    g_MFShutdown = (fn_MFShutdown)(void *)GetProcAddress(g_mfplat, "MFShutdown");
    g_MFCreateMediaType = (fn_MFCreateMediaType)(void *)GetProcAddress(g_mfplat, "MFCreateMediaType");
    g_MFCreateSourceReaderFromURL = (fn_MFCreateSourceReaderFromURL)(void *)GetProcAddress(g_mfreadwrite, "MFCreateSourceReaderFromURL");
    return (g_MFStartup && g_MFShutdown && g_MFCreateMediaType && g_MFCreateSourceReaderFromURL) ? 1 : 0;
}

static void pc_com_release(PcComObj *p) {
    if (p && p->vtbl && p->vtbl[2]) {
        ((ULONG (STDMETHODCALLTYPE *)(PcComObj *))p->vtbl[2])(p);
    }
}
static HRESULT pc_mf_set_guid(PcComObj *a, const GUID *k, const GUID *v) {
    return ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, const GUID *, const GUID *))a->vtbl[24])(a, k, v);
}
static HRESULT pc_mf_set_u32(PcComObj *a, const GUID *k, UINT32 v) {
    return ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, const GUID *, UINT32))a->vtbl[21])(a, k, v);
}
static HRESULT pc_mf_get_guid(PcComObj *a, const GUID *k, GUID *out) {
    return ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, const GUID *, GUID *))a->vtbl[10])(a, k, out);
}
static HRESULT pc_mf_get_u32(PcComObj *a, const GUID *k, UINT32 *out) {
    return ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, const GUID *, UINT32 *))a->vtbl[7])(a, k, out);
}
static int pc_guid_eq(const GUID *a, const GUID *b) {
    return memcmp(a, b, sizeof(GUID)) == 0;
}

static PcComObj *g_sr = NULL;
static int g_sr_mf_started = 0;
static int g_sr_com_inited = 0;
static int g_sr_is_float = 1;
static int g_sr_channels = 2;
static int g_sr_rate = 48000;
static int g_sr_eof = 0;
static float *g_sr_pending = NULL;
static int32_t g_sr_pending_len = 0;
static int32_t g_sr_pending_pos = 0;
static int32_t g_sr_pending_cap = 0;

typedef struct PcPropVariant {
    uint16_t vt, r1, r2, r3;
    int64_t hval;
    int64_t pad;
} PcPropVariant;

int32_t pc_mf_available(void) {
    return pc_mf_load_dlls();
}

int32_t pc_mf_reader_seek_ms(int64_t pos_ms) {
    if (!g_sr) return 0;
    if (pos_ms < 0) pos_ms = 0;
    PcPropVariant pv;
    memset(&pv, 0, sizeof(pv));
    pv.vt = 20; // VT_I8
    pv.hval = pos_ms * 10000LL;
    HRESULT hr = ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, const GUID *, const void *))g_sr->vtbl[8])(g_sr, &PC_GUID_NULL, &pv);
    if (SUCCEEDED(hr)) {
        g_sr_pending_pos = 0;
        g_sr_pending_len = 0;
        g_sr_eof = 0;
        return 1;
    }
    return 0;
}

void pc_mf_reader_close(void) {
    if (g_sr) {
        pc_com_release(g_sr);
        g_sr = NULL;
    }
    if (g_sr_mf_started && g_MFShutdown) {
        g_MFShutdown();
        g_sr_mf_started = 0;
    }
    if (g_sr_com_inited) {
        CoUninitialize();
        g_sr_com_inited = 0;
    }
    if (g_sr_pending) {
        free(g_sr_pending);
        g_sr_pending = NULL;
    }
    g_sr_pending_len = 0;
    g_sr_pending_pos = 0;
    g_sr_pending_cap = 0;
    g_sr_eof = 0;
}

static void pc_sr_refresh_media_type(PcComObj *sr) {
    g_sr_is_float = 1;
    g_sr_channels = 2;
    g_sr_rate = 48000;
    PcComObj *cur_mt = NULL;
    if (SUCCEEDED(((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, DWORD, PcComObj **))sr->vtbl[6])(sr, PC_MF_SR_FIRST_AUDIO_STREAM, &cur_mt)) && cur_mt) {
        GUID sub;
        UINT32 ch = 0, rate = 0;
        if (SUCCEEDED(pc_mf_get_guid(cur_mt, &PC_MF_MT_SUBTYPE, &sub))) {
            g_sr_is_float = pc_guid_eq(&sub, &PC_MF_AUDIO_FLOAT) ? 1 : 0;
        }
        if (SUCCEEDED(pc_mf_get_u32(cur_mt, &PC_MF_MT_AUDIO_CHANNELS, &ch)) && ch > 0) g_sr_channels = (int)ch;
        if (SUCCEEDED(pc_mf_get_u32(cur_mt, &PC_MF_MT_AUDIO_SR, &rate)) && rate > 0) g_sr_rate = (int)rate;
        pc_com_release(cur_mt);
    }
}

int32_t pc_mf_reader_open(const char *path_utf8) {
    pc_mf_reader_close();
    if (!path_utf8 || !path_utf8[0]) return 0;
    if (!pc_mf_load_dlls()) return 0;

    int wlen = MultiByteToWideChar(CP_UTF8, 0, path_utf8, -1, NULL, 0);
    if (wlen <= 0 || wlen > 4096) return 0;
    WCHAR *wpath = (WCHAR *)malloc((size_t)wlen * sizeof(WCHAR));
    if (!wpath) return 0;
    MultiByteToWideChar(CP_UTF8, 0, path_utf8, -1, wpath, wlen);

    HRESULT chr = CoInitializeEx(NULL, COINIT_MULTITHREADED);
    if (SUCCEEDED(chr)) g_sr_com_inited = 1;

    if (FAILED(g_MFStartup(PC_MF_VERSION, PC_MF_STARTUP_NOSOCKET))) {
        free(wpath);
        pc_mf_reader_close();
        return 0;
    }
    g_sr_mf_started = 1;

    PcComObj *sr = NULL;
    HRESULT hr = g_MFCreateSourceReaderFromURL(wpath, NULL, &sr);
    free(wpath);
    if (FAILED(hr) || !sr) {
        pc_mf_reader_close();
        return 0;
    }
    g_sr = sr;

    ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, DWORD, BOOL))sr->vtbl[4])(sr, PC_MF_SR_ALL_STREAMS, FALSE);
    ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, DWORD, BOOL))sr->vtbl[4])(sr, PC_MF_SR_FIRST_AUDIO_STREAM, TRUE);

    PcComObj *mt = NULL;
    if (SUCCEEDED(g_MFCreateMediaType(&mt)) && mt) {
        pc_mf_set_guid(mt, &PC_MF_MT_MAJOR_TYPE, &PC_MF_MEDIATYPE_AUDIO);
        pc_mf_set_guid(mt, &PC_MF_MT_SUBTYPE, &PC_MF_AUDIO_FLOAT);
        pc_mf_set_u32(mt, &PC_MF_MT_AUDIO_SR, 48000);
        pc_mf_set_u32(mt, &PC_MF_MT_AUDIO_CHANNELS, 2);
        pc_mf_set_u32(mt, &PC_MF_MT_AUDIO_BPS, 32);
        hr = ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, DWORD, DWORD *, PcComObj *))sr->vtbl[7])(sr, PC_MF_SR_FIRST_AUDIO_STREAM, NULL, mt);
        pc_com_release(mt);
        if (FAILED(hr) && SUCCEEDED(g_MFCreateMediaType(&mt)) && mt) {
            pc_mf_set_guid(mt, &PC_MF_MT_MAJOR_TYPE, &PC_MF_MEDIATYPE_AUDIO);
            pc_mf_set_guid(mt, &PC_MF_MT_SUBTYPE, &PC_MF_AUDIO_FLOAT);
            hr = ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, DWORD, DWORD *, PcComObj *))sr->vtbl[7])(sr, PC_MF_SR_FIRST_AUDIO_STREAM, NULL, mt);
            if (FAILED(hr)) {
                pc_mf_set_guid(mt, &PC_MF_MT_SUBTYPE, &PC_MF_AUDIO_PCM);
                hr = ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, DWORD, DWORD *, PcComObj *))sr->vtbl[7])(sr, PC_MF_SR_FIRST_AUDIO_STREAM, NULL, mt);
            }
            pc_com_release(mt);
        }
        if (FAILED(hr)) {
            pc_mf_reader_close();
            return 0;
        }
    }

    pc_sr_refresh_media_type(sr);
    return 1;
}

static void pc_sr_push_pending(const float *stereo, int32_t count) {
    if (count <= 0) return;
    if (g_sr_pending_pos > 0 && g_sr_pending_pos == g_sr_pending_len) {
        g_sr_pending_pos = 0;
        g_sr_pending_len = 0;
    }
    int32_t need = g_sr_pending_len + count;
    if (need > g_sr_pending_cap) {
        int32_t new_cap = g_sr_pending_cap ? g_sr_pending_cap * 2 : 16384;
        while (new_cap < need) new_cap *= 2;
        float *nb = (float *)realloc(g_sr_pending, (size_t)new_cap * sizeof(float));
        if (!nb) return;
        g_sr_pending = nb;
        g_sr_pending_cap = new_cap;
    }
    memcpy(g_sr_pending + g_sr_pending_len, stereo, (size_t)count * sizeof(float));
    g_sr_pending_len += count;
}

int32_t pc_mf_reader_read_f32(float *out_pcm, int32_t out_cap_floats) {
    if (!g_sr || !out_pcm || out_cap_floats <= 0) return -1;

    while (g_sr_pending_pos >= g_sr_pending_len && !g_sr_eof) {
        DWORD actual_idx = 0, flags = 0;
        LONGLONG ts = 0;
        PcComObj *sample = NULL;
        HRESULT hr = ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, DWORD, DWORD, DWORD *, DWORD *, LONGLONG *, PcComObj **))g_sr->vtbl[9])(
            g_sr, PC_MF_SR_FIRST_AUDIO_STREAM, 0, &actual_idx, &flags, &ts, &sample);
        if (FAILED(hr)) return -1;
        if (flags & PC_MF_SRF_CURRENTMEDIATYPECHANGED) pc_sr_refresh_media_type(g_sr);
        if (flags & PC_MF_SRF_ENDOFSTREAM) g_sr_eof = 1;
        if (!sample) continue;

        PcComObj *contig = NULL;
        if (SUCCEEDED(((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, PcComObj **))sample->vtbl[41])(sample, &contig)) && contig) {
            BYTE *pdata = NULL;
            DWORD cur_len = 0;
            if (SUCCEEDED(((HRESULT (STDMETHODCALLTYPE *)(PcComObj *, BYTE **, DWORD *, DWORD *))contig->vtbl[3])(contig, &pdata, NULL, &cur_len)) && pdata && cur_len > 0) {
                int ch = g_sr_channels > 0 ? g_sr_channels : 2;
                int bps = g_sr_is_float ? 4 : 2;
                int frames = (int)(cur_len / (DWORD)(ch * bps));
                if (frames > 0) {
                    float *tmp = (float *)malloc((size_t)frames * 2 * sizeof(float));
                    if (tmp) {
                        for (int f = 0; f < frames; f++) {
                            float l = 0.0f, r = 0.0f;
                            if (g_sr_is_float) {
                                const float *pf = (const float *)pdata;
                                l = pf[f * ch];
                                r = (ch >= 2) ? pf[f * ch + 1] : l;
                            } else {
                                const int16_t *ps = (const int16_t *)pdata;
                                l = (float)ps[f * ch] / 32768.0f;
                                r = (ch >= 2) ? (float)ps[f * ch + 1] / 32768.0f : l;
                            }
                            tmp[f * 2] = l;
                            tmp[f * 2 + 1] = r;
                        }
                        if (g_sr_rate != 48000 && g_sr_rate > 0) {
                            int dst_frames = (int)(((int64_t)frames * 48000) / g_sr_rate);
                            if (dst_frames > 0) {
                                float *rs = (float *)malloc((size_t)dst_frames * 2 * sizeof(float));
                                if (rs) {
                                    double ratio = (double)g_sr_rate / 48000.0;
                                    for (int i = 0; i < dst_frames; i++) {
                                        double pos = (double)i * ratio;
                                        int idx = (int)pos;
                                        float frac = (float)(pos - (double)idx);
                                        if (idx >= frames - 1) {
                                            rs[i * 2] = tmp[(frames - 1) * 2];
                                            rs[i * 2 + 1] = tmp[(frames - 1) * 2 + 1];
                                        } else {
                                            rs[i * 2] = tmp[idx * 2] * (1.0f - frac) + tmp[(idx + 1) * 2] * frac;
                                            rs[i * 2 + 1] = tmp[idx * 2 + 1] * (1.0f - frac) + tmp[(idx + 1) * 2 + 1] * frac;
                                        }
                                    }
                                    pc_sr_push_pending(rs, dst_frames * 2);
                                    free(rs);
                                }
                            }
                        } else {
                            pc_sr_push_pending(tmp, frames * 2);
                        }
                        free(tmp);
                    }
                }
                ((HRESULT (STDMETHODCALLTYPE *)(PcComObj *))contig->vtbl[4])(contig);
            }
            pc_com_release(contig);
        }
        pc_com_release(sample);
    }

    int32_t avail = g_sr_pending_len - g_sr_pending_pos;
    if (avail <= 0) return 0;
    int32_t take = avail < out_cap_floats ? avail : out_cap_floats;
    take &= ~1;
    if (take <= 0) return 0;
    memcpy(out_pcm, g_sr_pending + g_sr_pending_pos, (size_t)take * sizeof(float));
    g_sr_pending_pos += take;
    if (g_sr_pending_pos >= g_sr_pending_len) {
        g_sr_pending_pos = 0;
        g_sr_pending_len = 0;
    }
    return take;
}

#else
// =========================================================================
// Linux / POSIX: PulseAudio dlopen (libpulse-simple.so.0) + Windows stubs
// =========================================================================

#include <dlfcn.h>

int32_t pc_winaudio_available(void) { return 0; }
int32_t pc_winaudio_device_count(void) { return 0; }
int32_t pc_winaudio_device_name(int32_t idx, uint8_t *dst, int32_t cap) { (void)idx; (void)dst; (void)cap; return 0; }
int32_t pc_winaudio_open(const char *dev_name, int32_t sample_rate) { (void)dev_name; (void)sample_rate; return 0; }
int32_t pc_winaudio_clear_abort(void) { return 0; }
int32_t pc_winaudio_write_f32(const float *stereo, int32_t num_floats) { (void)stereo; (void)num_floats; return 0; }
int32_t pc_winaudio_pause(void) { return 0; }
int32_t pc_winaudio_resume(void) { return 0; }
int32_t pc_winaudio_flush(void) { return 0; }
int32_t pc_winaudio_drain(void) { return 0; }
int32_t pc_winaudio_close(void) { return 0; }
int32_t pc_winaudio_last_error(uint8_t *dst, int32_t cap) { (void)dst; (void)cap; return 0; }
int32_t pc_winaudio_active_info(uint8_t *dst, int32_t cap) { (void)dst; (void)cap; return 0; }

int32_t pc_mf_available(void) { return 0; }
int32_t pc_mf_reader_open(const char *path_utf8) { (void)path_utf8; return 0; }
int32_t pc_mf_reader_read_f32(float *out_pcm, int32_t out_cap_floats) { (void)out_pcm; (void)out_cap_floats; return -1; }
int32_t pc_mf_reader_seek_ms(int64_t pos_ms) { (void)pos_ms; return 0; }
void pc_mf_reader_close(void) {}

typedef struct {
    int32_t format; // PA_SAMPLE_FLOAT32LE = 5
    uint32_t rate;
    uint8_t channels;
} pc_pa_sample_spec;

typedef void *(*fn_pa_simple_new)(const char *server, const char *name, int dir, const char *dev,
                                  const char *stream_name, const pc_pa_sample_spec *ss,
                                  const void *map, const void *attr, int *error);
typedef int (*fn_pa_simple_write)(void *s, const void *data, size_t bytes, int *error);
typedef int (*fn_pa_simple_flush)(void *s, int *error);
typedef int (*fn_pa_simple_drain)(void *s, int *error);
typedef void (*fn_pa_simple_free)(void *s);

static void *g_pa_lib = NULL;
static int g_pa_tried = 0;
static fn_pa_simple_new g_pa_new = NULL;
static fn_pa_simple_write g_pa_write = NULL;
static fn_pa_simple_flush g_pa_flush = NULL;
static fn_pa_simple_drain g_pa_drain = NULL;
static fn_pa_simple_free g_pa_free = NULL;
static void *g_pa_handle = NULL;
static char g_pa_err[256] = "";

static int pc_pulse_load(void) {
    if (g_pa_new && g_pa_write && g_pa_free) return 1;
    if (g_pa_tried) return 0;
    g_pa_tried = 1;
    g_pa_lib = dlopen("libpulse-simple.so.0", RTLD_LAZY | RTLD_LOCAL);
    if (!g_pa_lib) {
        snprintf(g_pa_err, sizeof(g_pa_err), "libpulse-simple.so.0 not found");
        return 0;
    }
    g_pa_new = (fn_pa_simple_new)dlsym(g_pa_lib, "pa_simple_new");
    g_pa_write = (fn_pa_simple_write)dlsym(g_pa_lib, "pa_simple_write");
    g_pa_flush = (fn_pa_simple_flush)dlsym(g_pa_lib, "pa_simple_flush");
    g_pa_drain = (fn_pa_simple_drain)dlsym(g_pa_lib, "pa_simple_drain");
    g_pa_free = (fn_pa_simple_free)dlsym(g_pa_lib, "pa_simple_free");
    if (!g_pa_new || !g_pa_write || !g_pa_free) {
        snprintf(g_pa_err, sizeof(g_pa_err), "libpulse-simple missing required symbols");
        return 0;
    }
    return 1;
}

int32_t pc_pulse_available(void) {
    return pc_pulse_load();
}

int32_t pc_pulse_close(void) {
    if (g_pa_handle && g_pa_free) {
        g_pa_free(g_pa_handle);
        g_pa_handle = NULL;
    }
    return 1;
}

int32_t pc_pulse_open(const char *app_name, const char *sink_name, int32_t sample_rate) {
    pc_pulse_close();
    if (!pc_pulse_load()) return 0;
    if (sample_rate <= 0) sample_rate = 48000;
    pc_pa_sample_spec ss;
    ss.format = 5; // PA_SAMPLE_FLOAT32LE
    ss.rate = (uint32_t)sample_rate;
    ss.channels = 2;
    int err = 0;
    const char *app = (app_name && app_name[0]) ? app_name : "PoundControl";
    const char *sink = (sink_name && sink_name[0] &&
                        strcmp(sink_name, "System Default") != 0) ? sink_name : NULL;
    g_pa_handle = g_pa_new(NULL, app, 1 /* PA_STREAM_PLAYBACK */, sink, "Soundboard", &ss, NULL, NULL, &err);
    if (!g_pa_handle) {
        snprintf(g_pa_err, sizeof(g_pa_err), "pa_simple_new failed: err=%d", err);
        return 0;
    }
    g_pa_err[0] = '\0';
    return 1;
}

int32_t pc_pulse_write_f32(const float *stereo, int32_t num_floats) {
    if (!g_pa_handle || !g_pa_write || !stereo || num_floats <= 0) return 0;
    int err = 0;
    if (g_pa_write(g_pa_handle, stereo, (size_t)num_floats * sizeof(float), &err) < 0) {
        snprintf(g_pa_err, sizeof(g_pa_err), "pa_simple_write failed: err=%d", err);
        return 0;
    }
    return 1;
}

int32_t pc_pulse_flush(void) {
    if (!g_pa_handle || !g_pa_flush) return 0;
    int err = 0;
    return g_pa_flush(g_pa_handle, &err) >= 0 ? 1 : 0;
}

int32_t pc_pulse_drain(void) {
    if (!g_pa_handle || !g_pa_drain) return 0;
    int err = 0;
    return g_pa_drain(g_pa_handle, &err) >= 0 ? 1 : 0;
}

int32_t pc_pulse_last_error(uint8_t *dst, int32_t cap) {
    return pc_copy_cstr(g_pa_err, dst, cap);
}
#endif

// =========================================================================
// Dynamic Opus decoder (opus.dll on Windows, libopus.so.0 on Linux)
// =========================================================================

typedef void *(*fn_opus_decoder_create)(int32_t fs, int channels, int *error);
typedef int (*fn_opus_decode_float)(void *st, const unsigned char *data, int32_t len, float *pcm, int frame_size, int decode_fec);
typedef int (*fn_opus_decode_s16)(void *st, const unsigned char *data, int32_t len, int16_t *pcm, int frame_size, int decode_fec);
typedef void (*fn_opus_decoder_destroy)(void *st);

static int g_opus_tried = 0;
static fn_opus_decoder_create g_opus_create = NULL;
static fn_opus_decode_float g_opus_decode_float = NULL;
static fn_opus_decode_s16 g_opus_decode_s16 = NULL;
static fn_opus_decoder_destroy g_opus_destroy = NULL;
static void *g_opus_dec = NULL;
static int32_t g_opus_channels = 2;

static int pc_opus_load(void) {
    if (g_opus_create && (g_opus_decode_float || g_opus_decode_s16) && g_opus_destroy) return 1;
    if (g_opus_tried) return 0;
    g_opus_tried = 1;
#ifdef _WIN32
    HMODULE mod = LoadLibraryA("opus.dll");
    if (!mod) return 0;
    g_opus_create = (fn_opus_decoder_create)(void *)GetProcAddress(mod, "opus_decoder_create");
    g_opus_decode_float = (fn_opus_decode_float)(void *)GetProcAddress(mod, "opus_decode_float");
    g_opus_decode_s16 = (fn_opus_decode_s16)(void *)GetProcAddress(mod, "opus_decode");
    g_opus_destroy = (fn_opus_decoder_destroy)(void *)GetProcAddress(mod, "opus_decoder_destroy");
#else
    void *mod = dlopen("libopus.so.0", RTLD_LAZY | RTLD_LOCAL);
    if (!mod) return 0;
    g_opus_create = (fn_opus_decoder_create)dlsym(mod, "opus_decoder_create");
    g_opus_decode_float = (fn_opus_decode_float)dlsym(mod, "opus_decode_float");
    g_opus_decode_s16 = (fn_opus_decode_s16)dlsym(mod, "opus_decode");
    g_opus_destroy = (fn_opus_decoder_destroy)dlsym(mod, "opus_decoder_destroy");
#endif
    return (g_opus_create && (g_opus_decode_float || g_opus_decode_s16) && g_opus_destroy) ? 1 : 0;
}

int32_t pc_opus_available(void) {
    return pc_opus_load();
}

void pc_opus_close(void) {
    if (g_opus_dec && g_opus_destroy) {
        g_opus_destroy(g_opus_dec);
    }
    g_opus_dec = NULL;
}

int32_t pc_opus_open(int32_t sample_rate, int32_t channels) {
    pc_opus_close();
    if (!pc_opus_load()) return 0;
    if (sample_rate <= 0) sample_rate = 48000;
    if (channels != 1 && channels != 2) channels = 2;
    int err = 0;
    void *dec = g_opus_create(sample_rate, (int)channels, &err);
    if (!dec || err != 0) return 0;
    g_opus_dec = dec;
    g_opus_channels = channels;
    return 1;
}

int32_t pc_opus_decode_f32(const uint8_t *pkt, int32_t pkt_len, float *out_pcm, int32_t frame_size_per_ch) {
    if (!g_opus_dec || !pkt || pkt_len <= 0 || !out_pcm || frame_size_per_ch <= 0) return -1;
    if (g_opus_decode_float) {
        return (int32_t)g_opus_decode_float(g_opus_dec, pkt, pkt_len, out_pcm, (int)frame_size_per_ch, 0);
    }
    if (g_opus_decode_s16) {
        size_t total = (size_t)frame_size_per_ch * (size_t)g_opus_channels;
        int16_t *tmp = (int16_t *)malloc(total * sizeof(int16_t));
        if (!tmp) return -1;
        int n = g_opus_decode_s16(g_opus_dec, pkt, pkt_len, tmp, (int)frame_size_per_ch, 0);
        if (n > 0) {
            size_t samples = (size_t)n * (size_t)g_opus_channels;
            for (size_t i = 0; i < samples; i++) {
                out_pcm[i] = (float)tmp[i] / 32768.0f;
            }
        }
        free(tmp);
        return (int32_t)n;
    }
    return -1;
}
