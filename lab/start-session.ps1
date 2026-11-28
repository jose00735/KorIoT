<#
.SYNOPSIS
  Start a KorIoT capture session: tagger, mitmproxy recorder and Frida, each in its own window.

.EXAMPLE
  .\lab\start-session.ps1 -Name vta-bulb -Package com.smart.vta
  .\lab\start-session.ps1 -Name vta-bulb -Package com.smart.vta -Mode regular   # HTTP(S) only, no WireGuard

  When you are done, close the three windows and run:
  python lab\tools\build_report.py lab\captures\<date>-vta-bulb --app com.smart.vta
#>
param(
  [Parameter(Mandatory = $true)][string]$Name,
  [Parameter(Mandatory = $true)][string]$Package,
  [ValidateSet("wireguard", "regular")][string]$Mode = "wireguard",
  [switch]$NoFrida,
  [switch]$Bluetooth,           # also start the Bumble bridge (USB dongle on WinUSB); then: labctl.py start --bt
  [string]$Usb = "usb:0"
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root
$session = "lab\captures\$(Get-Date -Format yyyy-MM-dd)-$Name"
New-Item -ItemType Directory -Force -Path $session | Out-Null

function Open-Window([string]$title, [string]$command) {
  Start-Process powershell -ArgumentList "-NoExit", "-Command",
    "`$host.UI.RawUI.WindowTitle='$title'; Set-Location '$root'; $command"
}

Open-Window "KorIoT tagger" "python lab\tools\tagger.py --session $session"

if ($Mode -eq "wireguard") {
  Open-Window "KorIoT mitmproxy" "mitmdump --mode wireguard -s lab\mitm\koriot_recorder.py --set koriot_session=$session"
} else {
  Open-Window "KorIoT mitmproxy" "mitmdump --mode regular --listen-port 8080 -s lab\mitm\koriot_recorder.py --set koriot_session=$session"
  Write-Host "Regular mode: start the emulator with  python lab\labctl.py start --proxy 127.0.0.1:8080"
}

if ($Bluetooth) {
  Open-Window "KorIoT Bluetooth bridge" "python lab\labctl.py bt-bridge --usb $Usb --session $session"
  Write-Host "Bluetooth bridge started. Boot the emulator with:  python lab\labctl.py start --bt"
}

if (-not $NoFrida) {
  Start-Sleep -Seconds 3
  Open-Window "KorIoT Frida" "python lab\frida\run_frida.py --package $Package --session $session"
}

Start-Sleep -Seconds 2
Start-Process "http://127.0.0.1:8765"
Write-Host ""
Write-Host "Session: $session"
Write-Host "1. WireGuard mode: scan the QR in the mitmproxy window with the emulator's WireGuard app, enable the tunnel."
Write-Host "2. In the tagger page, pick the device kind and label, click an action, then do it in the app."
Write-Host "3. Finish with:  python lab\tools\build_report.py $session --app $Package"
