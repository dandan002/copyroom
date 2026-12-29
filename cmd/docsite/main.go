// Docsite writes the docs out as a website of their own, which needs no server but somewhere to put files.
//
//	go run ./cmd/docsite <folder>
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/dandan002/copyroom/internal/dashboard"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: docsite <folder>")
		os.Exit(2)
	}
	if err := write(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func write(folder string) error {
	files, err := dashboard.Site("https://docs.copyroom.dev")
	if err != nil {
		return err
	}
	for name, data := range files {
		to := filepath.Join(folder, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(to, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
