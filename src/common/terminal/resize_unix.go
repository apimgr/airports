//go:build !windows

package terminal

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"
)

// WatchWindowSize keeps the terminal dimensions current after SIGWINCH.
func WatchWindowSize(ctx context.Context) {
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		return
	}
	_, _ = recordTerminalSize()
	go func() {
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGWINCH)
		defer signal.Stop(signals)
		for {
			select {
			case <-ctx.Done():
				return
			case <-signals:
				_, _ = recordTerminalSize()
			}
		}
	}()
}
