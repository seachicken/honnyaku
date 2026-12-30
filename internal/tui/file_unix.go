//go:build darwin || linux

package tui

import (
	"os"

	"golang.org/x/sys/unix"
)

func openWatchedFile(root *os.Root, name string) (*os.File, error) {
	// Nonblocking open prevents a replacement FIFO from hanging the watcher
	// before the opened file descriptor can be checked.
	return root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
}
