<# : Beam Setup for Windows (batch part; PowerShell sees this as a comment)
@echo off
set "BEAM_SETUP_FILE=%~f0"
net session >nul 2>&1 || (powershell -NoProfile -Command "Start-Process -FilePath $env:BEAM_SETUP_FILE -Verb RunAs" & exit /b)
powershell -NoProfile -ExecutionPolicy Bypass -Command "iex ([IO.File]::ReadAllText($env:BEAM_SETUP_FILE))"
exit /b %errorlevel%
#>
# Beam Setup for Windows (v2): makes this PC a Beam computer.
#   Sunshine (pinned, hash-checked) + Moonlight Web (pinned, hash-checked) + the Beam agent, all local-only.
#   No open ports, no Tailscale: the agent keeps an outbound connection to Beam; video goes straight to your browser.
# Downloaded from Beam with a one-time code baked in (valid 15 minutes). Run as administrator
# (the "Beam Setup.cmd" wrapper asks for that itself).
#
# Optional variables for unattended runs: $BeamUnattended = $true; $BeamSunshineUser / $BeamSunshinePass (an existing login);
#   $BeamKeepSunshineFirewall = $true (leave Sunshine's own firewall rules as they are)
# Native programs (Sunshine, curl, the agent) may print warnings to stderr; PowerShell 5 would treat those as fatal under
# 'Stop', so the default is 'Continue' and the steps that must not fail say -ErrorAction Stop themselves.
$ErrorActionPreference = 'Continue'
$ProgressPreference = 'SilentlyContinue'
$BeamUrl = '__BEAM_URL__'
$EnrollCode = '__BEAM_ENROLL_CODE__'
$AgentSha256 = '__BEAM_AGENT_SHA256__'
$Pins = @{
    SunshineMsi    = @{ Url = 'https://github.com/LizardByte/Sunshine/releases/download/v2026.914.233613/Sunshine-Windows-AMD64-installer.msi'; Sha256 = '1d7fed8beecd5889dc7ff14cf9f42d6d38f37c3066c13c6c2a5f4e91847e0ccf' }
    MoonlightWebZip = @{ Url = 'https://github.com/MrCreativ3001/moonlight-web-stream/releases/download/v3.0.1/moonlight-web-x86_64-pc-windows-gnu.zip'; Sha256 = '7680f8ebb547f6bf1ba7e2056794bdd10d849685d954167fecdec79f2f240b1f' }
}
$unattended = [bool](Get-Variable BeamUnattended -ValueOnly -ErrorAction SilentlyContinue)
$presetUser = Get-Variable BeamSunshineUser -ValueOnly -ErrorAction SilentlyContinue
$presetPass = Get-Variable BeamSunshinePass -ValueOnly -ErrorAction SilentlyContinue
$keepFirewall = [bool](Get-Variable BeamKeepSunshineFirewall -ValueOnly -ErrorAction SilentlyContinue)

function Title($t) { Write-Host ""; Write-Host "  $t" -ForegroundColor White }
function Ok($t) { Write-Host "  [ok] $t" -ForegroundColor Green }
function Info($t) { Write-Host "       $t" -ForegroundColor Gray }
function Warn($t) { Write-Host "  [!]  $t" -ForegroundColor Yellow }
function Fail($t) { Write-Host "  [x]  $t" -ForegroundColor Red }
function Ask($q, $default = 'y') {
    if ($unattended) { return $default -eq 'y' }
    $hint = if ($default -eq 'y') { '[Y/n]' } else { '[y/N]' }
    $a = Read-Host "  $q $hint"; if (-not $a) { $a = $default }
    return $a -match '^(y|yes)$'
}
function Done($code = 0) { if (-not $unattended) { Write-Host ""; Read-Host "  Press Enter to close" | Out-Null }; exit $code }

Write-Host ""
Write-Host "  Beam Setup" -ForegroundColor Cyan
Write-Host "  Makes this PC available in Beam ($BeamUrl). Takes a few minutes." -ForegroundColor Gray

# ---------- checks ----------
$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) { Fail "This needs administrator rights. Right-click Beam Setup and choose 'Run as administrator'."; Done 1 }
if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64') { Fail "Beam Setup currently supports 64-bit Intel/AMD Windows only."; Done 1 }
$curl = Join-Path $env:SystemRoot 'System32\curl.exe'
if (-not (Test-Path $curl)) { Fail "curl.exe is missing (Windows 10 1803 or later has it). Update Windows and try again."; Done 1 }
if ($EnrollCode -like '__*') { Fail "This copy of Beam Setup has no setup code. Download it from Beam (Add a computer)."; Done 1 }

function Get-Pinned($pin, $name) {
    $file = Join-Path $env:TEMP ("beam-" + [IO.Path]::GetFileName(([Uri]$pin.Url).AbsolutePath))
    Info "Downloading $name..."
    & $curl -fsSL --retry 3 -o $file $pin.Url
    if ($LASTEXITCODE -ne 0) { Fail "Couldn't download $name. Check the internet connection and try again."; Done 1 }
    $h = (Get-FileHash $file -Algorithm SHA256).Hash.ToLower()
    if ($h -ne $pin.Sha256) { Remove-Item $file -ErrorAction SilentlyContinue; Fail "$name didn't match its expected checksum, so it wasn't installed."; Done 1 }
    return $file
}

# ---------- 1. Sunshine ----------
Title "1. Sunshine (captures and encodes the screen)"
$sunDir = Join-Path $env:ProgramFiles 'Sunshine'
$sunExe = Join-Path $sunDir 'sunshine.exe'
if (Test-Path $sunExe) { Ok "Sunshine is already installed." }
else {
    $msi = Get-Pinned $Pins.SunshineMsi 'Sunshine'
    Info "Installing Sunshine..."
    $p = Start-Process msiexec.exe -ArgumentList @('/i', "`"$msi`"", '/qn', '/norestart') -Wait -PassThru
    Remove-Item $msi -ErrorAction SilentlyContinue
    if (-not (Test-Path $sunExe)) { Fail "Sunshine didn't install (installer code $($p.ExitCode))."; Done 1 }
    Ok "Sunshine installed."
}
if (-not (Get-Service SunshineService -ErrorAction SilentlyContinue)) { Fail "The Sunshine service is missing. Reinstall Sunshine, then run Beam Setup again."; Done 1 }
$cfgDir = Join-Path $sunDir 'config'

# Sunshine admin login: Beam Setup needs it once to pair; it isn't stored by Beam.
function Test-SunshineLogin($u, $p) { (& $curl -sk -o NUL -w "%{http_code}" -u "${u}:${p}" https://localhost:47990/api/config 2>$null) -eq '200' }
$stateFile = Join-Path $cfgDir 'sunshine_state.json'
$hasCreds = $false
if (Test-Path $stateFile) { try { $hasCreds = [bool]((Get-Content $stateFile -Raw | ConvertFrom-Json).username) } catch { } }
$sunUser = $presetUser; $sunPass = $presetPass; $newCreds = $false
# Restarting Sunshine makes it revert any display changes from a running/previous stream, which can switch monitors
# off on multi-monitor PCs. So it only restarts when Beam Setup actually changed its config.
$sunshineChanged = $false
if (-not $hasCreds) {
    $sunUser = 'beam'
    $chars = 'abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789'
    $sunPass = -join (1..16 | ForEach-Object { $chars[(Get-Random -Maximum $chars.Length)] })
    & $sunExe --creds $sunUser $sunPass 2>$null | Out-Null
    $newCreds = $true; $sunshineChanged = $true
}

# Name + local-only.
$conf = Join-Path $cfgDir 'sunshine.conf'
if (-not (Test-Path $conf)) { New-Item -ItemType File -Path $conf -Force | Out-Null }
$lines = @(Get-Content $conf -ErrorAction SilentlyContinue)
if (-not ($lines -match '^\s*sunshine_name\s*=')) {
    $lines += "sunshine_name = $env:COMPUTERNAME"
    [IO.File]::WriteAllLines($conf, [string[]]$lines, (New-Object Text.UTF8Encoding $false))
    $sunshineChanged = $true
}
$rules = @(@(Get-NetFirewallApplicationFilter -Program $sunExe -ErrorAction SilentlyContinue | Get-NetFirewallRule -ErrorAction SilentlyContinue) +
    @(Get-NetFirewallRule -DisplayName '*Sunshine*' -ErrorAction SilentlyContinue) | Where-Object { $_ -and $_.Direction -eq 'Inbound' } | Sort-Object Name -Unique)
if ($rules.Count -and -not $keepFirewall -and (Ask "Stop other devices from connecting to Sunshine directly? Beam doesn't need it (recommended)" 'y')) {
    $rules | Disable-NetFirewallRule
    Ok "Sunshine only talks to this PC now (Beam reaches it through the Beam agent)."
}
# Lock Windows when a stream ends, so the lock screen stays a second lock for the next connection.
$appsFile = Join-Path $cfgDir 'apps.json'
try {
    $apps = Get-Content $appsFile -Raw | ConvertFrom-Json
    $desk = $apps.apps | Where-Object name -eq 'Desktop' | Select-Object -First 1
    if ($desk -and -not $desk.'prep-cmd') {
        $desk | Add-Member -NotePropertyName 'prep-cmd' -NotePropertyValue @([pscustomobject]@{ do = ''; undo = 'rundll32.exe user32.dll,LockWorkStation'; elevated = $false }) -Force
        [IO.File]::WriteAllText($appsFile, ($apps | ConvertTo-Json -Depth 10), (New-Object Text.UTF8Encoding $false))
        Ok "Windows locks itself when a stream ends."
        $sunshineChanged = $true
    }
} catch { Warn "Couldn't set lock-on-disconnect: $($_.Exception.Message)" }
if ($sunshineChanged) { Restart-Service SunshineService -Force -ErrorAction Stop }
$deadline = (Get-Date).AddSeconds(45)
do { Start-Sleep 2; $up = (& $curl -sk -o NUL -w "%{http_code}" https://localhost:47990/ 2>$null) -match '^(200|30\d|401)$' } while (-not $up -and (Get-Date) -lt $deadline)
if (-not $up) { Warn "Sunshine is slow to start." }
if (-not $newCreds -and -not ($sunUser -and (Test-SunshineLogin $sunUser $sunPass))) {
    if ($unattended) { Fail "Sunshine already has a login; pass `$BeamSunshineUser/`$BeamSunshinePass."; Done 1 }
    Info "Sunshine already has a login. Type it once so Beam Setup can pair (it isn't saved)."
    for ($i = 0; $i -lt 3; $i++) {
        $sunUser = Read-Host "  Sunshine user name"
        $sp = Read-Host "  Sunshine password" -AsSecureString
        $sunPass = [Runtime.InteropServices.Marshal]::PtrToStringAuto([Runtime.InteropServices.Marshal]::SecureStringToBSTR($sp))
        if (Test-SunshineLogin $sunUser $sunPass) { break }
        Warn "That login didn't work."; $sunUser = $null
    }
    if (-not $sunUser) { Fail "Couldn't sign in to Sunshine. Reset its login (Sunshine's web page or 'sunshine.exe --creds'), then run Beam Setup again."; Done 1 }
}

# ---------- 2. Beam agent + Moonlight Web ----------
Title "2. Beam agent"
$beamDir = Join-Path $env:ProgramData 'Beam'
New-Item -ItemType Directory -Force $beamDir | Out-Null
# Only SYSTEM and administrators may read the agent's key.
& icacls.exe $beamDir /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" | Out-Null
Get-ScheduledTask -TaskPath '\Beam\' -ErrorAction SilentlyContinue | Stop-ScheduledTask -ErrorAction SilentlyContinue
Get-Process beam-agent, web-server -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$beamDir*" } | Stop-Process -Force -ErrorAction SilentlyContinue

$agent = Join-Path $beamDir 'beam-agent.exe'
Info "Downloading the Beam agent..."
& $curl -fsSL --retry 3 -o $agent "$BeamUrl/agent/files/beam-agent.exe?code=$EnrollCode"
if ($LASTEXITCODE -ne 0) { Fail "Couldn't download the Beam agent. This setup file may have expired (15 minutes); download it again from Beam."; Done 1 }
if ($AgentSha256 -notlike '__*' -and (Get-FileHash $agent -Algorithm SHA256).Hash.ToLower() -ne $AgentSha256) { Fail "The Beam agent didn't match its checksum."; Done 1 }

$zip = Get-Pinned $Pins.MoonlightWebZip 'Moonlight Web'
$tmpX = Join-Path $env:TEMP 'beam-mw'
Remove-Item $tmpX -Recurse -Force -ErrorAction SilentlyContinue
Expand-Archive $zip -DestinationPath $tmpX -Force -ErrorAction Stop
$mwDir = Join-Path $beamDir 'moonlight-web'
New-Item -ItemType Directory -Force $mwDir | Out-Null
Copy-Item (Join-Path $tmpX 'package\*') $mwDir -Recurse -Force -ErrorAction Stop
Remove-Item $tmpX, $zip -Recurse -Force -ErrorAction SilentlyContinue
Ok "Moonlight Web is in place (local only)."

Info "Registering this PC with Beam..."
$out = & $agent install -dir $beamDir -url $BeamUrl -code $EnrollCode -name $env:COMPUTERNAME 2>&1
if ($LASTEXITCODE -ne 0) { Fail ("Beam didn't accept this PC: " + ($out -join ' ')); Done 1 }
$reg = ($out | Select-Object -Last 1) | ConvertFrom-Json
Ok "Registered as $env:COMPUTERNAME for $($reg.owner)."

# WebRTC (direct video) needs inbound UDP for Moonlight Web and Beam Engine.
Get-NetFirewallRule -DisplayName 'Beam (Moonlight Web video)' -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName 'Beam (Moonlight Web video)' -Direction Inbound -Action Allow -Protocol UDP -LocalPort 40000-40010 -Program (Join-Path $mwDir 'web-server.exe') -ErrorAction Stop | Out-Null
Get-NetFirewallRule -DisplayName 'Beam (Engine WebRTC)' -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName 'Beam (Engine WebRTC)' -Direction Inbound -Action Allow -Protocol UDP -Program (Join-Path $beamDir 'plugins\beam-engine.exe') -ErrorAction SilentlyContinue | Out-Null

# Background task: starts with Windows, restarts if it stops.
$action = New-ScheduledTaskAction -Execute $agent -Argument "run -dir `"$beamDir`"" -WorkingDirectory $beamDir
$trigger = New-ScheduledTaskTrigger -AtStartup
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) -MultipleInstances IgnoreNew
$principal = New-ScheduledTaskPrincipal -UserId 'S-1-5-18' -LogonType ServiceAccount -RunLevel Highest
Register-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Agent' -Action $action -Trigger $trigger -Settings $settings -Principal $principal -Force -ErrorAction Stop | Out-Null
Start-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Agent'
Ok "The Beam agent runs in the background and starts with Windows."

# System tray app (same unified binary in Program Files, runs in interactive user session).
$trayDir = Join-Path $env:ProgramFiles 'Beam'
New-Item -ItemType Directory -Force $trayDir | Out-Null
$trayExe = Join-Path $trayDir 'beam.exe'
Get-Process beam, beam-tray -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$trayDir*" } | Stop-Process -Force -ErrorAction SilentlyContinue
Copy-Item -Force $agent $trayExe
& icacls.exe $trayExe /reset | Out-Null
if (Test-Path $trayExe) {
    $tAction = New-ScheduledTaskAction -Execute $trayExe -Argument 'tray' -WorkingDirectory $trayDir
    $tTrigger = New-ScheduledTaskTrigger -AtLogOn
    $tSettings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew
    $tPrincipal = New-ScheduledTaskPrincipal -GroupId 'S-1-5-32-545' -RunLevel Limited
    Register-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Tray' -Action $tAction -Trigger $tTrigger -Settings $tSettings -Principal $tPrincipal -Force -ErrorAction SilentlyContinue | Out-Null
    Start-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam Tray' -ErrorAction SilentlyContinue
    Ok "Beam system tray app installed."
}

# ---------- 3. Pair ----------
Title "3. Pairing Sunshine with Moonlight Web (automatic)"
$pairOut = & $agent pair -dir $beamDir -sunshine-user $sunUser -sunshine-pass $sunPass 2>&1
if ($LASTEXITCODE -ne 0) { Fail ("Pairing didn't work: " + ($pairOut -join ' ')); Info "Run Beam Setup again to retry (download a fresh copy from Beam)."; Done 1 }
Ok "Paired."

if ($newCreds) {
    Title "Sunshine's own settings page (https://localhost:47990)"
    Write-Host "         user:     $sunUser" -ForegroundColor White
    Write-Host "         password: $sunPass" -ForegroundColor White
    Info "Keep it in your password manager. Beam doesn't need it."
}
Write-Host ""
Write-Host "  Done. Go back to Beam and confirm $env:COMPUTERNAME." -ForegroundColor Cyan
Done 0
