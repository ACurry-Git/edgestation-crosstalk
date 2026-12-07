//go:build !windows

package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// dialDiscord opens Discord's IPC socket on Linux and macOS, for development. Discord puts
// discord-ipc-0 to discord-ipc-9 in the first of these folders that exists.
func dialDiscord() (net.Conn, error) {
	dirs := []string{os.Getenv("XDG_RUNTIME_DIR"), os.Getenv("TMPDIR"), os.Getenv("TMP"), os.Getenv("TEMP"), "/tmp"}
	var last error = fmt.Errorf("no Discord IPC socket found")
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		for i := 0; i < 10; i++ {
			conn, err := net.Dial("unix", filepath.Join(dir, fmt.Sprintf("discord-ipc-%d", i)))
			if err == nil {
				return conn, nil
			}
			last = err
		}
	}
	return nil, last
}
