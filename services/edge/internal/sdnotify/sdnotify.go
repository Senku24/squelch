// Package sdnotify implements the systemd notify protocol (READY, WATCHDOG, STOPPING, STATUS)
// without dependencies. Every call is a no-op when NOTIFY_SOCKET is unset.
package sdnotify

import (
	"net"
	"os"
	"strconv"
	"time"
)

// Notify sends a state string such as "READY=1".
func Notify(state string) error {
	addr := os.Getenv("NOTIFY_SOCKET")
	if addr == "" {
		return nil
	}
	if addr[0] == '@' { // abstract namespace
		addr = "\x00" + addr[1:]
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write([]byte(state))
	return err
}

// Ready reports start-up complete.
func Ready() error { return Notify("READY=1") }

// Watchdog pings the service watchdog.
func Watchdog() error { return Notify("WATCHDOG=1") }

// Stopping reports shutdown.
func Stopping() error { return Notify("STOPPING=1") }

// Status sets the free-form status line shown by systemctl status.
func Status(s string) error { return Notify("STATUS=" + s) }

// WatchdogInterval is the configured WatchdogSec for this process, if any.
func WatchdogInterval() (time.Duration, bool) {
	usec, err := strconv.ParseInt(os.Getenv("WATCHDOG_USEC"), 10, 64)
	if err != nil || usec <= 0 {
		return 0, false
	}
	if pid := os.Getenv("WATCHDOG_PID"); pid != "" && pid != strconv.Itoa(os.Getpid()) {
		return 0, false
	}
	return time.Duration(usec) * time.Microsecond, true
}
