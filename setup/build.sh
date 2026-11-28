#!/bin/sh
# Builds "Beam Setup.cmd": a double-clickable wrapper around setup-windows.ps1 (asks for admin rights, then runs it).
set -e
cd "$(dirname "$0")"
mkdir -p ../hub/files
out="../hub/files/Beam Setup.cmd"
{
  printf '<# : Beam Setup for Windows (batch part; PowerShell sees this as a comment)\r\n'
  printf '@echo off\r\n'
  printf 'set "BEAM_SETUP_FILE=%%~f0"\r\n'
  printf 'net session >nul 2>&1 || (powershell -NoProfile -Command "Start-Process -FilePath $env:BEAM_SETUP_FILE -Verb RunAs" & exit /b)\r\n'
  printf 'powershell -NoProfile -ExecutionPolicy Bypass -Command "iex ([IO.File]::ReadAllText($env:BEAM_SETUP_FILE))"\r\n'
  printf 'exit /b %%errorlevel%%\r\n'
  printf '#>\r\n'
  sed 's/$/\r/' setup-windows.ps1
} > "$out"
echo "built $out"
ps5out="../hub/files/Beam PS5 Setup.cmd"
{
  printf '<# : Beam PS5 Setup for Windows (batch part; PowerShell sees this as a comment)\r\n'
  printf '@echo off\r\n'
  printf 'set "BEAM_SETUP_FILE=%%~f0"\r\n'
  printf 'net session >nul 2>&1 || (powershell -NoProfile -Command "Start-Process -FilePath $env:BEAM_SETUP_FILE -Verb RunAs" & exit /b)\r\n'
  printf 'powershell -NoProfile -ExecutionPolicy Bypass -Command "iex ([IO.File]::ReadAllText($env:BEAM_SETUP_FILE))"\r\n'
  printf 'exit /b %%errorlevel%%\r\n'
  printf '#>\r\n'
  sed 's/$/\r/' setup-ps5-windows.ps1
} > "$ps5out"
echo "built $ps5out"
cp install-linux.sh ../hub/files/install-linux.sh
echo "copied ../hub/files/install-linux.sh"
