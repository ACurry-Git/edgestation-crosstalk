//go:build windows

package main

import (
	"fmt"
	"net"
	"time"

	"github.com/Microsoft/go-winio"
)

// dialDiscord opens the first Discord IPC pipe that answers. Discord serves one of
// \\.\pipe\discord-ipc-0 to discord-ipc-9, usually 0.
func dialDiscord() (net.Conn, error) {
	var last error
	for i := 0; i < 10; i++ {
		timeout := 500 * time.Millisecond
		conn, err := winio.DialPipe(fmt.Sprintf(`\\.\pipe\discord-ipc-%d`, i), &timeout)
		if err == nil {
			return conn, nil
		}
		last = err
	}
	return nil, last
}
