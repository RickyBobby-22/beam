//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

func runUninstall(dir string) error {
	// Self-elevate via UAC if not running as Administrator.
	if !isAdminWindows() {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		verb := utf16Ptr("runas")
		file := utf16Ptr(self)
		params := utf16Ptr(fmt.Sprintf(`uninstall -dir "%s"`, dir))
		r, _, _ := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(params)), 0, swShow)
		if r <= 32 {
			return fmt.Errorf("elevation cancelled or failed")
		}
		return nil
	}

	ps := fmt.Sprintf(`
$ErrorActionPreference = 'SilentlyContinue'
Stop-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Agent'
Stop-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Tray'
Unregister-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Agent' -Confirm:$false
Unregister-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Tray' -Confirm:$false
$sched = New-Object -ComObject 'Schedule.Service'
$sched.Connect()
$sched.GetFolder('\').DeleteFolder('Beam', 0)
Get-Process beam-agent, beam-engine, beam, beam-tray | Stop-Process -Force
Get-NetFirewallRule -DisplayName 'Beam (Engine WebRTC)' | Remove-NetFirewallRule
Get-NetFirewallRule -DisplayName 'Beam (Moonlight Web video)' | Remove-NetFirewallRule
Remove-Item -Force -ErrorAction SilentlyContinue "$env:ProgramData\Microsoft\Windows\Start Menu\Programs\Beam.lnk"
Remove-Item -Recurse -Force -ErrorAction SilentlyContinue '%s'
Remove-Item -Force -ErrorAction SilentlyContinue 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Beam'
Start-Process -WindowStyle Hidden cmd.exe -ArgumentList '/c timeout /t 2 /nobreak >nul & rmdir /s /q "%s"'
`, strings.ReplaceAll(dir, `'`, `''`), filepath.Join(os.Getenv("ProgramFiles"), "Beam"))

	cmd := exec.Command("powershell.exe", "-NoProfile", "-WindowStyle", "Hidden", "-Command", ps)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
	return nil
}

func isAdminWindows() bool {
	cmd := exec.Command("net.exe", "session")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run() == nil
}
