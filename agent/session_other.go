//go:build !windows

package main

import "os/exec"

func startPluginProcess(name, exe string, args []string, dir string, env []string) (func() error, func(), error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return cmd.Wait, func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}, nil
}
