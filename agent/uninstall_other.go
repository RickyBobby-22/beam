//go:build !windows

package main

import "errors"

func runUninstall(dir string) error {
	return errors.New("uninstall is only supported on Windows; on Linux, stop beam-agent.service and remove /usr/local/bin/beam-agent")
}
