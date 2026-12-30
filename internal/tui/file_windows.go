package tui

import "os"

func openWatchedFile(root *os.Root, name string) (*os.File, error) {
	// Root.Open prevents paths and reparse points from escaping this root.
	// The caller checks the opened handle's identity before reading from it.
	return root.Open(name)
}
