//go:build windows

package screenlock

import (
	"testing"
	"unsafe"
)

func TestWTSStructLayout(t *testing.T) {
	if got := unsafe.Offsetof(wtsInfoExW{}.Data); got != 8 {
		t.Fatalf("wtsInfoExW.Data offset = %d, want 8", got)
	}
	if got := unsafe.Offsetof(wtsInfoExLevel1W{}.SessionFlags); got != 8 {
		t.Fatalf("wtsInfoExLevel1W.SessionFlags offset = %d, want 8", got)
	}
	if got := unsafe.Offsetof(wtsInfoExW{}.Data) + unsafe.Offsetof(wtsInfoExLevel1W{}.SessionFlags); got != 16 {
		t.Fatalf("SessionFlags absolute offset = %d, want 16", got)
	}
	if got := unsafe.Offsetof(wtsInfoExLevel1W{}.LogonTime); got != 160 {
		t.Fatalf("wtsInfoExLevel1W.LogonTime offset = %d, want 160", got)
	}
}

func TestParseWTSSessionFlags(t *testing.T) {
	tests := []struct {
		flags     uint32
		wantLock  bool
		wantKnown bool
	}{
		{flags: wtsSessionStateLock, wantLock: true, wantKnown: true},
		{flags: wtsSessionStateUnlock, wantLock: false, wantKnown: true},
		{flags: 0xFFFFFFFF, wantLock: false, wantKnown: false},
		{flags: 42, wantLock: false, wantKnown: false},
	}
	for _, tc := range tests {
		locked, known := parseWTSSessionFlags(tc.flags)
		if locked != tc.wantLock || known != tc.wantKnown {
			t.Errorf("parseWTSSessionFlags(%#x) = (%v, %v), want (%v, %v)",
				tc.flags, locked, known, tc.wantLock, tc.wantKnown)
		}
	}
}

func TestIsLockedDesktopName(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{name: "Default", want: false},
		{name: "default", want: false},
		{name: "Winlogon", want: true},
		{name: "winlogon", want: true},
		{name: "Screen-saver", want: true},
		{name: "  SCREEN-SAVER  ", want: true},
		{name: "", want: false},
	}
	for _, tc := range tests {
		if got := isLockedDesktopName(tc.name); got != tc.want {
			t.Errorf("isLockedDesktopName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}
