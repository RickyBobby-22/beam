//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type existingConfig struct {
	BeamURL  string `json:"beamUrl"`
	DeviceID string `json:"deviceId"`
	Token    string `json:"token"`
	Owner    string `json:"owner"`
	Kind     string `json:"kind"`
}

type manifestEntry struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

type hubManifest struct {
	AgentVersion string                   `json:"agentVersion"`
	Agent        map[string]manifestEntry `json:"agent"`
	Plugins      struct {
		Engine map[string]manifestEntry `json:"engine"`
	} `json:"plugins"`
}

func beamDataDir() string {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "Beam")
}

func beamProgramDir() string {
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "Beam")
}

func loadExistingConfig() *existingConfig {
	b, err := os.ReadFile(filepath.Join(beamDataDir(), "agent.json"))
	if err != nil {
		return nil
	}
	var c existingConfig
	if json.Unmarshal(b, &c) != nil || c.BeamURL == "" || c.Token == "" {
		return nil
	}
	return &c
}

func validateBeamURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("Enter your Beam server URL (e.g. https://beam.example.com).")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", errors.New("Invalid Beam server URL.")
	}
	if u.Scheme != "https" {
		h := strings.ToLower(u.Hostname())
		if !(u.Scheme == "http" && (h == "127.0.0.1" || h == "localhost")) {
			return "", errors.New("Beam server URL must use https://")
		}
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host, "/"), nil
}

func parseClipboardSetup(s string) (beamURL, code string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	fields := strings.Fields(s)
	if len(fields) >= 3 && strings.EqualFold(fields[0], "BEAM_SETUP") {
		if u, err := validateBeamURL(fields[1]); err == nil {
			return u, fields[2]
		}
	}
	return "", ""
}

func runHiddenPS(script string) (string, error) {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func fetchManifest(cl *http.Client, beamURL, code, token string) (*hubManifest, error) {
	u := beamURL + "/agent/manifest"
	if code != "" {
		u += "?code=" + url.QueryEscape(code)
	}
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Could not reach Beam server: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		if code != "" {
			return nil, errors.New("Setup code expired or invalid. Generate a new code in Beam.")
		}
		return nil, errors.New("This PC's saved token was rejected. Enter a new setup code to re-enroll.")
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Beam server returned HTTP %d", resp.StatusCode)
	}
	var m hubManifest
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, fmt.Errorf("Invalid manifest from Beam server: %w", err)
	}
	return &m, nil
}

func downloadVerified(cl *http.Client, fileURL, token, expectedSHA, dst string) error {
	req, err := http.NewRequest("GET", fileURL, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download failed (HTTP %d)", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), resp.Body)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	got := hex.EncodeToString(h.Sum(nil))
	if expectedSHA != "" && !strings.EqualFold(got, expectedSHA) {
		_ = os.Remove(tmp)
		return fmt.Errorf("integrity check failed (SHA-256 mismatch)")
	}
	_ = os.Remove(dst + ".old")
	if _, err := os.Stat(dst); err == nil {
		_ = os.Rename(dst, dst+".old")
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Rename(dst+".old", dst)
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func copyFileFresh(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	_ = os.Remove(dst + ".old")
	if _, err := os.Stat(dst); err == nil {
		_ = os.Rename(dst, dst+".old")
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		_ = os.Rename(dst+".old", dst)
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		_ = os.Rename(dst+".old", dst)
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	return nil
}

// patchFilePEWindowsGUI flips OptionalHeader.Subsystem from CUI (3) to GUI (2)
// so beam.exe launches without opening a console window.
func patchFilePEWindowsGUI(path string) {
	b, err := os.ReadFile(path)
	if err != nil || len(b) < 0x40 || b[0] != 'M' || b[1] != 'Z' {
		return
	}
	lfanew := int(binary.LittleEndian.Uint32(b[0x3C:0x40]))
	opt := lfanew + 24
	if lfanew < 0 || opt+70 > len(b) {
		return
	}
	if b[lfanew] != 'P' || b[lfanew+1] != 'E' || b[lfanew+2] != 0 || b[lfanew+3] != 0 {
		return
	}
	magic := binary.LittleEndian.Uint16(b[opt : opt+2])
	if magic != 0x020b && magic != 0x010b {
		return
	}
	if binary.LittleEndian.Uint16(b[opt+68:opt+70]) == 3 {
		binary.LittleEndian.PutUint16(b[opt+68:opt+70], 2)
		binary.LittleEndian.PutUint32(b[opt+64:opt+68], 0)
		_ = os.WriteFile(path, b, 0o755)
	}
}

type installResult struct {
	BeamURL  string
	Owner    string
	Version  string
	Upgraded bool
}

func runInstall(rawURL, rawCode string, existing *existingConfig, onProgress func(pct int, status string)) (*installResult, error) {
	beamURL, err := validateBeamURL(rawURL)
	if err != nil {
		return nil, err
	}
	code := strings.TrimSpace(rawCode)
	upgrading := existing != nil && code == ""
	token := ""
	if upgrading {
		token = existing.Token
	}
	if !upgrading && code == "" {
		return nil, errors.New("Enter the one-time setup code from Beam.")
	}

	cl := &http.Client{Timeout: 90 * time.Second}
	dataDir := beamDataDir()
	progDir := beamProgramDir()
	agentExe := filepath.Join(dataDir, "beam-agent.exe")
	engineExe := filepath.Join(dataDir, "plugins", "beam-engine.exe")
	trayExe := filepath.Join(progDir, "beam.exe")

	onProgress(10, "Checking Beam server manifest…")
	manifest, err := fetchManifest(cl, beamURL, code, token)
	if err != nil {
		return nil, err
	}
	agentEntry, ok := manifest.Agent["windows-amd64"]
	if !ok || agentEntry.File == "" {
		return nil, errors.New("Beam server has no Windows agent binary available.")
	}

	onProgress(22, "Stopping existing Beam processes…")
	_, _ = runHiddenPS(`
$ErrorActionPreference = 'SilentlyContinue'
Stop-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Agent'
Stop-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Tray'
Get-Process beam-agent, beam-engine, beam, beam-tray | Stop-Process -Force
Start-Sleep -Milliseconds 400
`)

	onProgress(32, "Preparing secure Beam folder…")
	if err := os.MkdirAll(filepath.Join(dataDir, "plugins"), 0o700); err != nil {
		return nil, err
	}
	icacls := exec.Command("icacls.exe", dataDir, "/inheritance:r", "/grant:r", "SYSTEM:(OI)(CI)F", "Administrators:(OI)(CI)F")
	icacls.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = icacls.Run()

	fileQuery := ""
	if code != "" {
		fileQuery = "?code=" + url.QueryEscape(code)
	}

	onProgress(45, "Downloading Beam Agent ("+manifest.AgentVersion+")…")
	if err := downloadVerified(cl, beamURL+"/agent/files/"+agentEntry.File+fileQuery, token, agentEntry.SHA256, agentExe); err != nil {
		return nil, fmt.Errorf("Agent download failed: %w", err)
	}

	if engEntry, ok := manifest.Plugins.Engine["windows-amd64"]; ok && engEntry.File != "" {
		onProgress(60, "Downloading Beam Engine…")
		if err := downloadVerified(cl, beamURL+"/agent/files/"+engEntry.File+fileQuery, token, engEntry.SHA256, engineExe); err != nil {
			return nil, fmt.Errorf("Beam Engine download failed: %w", err)
		}
	}

	owner := ""
	if !upgrading {
		onProgress(72, "Linking this PC to your Beam account…")
		cmd := exec.Command(agentExe, "install", "-dir", dataDir, "-url", beamURL, "-code", code)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		out, err := cmd.CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("Enrollment failed: %s", msg)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		var reg struct {
			Owner string `json:"owner"`
		}
		_ = json.Unmarshal([]byte(lines[len(lines)-1]), &reg)
		owner = reg.Owner
	} else {
		owner = existing.Owner
	}

	onProgress(82, "Installing Beam tray app & Start Menu shortcut…")
	if err := copyFileFresh(agentExe, trayExe); err != nil {
		return nil, fmt.Errorf("Could not install tray binary: %w", err)
	}
	patchFilePEWindowsGUI(trayExe)
	icReset := exec.Command("icacls.exe", trayExe, "/reset")
	icReset.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = icReset.Run()

	onProgress(90, "Configuring firewall, background tasks & uninstaller…")
	ver := manifest.AgentVersion
	if ver == "" {
		ver = "0.5.1"
	}
	psSetup := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$dataDir = '%s'
$agentExe = '%s'
$engineExe = '%s'
$trayDir = '%s'
$trayExe = '%s'
$ver = '%s'

# Firewall: Beam Engine WebRTC UDP; clean up legacy Moonlight rule if present.
Get-NetFirewallRule -DisplayName 'Beam (Moonlight Web video)' -ErrorAction SilentlyContinue | Remove-NetFirewallRule
Get-NetFirewallRule -DisplayName 'Beam (Engine WebRTC)' -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName 'Beam (Engine WebRTC)' -Direction Inbound -Action Allow -Protocol UDP -Program $engineExe -ErrorAction SilentlyContinue | Out-Null

# Background Agent task (SYSTEM, starts at boot).
$action = New-ScheduledTaskAction -Execute $agentExe -Argument ('run -dir "' + $dataDir + '"') -WorkingDirectory $dataDir
$trigger = New-ScheduledTaskTrigger -AtStartup
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew
$principal = New-ScheduledTaskPrincipal -UserId 'NT AUTHORITY\SYSTEM' -LogonType ServiceAccount -RunLevel Highest
Register-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Agent' -Action $action -Trigger $trigger -Settings $settings -Principal $principal -Force | Out-Null

# Interactive System Tray task (Users, starts at logon).
$tAction = New-ScheduledTaskAction -Execute $trayExe -Argument 'tray' -WorkingDirectory $trayDir
$tTrigger = New-ScheduledTaskTrigger -AtLogOn
$tSettings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew
$tPrincipal = New-ScheduledTaskPrincipal -GroupId 'S-1-5-32-545' -RunLevel Limited
Register-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Tray' -Action $tAction -Trigger $tTrigger -Settings $tSettings -Principal $tPrincipal -Force | Out-Null

# Start Menu shortcut.
$ws = New-Object -ComObject WScript.Shell
$lnk = $ws.CreateShortcut("$env:ProgramData\Microsoft\Windows\Start Menu\Programs\Beam.lnk")
$lnk.TargetPath = $trayExe
$lnk.Arguments = 'tray'
$lnk.WorkingDirectory = $trayDir
$lnk.Description = 'Beam Remote Desktop'
$lnk.Save()

# Add or Remove Programs entry.
$regPath = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Beam'
New-Item -Path $regPath -Force | Out-Null
Set-ItemProperty -Path $regPath -Name 'DisplayName' -Value 'Beam'
Set-ItemProperty -Path $regPath -Name 'DisplayVersion' -Value $ver
Set-ItemProperty -Path $regPath -Name 'Publisher' -Value 'Beam'
Set-ItemProperty -Path $regPath -Name 'InstallLocation' -Value $trayDir
Set-ItemProperty -Path $regPath -Name 'UninstallString' -Value ('"' + $trayExe + '" uninstall')
Set-ItemProperty -Path $regPath -Name 'NoModify' -Value 1 -Type DWord
Set-ItemProperty -Path $regPath -Name 'NoRepair' -Value 1 -Type DWord

Start-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Agent'
Start-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Tray' -ErrorAction SilentlyContinue
`,
		strings.ReplaceAll(dataDir, `'`, `''`),
		strings.ReplaceAll(agentExe, `'`, `''`),
		strings.ReplaceAll(engineExe, `'`, `''`),
		strings.ReplaceAll(progDir, `'`, `''`),
		strings.ReplaceAll(trayExe, `'`, `''`),
		strings.ReplaceAll(ver, `'`, `''`),
	)
	if out, err := runHiddenPS(psSetup); err != nil {
		return nil, fmt.Errorf("Windows task setup failed: %s", out)
	}

	onProgress(100, "Beam is running!")
	return &installResult{
		BeamURL:  beamURL,
		Owner:    owner,
		Version:  ver,
		Upgraded: upgrading,
	}, nil
}
