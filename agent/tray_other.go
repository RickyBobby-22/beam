//go:build !windows

package main

import "fmt"

func runTray() error {
	return fmt.Errorf("tray is only supported on Windows")
}

func syncTrayBinary(self string) {}
