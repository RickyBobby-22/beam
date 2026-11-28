<# : Beam PS5 Setup for Windows (batch part; PowerShell sees this as a comment)
@echo off
set "BEAM_SETUP_FILE=%~f0"
net session >nul 2>&1 || (powershell -NoProfile -Command "Start-Process -FilePath $env:BEAM_SETUP_FILE -Verb RunAs" & exit /b)
powershell -NoProfile -ExecutionPolicy Bypass -Command "iex ([IO.File]::ReadAllText($env:BEAM_SETUP_FILE))"
exit /b %errorlevel%
#>
# Beam PS5 Setup Wizard for Windows.
# Built into "Beam PS5 Setup.cmd" by setup/build.sh; beam-hub fills in the URL, one-time code, and SHA-256 hashes.
$ErrorActionPreference = 'Stop'

$BeamUrl   = '__BEAM_URL__'
$Code      = '__BEAM_ENROLL_CODE__'
$AgentSha  = '__BEAM_AGENT_SHA256__'
$BridgeSha = '__BEAM_PS5_BRIDGE_SHA256__'

if ($BeamUrl -match '^__') { throw "Download Beam PS5 Setup from Beam (Add a device -> PlayStation 5)." }

$beamDir = Join-Path $env:ProgramData 'Beam'
$ps5Dir  = Join-Path $beamDir 'ps5'
New-Item -ItemType Directory -Force $ps5Dir | Out-Null
& icacls.exe $ps5Dir /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" | Out-Null

function Get-VerifiedFile($name, $expectedSha, $dst) {
    if ($expectedSha -notmatch '^[0-9a-fA-F]{64}$') {
        throw "Missing or invalid SHA-256 hash for $name. Re-download Beam PS5 Setup from Beam."
    }
    $tmp = "$dst.tmp"
    Write-Host "Downloading $name..." -ForegroundColor Cyan
    Invoke-WebRequest -UseBasicParsing -Uri "$BeamUrl/agent/files/$name?code=$Code" -OutFile $tmp
    $got = (Get-FileHash -Algorithm SHA256 $tmp).Hash.ToLowerInvariant()
    if ($got -ne $expectedSha.ToLowerInvariant()) {
        Remove-Item -Force $tmp -ErrorAction SilentlyContinue
        throw "SHA-256 mismatch for $name (expected $expectedSha, got $got)"
    }
    Move-Item -Force $tmp $dst
}

Get-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam PS5' -ErrorAction SilentlyContinue | Stop-ScheduledTask -ErrorAction SilentlyContinue
Get-Process beam-ps5-bridge -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Get-Process beam-agent -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "*\Beam\ps5\*" } | Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Milliseconds 600

$dstAgent  = Join-Path $ps5Dir 'beam-agent.exe'
$dstBridge = Join-Path $ps5Dir 'beam-ps5-bridge.exe'
Get-VerifiedFile 'beam-agent.exe'      $AgentSha  $dstAgent
Get-VerifiedFile 'beam-ps5-bridge.exe' $BridgeSha $dstBridge

if (-not (Test-Path (Join-Path $ps5Dir 'ps5.json'))) {
    Write-Host ""
    Write-Host "=== Pair PlayStation 5 ===" -ForegroundColor Yellow
    Write-Host "  1) Import existing pairing from chiaki-ng (if installed on this PC)"
    Write-Host "  2) Pair directly with PS5 (IP + PSN Account ID + 8-digit PIN)"
    $choice = Read-Host "Choose 1 or 2"
    if ($choice -eq '1') {
        & $dstBridge import-chiaki -dir $ps5Dir
        if ($LASTEXITCODE -ne 0) { throw "import-chiaki failed. Try option 2 to pair directly." }
    } else {
        Write-Host "Scanning local network for a PS5..." -ForegroundColor Cyan
        $probeJson = & $dstBridge probe 2>$null | Out-String
        $autoIP = ''
        try {
            $pr = $probeJson | ConvertFrom-Json
            if ($pr.found -and $pr.result.host) { $autoIP = $pr.result.host }
        } catch {}
        if ($autoIP) {
            $hostIP = Read-Host "PS5 IP address [press Enter for $autoIP]"
            if (-not $hostIP) { $hostIP = $autoIP }
        } else {
            $hostIP = Read-Host "PS5 IP address (e.g. 192.168.1.50)"
        }
        Write-Host "On your PS5: Settings -> System -> Remote Play -> Link Device to get an 8-digit PIN." -ForegroundColor Gray
        $accID = Read-Host "PSN Account ID (base64, 12 chars ending in ==)"
        $pin   = Read-Host "8-digit Remote Play PIN"
        & $dstBridge pair -dir $ps5Dir -host $hostIP -account-id $accID -pin $pin
        if ($LASTEXITCODE -ne 0) { throw "Direct PS5 pairing failed." }
    }
}

if (-not (Test-Path (Join-Path $ps5Dir 'agent.json'))) {
    $name = Read-Host "Name for this console in Beam [PlayStation 5]"
    if (-not $name) { $name = 'PlayStation 5' }
    & $dstAgent install -dir $ps5Dir -url $BeamUrl -code $Code -name $name -kind ps5 -ps5-port 47801
    if ($LASTEXITCODE -ne 0) { throw "beam-agent install failed" }
}

Get-NetFirewallRule -DisplayName 'Beam (PS5 WebRTC bridge)' -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName 'Beam (PS5 WebRTC bridge)' -Direction Inbound -Action Allow -Protocol UDP -Program $dstBridge | Out-Null

$action = New-ScheduledTaskAction -Execute $dstAgent -Argument "run -dir `"$ps5Dir`"" -WorkingDirectory $ps5Dir
$trigger = New-ScheduledTaskTrigger -AtStartup
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) -MultipleInstances IgnoreNew
$principal = New-ScheduledTaskPrincipal -UserId 'S-1-5-18' -LogonType ServiceAccount -RunLevel Highest
Register-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam PS5' -Action $action -Trigger $trigger -Settings $settings -Principal $principal -Force | Out-Null
Start-ScheduledTask -TaskPath '\Beam\' -TaskName 'Beam PS5'

Write-Host ""
Write-Host "Done! Go back to Beam in your browser and confirm your PlayStation 5." -ForegroundColor Green
Read-Host "Press Enter to close"
