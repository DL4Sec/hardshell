package session

import (
	"os"
	"os/signal"
	"sync"
	"syscall"

	"golang.org/x/term"
)

const (
	DefaultCols uint16 = 80
	DefaultRows uint16 = 24
)

// IsTerminal reports whether the given file descriptor is attached to a terminal.
func IsTerminal(fd int) bool {
	return term.IsTerminal(fd)
}

// GetSize returns the current terminal dimensions (cols, rows) for fd,
// falling back to 80x24 if fd is not a terminal.
func GetSize(fd int) (cols, rows uint16) {
	if !term.IsTerminal(fd) {
		return DefaultCols, DefaultRows
	}
	w, h, err := term.GetSize(fd)
	if err != nil || w <= 0 || h <= 0 {
		return DefaultCols, DefaultRows
	}
	return uint16(w), uint16(h)
}

// StartRawSession puts fd into raw terminal mode (if it is a TTY) and forwards
// host SIGWINCH window resize events to resizeFn. The returned cleanup function
// restores the original terminal termios state and stops the SIGWINCH listener.
func StartRawSession(fd int, resizeFn func(cols, rows uint16) error) (cleanup func(), cols, rows uint16, err error) {
	cols, rows = GetSize(fd)
	if !term.IsTerminal(fd) {
		return func() {}, cols, rows, nil
	}

	oldState, err := term.MakeRaw(fd)
	if err != nil {
		return func() {}, cols, rows, err
	}

	winchCh := make(chan os.Signal, 1)
	doneCh := make(chan struct{})
	signal.Notify(winchCh, syscall.SIGWINCH)

	go func() {
		for {
			select {
			case <-doneCh:
				return
			case <-winchCh:
				c, r := GetSize(fd)
				if resizeFn != nil {
					_ = resizeFn(c, r)
				}
			}
		}
	}()

	var once sync.Once
	cleanup = func() {
		once.Do(func() {
			signal.Stop(winchCh)
			close(doneCh)
			_ = term.Restore(fd, oldState)
			// Ensure SGR mouse tracking, bracketed paste, and hidden cursor are reset
			// in case an interactive TUI exited abruptly.
			_, _ = os.Stdout.WriteString("\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[?25h")
		})
	}

	return cleanup, cols, rows, nil
}
