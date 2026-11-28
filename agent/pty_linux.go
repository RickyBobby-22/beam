//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	tiocgptn   = 0x80045430
	tiocsptlck = 0x40045431
	tiocswinsz = 0x5414
)

type winSize struct {
	Rows   uint16
	Cols   uint16
	Xpixel uint16
	Ypixel uint16
}

type ptySession struct {
	master *os.File
	cmd    *exec.Cmd
}

func startShellPTY(cols, rows int, insecureDev bool) (*ptySession, error) {
	if cols < 10 || cols > 500 {
		cols = 80
	}
	if rows < 4 || rows > 200 {
		rows = 24
	}
	var cmd *exec.Cmd
	if os.Geteuid() == 0 {
		// Use /bin/login so the OS password stays a second factor (docs/v2-design.md).
		loginBin := "/bin/login"
		if _, err := os.Stat(loginBin); err != nil {
			loginBin = "/usr/bin/login"
		}
		cmd = exec.Command(loginBin)
	} else if insecureDev {
		cmd = exec.Command("/bin/sh", "-i")
	} else {
		return nil, fmt.Errorf("shell agent must run as root so /bin/login can authenticate users")
	}
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	var ptn uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), tiocgptn, uintptr(unsafe.Pointer(&ptn))); errno != 0 {
		master.Close()
		return nil, fmt.Errorf("TIOCGPTN: %w", errno)
	}
	var unlock int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), tiocsptlck, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		master.Close()
		return nil, fmt.Errorf("TIOCSPTLCK: %w", errno)
	}
	slavePath := fmt.Sprintf("/dev/pts/%d", ptn)
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, fmt.Errorf("open %s: %w", slavePath, err)
	}
	ws := winSize{Rows: uint16(rows), Cols: uint16(cols)}
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), tiocswinsz, uintptr(unsafe.Pointer(&ws)))

	cmd.Env = []string{"TERM=xterm-256color", "LANG=C.UTF-8", "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
	if err := cmd.Start(); err != nil {
		slave.Close()
		master.Close()
		return nil, fmt.Errorf("start shell: %w", err)
	}
	slave.Close()
	return &ptySession{master: master, cmd: cmd}, nil
}

func (p *ptySession) Resize(cols, rows int) {
	if cols < 10 || cols > 500 || rows < 4 || rows > 200 {
		return
	}
	ws := winSize{Rows: uint16(rows), Cols: uint16(cols)}
	if raw, err := p.master.SyscallConn(); err == nil {
		_ = raw.Control(func(fd uintptr) {
			_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, fd, tiocswinsz, uintptr(unsafe.Pointer(&ws)))
		})
	}
}

func (p *ptySession) Close() {
	if p.cmd != nil && p.cmd.Process != nil {
		// Kill entire session process group so child shells/commands don't leak.
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		_ = p.cmd.Process.Kill()
	}
	if p.master != nil {
		_ = p.master.Close()
	}
}
