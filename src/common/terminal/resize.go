// Package terminal provides terminal sizing and responsive breakpoints.
package terminal

import (
	"os"
	"sync/atomic"

	"golang.org/x/term"
)

var watchedSize atomic.Pointer[TerminalSize]

func currentTerminalSize() TerminalSize {
	if size := watchedSize.Load(); size != nil {
		return *size
	}
	return GetTerminalSize()
}

func recordTerminalSize() (int, int) {
	width, height, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || width <= 0 {
		return 0, 0
	}
	if height <= 0 {
		height = 24
	}
	size := TerminalSize{Cols: width, Rows: height, Mode: calculateMode(width, height)}
	watchedSize.Store(&size)
	return width, height
}
