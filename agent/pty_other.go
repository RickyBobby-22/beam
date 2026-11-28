//go:build !linux

package main

import (
	"errors"
	"os"
	"os/exec"
)

type ptySession struct {
	master *os.File
	cmd    *exec.Cmd
}

func startShellPTY(cols, rows int, insecureDev bool) (*ptySession, error) {
	return nil, errors.New("shell PTY is only supported on Linux")
}

func (p *ptySession) Resize(cols, rows int) {}
func (p *ptySession) Close()                {}
