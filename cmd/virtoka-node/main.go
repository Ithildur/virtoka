package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Ithildur/virtoka/internal/node"
	"github.com/Ithildur/virtoka/internal/version"
)

func main() {
	nodeVersion := version.String()
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "-v") {
		_, _ = fmt.Fprintln(os.Stdout, nodeVersion)
		return
	}
	if filepath.Base(os.Args[0]) == "virtoka-node-cli" {
		if err := node.RunCLI(os.Args[1:], nodeVersion, os.Stdin, os.Stdout); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "virtoka-node-cli: %v\n", err)
			os.Exit(1)
		}
		return
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := node.Run(os.Args[1:], nodeVersion); err != nil {
		slog.Error("Node stopped", "error", err)
		os.Exit(1)
	}
}
