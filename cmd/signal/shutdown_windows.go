//go:build windows

package main

import "os"

func relayShutdownSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}
