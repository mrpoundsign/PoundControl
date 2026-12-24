//go:build windows

package screenlock

import (
	"errors"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wtsCurrentServerHandle = 0
	wtsCurrentSession      = ^uintptr(0)
	wtsSessionInfoEx       = 25

	wtsInfoLevel1           = 1
	wtsSessionStateLock     = 0
	wtsSessionStateUnlock   = 1
	desktopReadObjects      = 0x0001
	uoiName                 = 2
	maxDesktopNameCodeUnits = 256
)

var (
	modWtsapi32 = windows.NewLazySystemDLL("wtsapi32.dll")
	modUser32   = windows.NewLazySystemDLL("user32.dll")

	procWTSQuerySessionInformationW = modWtsapi32.NewProc("WTSQuerySessionInformationW")
	procWTSFreeMemory               = modWtsapi32.NewProc("WTSFreeMemory")

	procOpenInputDesktop          = modUser32.NewProc("OpenInputDesktop")
	procCloseDesktop              = modUser32.NewProc("CloseDesktop")
	procGetUserObjectInformationW = modUser32.NewProc("GetUserObjectInformationW")
)

type wtsInfoExLevel1W struct {
	SessionID               uint32
	SessionState            uint32
	SessionFlags            uint32
	WinStationName          [33]uint16
	UserName                [21]uint16
	DomainName              [18]uint16
	LogonTime               int64
	ConnectTime             int64
	DisconnectTime          int64
	LastInputTime           int64
	CurrentTime             int64
	IncomingBytes           uint32
	OutgoingBytes           uint32
	IncomingFrames          uint32
	OutgoingFrames          uint32
	IncomingCompressedBytes uint32
	OutgoingCompressedBytes uint32
}

type wtsInfoExW struct {
	Level uint32
	Data  wtsInfoExLevel1W
}

func isLocked() (bool, error) {
	if locked, known := queryWTSSessionLock(); known {
		return locked, nil
	}
	return queryInputDesktopLock()
}

func queryWTSSessionLock() (bool, bool) {
	var buf *byte
	var bytesReturned uint32
	ret, _, _ := procWTSQuerySessionInformationW.Call(
		wtsCurrentServerHandle,
		wtsCurrentSession,
		wtsSessionInfoEx,
		uintptr(unsafe.Pointer(&buf)),
		uintptr(unsafe.Pointer(&bytesReturned)),
	)
	if ret == 0 || buf == nil {
		return false, false
	}
	defer func() {
		_, _, _ = procWTSFreeMemory.Call(uintptr(unsafe.Pointer(buf)))
	}()

	const minHeaderBytes = unsafe.Offsetof(wtsInfoExW{}.Data) + unsafe.Offsetof(wtsInfoExLevel1W{}.WinStationName)
	if uintptr(bytesReturned) < minHeaderBytes {
		return false, false
	}

	// Copy the returned buffer header into Go-aligned memory before inspecting fields.
	src := unsafe.Slice(buf, int(minHeaderBytes))
	var info wtsInfoExW
	dst := unsafe.Slice((*byte)(unsafe.Pointer(&info)), int(minHeaderBytes))
	copy(dst, src)

	if info.Level != wtsInfoLevel1 {
		return false, false
	}
	return parseWTSSessionFlags(info.Data.SessionFlags)
}

func parseWTSSessionFlags(flags uint32) (locked, known bool) {
	switch flags {
	case wtsSessionStateLock:
		return true, true
	case wtsSessionStateUnlock:
		return false, true
	default:
		return false, false
	}
}

func queryInputDesktopLock() (bool, error) {
	hDesk, _, callErr := procOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if hDesk == 0 {
		if errors.Is(callErr, windows.ERROR_ACCESS_DENIED) {
			return true, nil
		}
		if callErr != nil && !errors.Is(callErr, windows.ERROR_SUCCESS) {
			return false, callErr
		}
		return false, ErrUnsupported
	}
	defer func() {
		_, _, _ = procCloseDesktop.Call(hDesk)
	}()

	nameBuf := make([]uint16, maxDesktopNameCodeUnits)
	var needed uint32
	ret, _, callErr := procGetUserObjectInformationW.Call(
		hDesk,
		uoiName,
		uintptr(unsafe.Pointer(&nameBuf[0])),
		uintptr(len(nameBuf)*2),
		uintptr(unsafe.Pointer(&needed)),
	)
	if ret == 0 {
		if callErr != nil && !errors.Is(callErr, windows.ERROR_SUCCESS) {
			return false, callErr
		}
		return false, ErrUnsupported
	}
	name := windows.UTF16ToString(nameBuf)
	return isLockedDesktopName(name), nil
}

func isLockedDesktopName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "winlogon", "screen-saver":
		return true
	default:
		return false
	}
}
