//go:build linux || freebsd || openbsd || netbsd

package ui

import (
	"context"
	"time"

	"github.com/godbus/dbus/v5"
)

const statusNotifierWatcherName = "org.kde.StatusNotifierWatcher"

func isSystemTrayAvailable() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	done := make(chan bool, 1)
	go func() {
		conn, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
		if err != nil {
			done <- false
			return
		}
		defer func() {
			_ = conn.Close()
		}()

		var hasOwner bool
		if err := conn.BusObject().CallWithContext(
			ctx,
			"org.freedesktop.DBus.NameHasOwner",
			0,
			statusNotifierWatcherName,
		).Store(&hasOwner); err != nil {
			done <- false
			return
		}
		done <- hasOwner
	}()

	select {
	case available := <-done:
		return available
	case <-ctx.Done():
		return false
	}
}
