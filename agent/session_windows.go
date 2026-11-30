//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	modKernel32              = syscall.NewLazyDLL("kernel32.dll")
	modAdvapi32              = syscall.NewLazyDLL("advapi32.dll")
	procWTSGetActiveConsole  = modKernel32.NewProc("WTSGetActiveConsoleSessionId")
	procProcessIdToSessionId = modKernel32.NewProc("ProcessIdToSessionId")
	procDuplicateTokenEx     = modAdvapi32.NewProc("DuplicateTokenEx")
	procSetTokenInformation  = modAdvapi32.NewProc("SetTokenInformation")
	procCreateProcessAsUserW = modAdvapi32.NewProc("CreateProcessAsUserW")
)

const (
	tokenAdjustSessionID = 0x0100
	tokenSessionIDClass  = 12
	securityImpersonate  = 2
	tokenPrimary         = 1
	createNoWindow       = 0x08000000
	createUnicodeEnv     = 0x00000400
)

func buildEnvBlock(env []string) []uint16 {
	var out []uint16
	for _, e := range env {
		out = append(out, utf16.Encode([]rune(e))...)
		out = append(out, 0)
	}
	out = append(out, 0)
	return out
}

func quoteWinArg(s string) string {
	return syscall.EscapeArg(s)
}

// startPluginProcess launches a plugin. For "engine" on Windows, if beam-agent is running
// in Session 0 (as SYSTEM), it spawns beam-engine.exe in the active interactive console
// session so DXGI Desktop Duplication and SendInput can access the user's desktop.
func startPluginProcess(name, exe string, args []string, dir string, env []string) (func() error, func(), error) {
	if name == "engine" {
		r1, _, _ := procWTSGetActiveConsole.Call()
		consoleSess := uint32(r1)
		if consoleSess == 0xFFFFFFFF {
			return nil, nil, fmt.Errorf("no active console session")
		}
		var mySess uint32
		r2, _, _ := procProcessIdToSessionId.Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&mySess)))
		if r2 != 0 && mySess != consoleSess {
			return startInSession(consoleSess, exe, args, dir, env)
		}
	}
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

func startInSession(sessionID uint32, exe string, args []string, dir string, env []string) (func() error, func(), error) {
	hProc, err := syscall.GetCurrentProcess()
	if err != nil {
		return nil, nil, err
	}
	var curTok syscall.Token
	const wantAccess = syscall.TOKEN_DUPLICATE | syscall.TOKEN_ASSIGN_PRIMARY | syscall.TOKEN_QUERY | syscall.TOKEN_ADJUST_DEFAULT | tokenAdjustSessionID
	if err := syscall.OpenProcessToken(hProc, wantAccess, &curTok); err != nil {
		return nil, nil, fmt.Errorf("OpenProcessToken: %w", err)
	}
	defer curTok.Close()

	var dupTok syscall.Token
	r1, _, e1 := procDuplicateTokenEx.Call(
		uintptr(curTok),
		0x02000000, // MAXIMUM_ALLOWED
		0,
		securityImpersonate,
		tokenPrimary,
		uintptr(unsafe.Pointer(&dupTok)),
	)
	if r1 == 0 {
		return nil, nil, fmt.Errorf("DuplicateTokenEx: %w", e1)
	}
	defer dupTok.Close()

	r2, _, e2 := procSetTokenInformation.Call(
		uintptr(dupTok),
		tokenSessionIDClass,
		uintptr(unsafe.Pointer(&sessionID)),
		unsafe.Sizeof(sessionID),
	)
	if r2 == 0 {
		return nil, nil, fmt.Errorf("SetTokenInformation(SessionId=%d): %w", sessionID, e2)
	}

	parts := make([]string, 0, 1+len(args))
	parts = append(parts, quoteWinArg(exe))
	for _, a := range args {
		parts = append(parts, quoteWinArg(a))
	}
	cmdLine, err := syscall.UTF16FromString(strings.Join(parts, " "))
	if err != nil {
		return nil, nil, err
	}
	dirPtr, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return nil, nil, err
	}
	desktopPtr, _ := syscall.UTF16PtrFromString(`winsta0\default`)
	envBlock := buildEnvBlock(env)

	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = desktopPtr
	var pi syscall.ProcessInformation

	r3, _, e3 := procCreateProcessAsUserW.Call(
		uintptr(dupTok),
		0,
		uintptr(unsafe.Pointer(&cmdLine[0])),
		0,
		0,
		0,
		createNoWindow|createUnicodeEnv,
		uintptr(unsafe.Pointer(&envBlock[0])),
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	if r3 == 0 {
		return nil, nil, fmt.Errorf("CreateProcessAsUserW: %w", e3)
	}
	_ = syscall.CloseHandle(pi.Thread)

	var (
		procMu     sync.Mutex
		procClosed bool
	)
	waitFn := func() error {
		defer func() {
			procMu.Lock()
			if !procClosed {
				procClosed = true
				_ = syscall.CloseHandle(pi.Process)
			}
			procMu.Unlock()
		}()
		_, err := syscall.WaitForSingleObject(pi.Process, syscall.INFINITE)
		if err != nil {
			return err
		}
		var code uint32
		if err := syscall.GetExitCodeProcess(pi.Process, &code); err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("exit status 0x%x", code)
		}
		return nil
	}
	killFn := func() {
		procMu.Lock()
		if !procClosed {
			_ = syscall.TerminateProcess(pi.Process, 1)
		}
		procMu.Unlock()
	}
	return waitFn, killFn, nil
}
