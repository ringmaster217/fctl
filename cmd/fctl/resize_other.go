//go:build !unix

package main

import "github.com/ringmaster217/fctl/pkg/sandbox"

// watchResize does nothing where there is no SIGWINCH.
func watchResize(int, chan sandbox.Size) func() { return func() {} }
