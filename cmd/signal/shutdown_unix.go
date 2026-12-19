//go:build !windows

package main

import (
	"os"
	"syscall"
)

func relayShutdownSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}
