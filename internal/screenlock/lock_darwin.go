//go:build darwin && cgo

package screenlock

/*
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation
#include <CoreGraphics/CoreGraphics.h>
#include <CoreFoundation/CoreFoundation.h>

// Returns: 1 = locked, 0 = unlocked, -1 = session dictionary unavailable.
static int pc_is_screen_locked(void) {
    CFDictionaryRef dict = CGSessionCopyCurrentDictionary();
    if (dict == NULL) {
        return -1;
    }
    int locked = 0;
    const void *val = CFDictionaryGetValue(dict, CFSTR("CGSSessionScreenIsLocked"));
    if (val != NULL && CFGetTypeID(val) == CFBooleanGetTypeID()) {
        locked = CFBooleanGetValue((CFBooleanRef)val) ? 1 : 0;
    }
    CFRelease(dict);
    return locked;
}
*/
import "C"

func isLocked() (bool, error) {
	switch C.pc_is_screen_locked() {
	case 1:
		return true, nil
	case 0:
		return false, nil
	default:
		return false, ErrUnsupported
	}
}
