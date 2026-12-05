//go:build windows

package terminal

import (
	"context"
	"os"
	"time"

	"golang.org/x/term"
)

// WatchWindowSize polls the terminal dimensions because Windows has no SIGWINCH.
func WatchWindowSize(ctx context.Context) {
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		return
	}
	_, _ = recordTerminalSize()
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = recordTerminalSize()
			}
		}
	}()
}
