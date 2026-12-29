package ui

import (
	"os"

	"golang.org/x/sys/windows"
)

// understandsCodes turns on colour and movement, which older Windows consoles leave off unless they're asked.
func understandsCodes() bool {
	ok := false
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		var mode uint32
		h := windows.Handle(f.Fd())
		if windows.GetConsoleMode(h, &mode) == nil {
			if windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) != nil {
				return false
			}
			ok = true
		}
	}
	return ok
}
