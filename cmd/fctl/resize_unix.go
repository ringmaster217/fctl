//go:build unix

package main

import (
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"

	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// watchResize sends the terminal's size to ch on every SIGWINCH until the
// returned function is called.
func watchResize(fd int, ch chan sandbox.Size) func() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGWINCH)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-sig:
				if c, r, err := term.GetSize(fd); err == nil {
					select {
					case ch <- sandbox.Size{Rows: uint(r), Cols: uint(c)}: //nolint:gosec // terminal sizes are small
					default:
					}
				}
			}
		}
	}()
	return func() {
		signal.Stop(sig)
		close(done)
	}
}
