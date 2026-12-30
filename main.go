package main

import (
	"context"
	"fmt"
	"os"

	"seachicken/honnyaku/internal/server"
	"seachicken/honnyaku/internal/tui"
)

var version = "0.7.0-dev"

const usage = `Usage:
  honnyaku             Launch the interactive translation TUI
  honnyaku --server    Start the language server (LSP)
  honnyaku --version   Show version
  honnyaku --help      Show help
`

func main() {
	var code int
	var err error
	switch {
	case len(os.Args) == 1:
		code, err = tui.Run(context.Background())
	case len(os.Args) == 2 && os.Args[1] == "--server":
		code, err = server.Serve(os.Stdin, os.Stdout)
	case len(os.Args) == 2 && os.Args[1] == "--version":
		fmt.Fprintln(os.Stdout, version)
	case len(os.Args) == 2 && (os.Args[1] == "--help" || os.Args[1] == "-h" || os.Args[1] == "help"):
		fmt.Fprint(os.Stdout, usage)
	default:
		code, err = 2, fmt.Errorf("unknown command %q (see honnyaku --help)", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}
