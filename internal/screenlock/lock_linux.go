//go:build linux

package screenlock

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const dbusCallTimeout = 500 * time.Millisecond

type screensaverTarget struct {
	service string
	path    dbus.ObjectPath
	iface   string
}

var linuxScreensavers = []screensaverTarget{
	{service: "org.freedesktop.ScreenSaver", path: "/ScreenSaver", iface: "org.freedesktop.ScreenSaver"},
	{service: "org.freedesktop.ScreenSaver", path: "/org/freedesktop/ScreenSaver", iface: "org.freedesktop.ScreenSaver"},
	{service: "org.gnome.ScreenSaver", path: "/org/gnome/ScreenSaver", iface: "org.gnome.ScreenSaver"},
	{service: "org.cinnamon.ScreenSaver", path: "/org/cinnamon/ScreenSaver", iface: "org.cinnamon.ScreenSaver"},
	{service: "org.mate.ScreenSaver", path: "/org/mate/ScreenSaver", iface: "org.mate.ScreenSaver"},
}

func isLocked() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
	defer cancel()

	answered := false

	if locked, ok := queryLogin1LockedHint(ctx); ok {
		if locked {
			return true, nil
		}
		answered = true
	}

	if locked, ok := queryScreensavers(ctx); ok {
		if locked {
			return true, nil
		}
		answered = true
	}

	if answered {
		return false, nil
	}
	return false, ErrUnsupported
}

func queryLogin1LockedHint(ctx context.Context) (locked, ok bool) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return false, false
	}
	defer func() { _ = conn.Close() }()

	mgr := conn.Object("org.freedesktop.login1", "/org/freedesktop/login1")
	var sessionPath dbus.ObjectPath
	if sid := strings.TrimSpace(os.Getenv("XDG_SESSION_ID")); sid != "" {
		if err := mgr.CallWithContext(ctx, "org.freedesktop.login1.Manager.GetSession", dbus.FlagNoAutoStart, sid).Store(&sessionPath); err != nil {
			sessionPath = ""
		}
	}
	if sessionPath == "" {
		if err := mgr.CallWithContext(ctx, "org.freedesktop.login1.Manager.GetSessionByPID", dbus.FlagNoAutoStart, uint32(os.Getpid())).Store(&sessionPath); err != nil {
			return false, false
		}
	}
	if sessionPath == "" {
		return false, false
	}

	sess := conn.Object("org.freedesktop.login1", sessionPath)
	var v dbus.Variant
	if err := sess.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", dbus.FlagNoAutoStart, "org.freedesktop.login1.Session", "LockedHint").Store(&v); err != nil {
		return false, false
	}
	hint, valid := v.Value().(bool)
	if !valid {
		return false, false
	}
	return hint, true
}

func queryScreensavers(ctx context.Context) (locked, ok bool) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return false, false
	}
	defer func() { _ = conn.Close() }()

	answered := false
	for _, t := range linuxScreensavers {
		obj := conn.Object(t.service, t.path)
		var active bool
		if err := obj.CallWithContext(ctx, t.iface+".GetActive", dbus.FlagNoAutoStart).Store(&active); err != nil {
			continue
		}
		if active {
			return true, true
		}
		answered = true
	}
	return false, answered
}
