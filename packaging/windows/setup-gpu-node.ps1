# packaging/windows/setup-gpu-node.ps1
# Prepares a Windows 11 PC with an NVIDIA GPU to run aiagent inside WSL2 (Ubuntu 24.04), reachable over SSH on the
# home network, so another machine can install aiagent and GPU workloads (for example Kokoro) in it.
#
# Run in an elevated PowerShell (Run as administrator):
#   Set-ExecutionPolicy -Scope Process Bypass -Force
#   .\setup-gpu-node.ps1 -PublicKey "ssh-ed25519 AAAA... aiagent-mac-to-win-gpu-node" -LanCidr 192.168.1.0/24
#
# What it does, in order (it stops and says what to do when a reboot is needed; run it again afterwards):
#   1. checks admin rights and `nvidia-smi` (the Windows driver provides the GPU to WSL; do not install a driver in Linux)
#   2. installs WSL2 and Ubuntu-24.04 if missing
#   3. writes %UserProfile%\.wslconfig (mirrored networking so WSL answers on the PC's own LAN address); a backup is kept
#   4. inside Ubuntu: creates user "aiagent" (passwordless sudo, because the installer needs it), enables systemd,
#      installs openssh-server on port 2222 (key login only), stores the public key you pass
#   5. opens Windows Firewall port 2222 for the LAN range only, and allows inbound to WSL through the Hyper-V firewall
# It does NOT install aiagent, Kokoro or anything else: that is done afterwards over SSH.
# Not tested on a real Windows PC by its author: read it before you run it.
param(
  [Parameter(Mandatory = $true)][string]$PublicKey,
  [string]$LanCidr = "192.168.1.0/24",
  [string]$Distro = "Ubuntu-24.04",
  [int]$SshPort = 2222,
  [string]$MemoryGB = "24"
)
$ErrorActionPreference = "Stop"
function Say($m) { Write-Host "[setup] $m" -ForegroundColor Cyan }
# wsl.exe writes its messages to stderr and exits non-zero when WSL is missing; with ErrorActionPreference=Stop that
# would abort the script, so every call goes through this helper and the caller reads $LASTEXITCODE.
function Wsl {
  $old = $ErrorActionPreference; $ErrorActionPreference = "Continue"
  try { & wsl.exe @args 2>&1 | ForEach-Object { "$_" } } finally { $ErrorActionPreference = $old }
}

if (-not ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
  throw "Run this in an elevated PowerShell (Run as administrator)."
}
if ($PublicKey -notmatch '^(ssh-ed25519|ssh-rsa|ecdsa-sha2-\S+) \S+') { throw "PublicKey does not look like an SSH public key." }

Say "1/5 NVIDIA driver on Windows"
$smi = Get-Command nvidia-smi -ErrorAction SilentlyContinue
if (-not $smi) { throw "nvidia-smi not found. Install the current NVIDIA driver for the RTX 5070 on Windows first, then run this again." }
& nvidia-smi --query-gpu=name,memory.total,driver_version --format=csv,noheader

Say "2/5 WSL2 and $Distro"
$list = (Wsl -l -q) -join "`n" -replace "`0", ""
$installed = ($LASTEXITCODE -eq 0) -and ($list -match [regex]::Escape($Distro))
if (-not $installed) {
  Say "WSL or $Distro is missing: installing (this downloads about 1 GB)"
  Wsl --install -d $Distro --no-launch | Write-Host
  Say "Done. Reboot Windows now (if it asked to), open PowerShell as administrator again, go to this folder and run the same command again."
  exit 0
}
Wsl --update | Out-Null
Wsl --set-default-version 2 | Out-Null

Say "3/5 .wslconfig (mirrored networking)"
$cfg = Join-Path $env:UserProfile ".wslconfig"
if (Test-Path $cfg) { Copy-Item $cfg "$cfg.bak-$(Get-Date -Format yyyyMMddHHmmss)" }
@"
[wsl2]
networkingMode=mirrored
memory=${MemoryGB}GB
firewall=true
vmIdleTimeout=-1

[experimental]
hostAddressLoopback=true
"@ | Set-Content -Encoding ascii $cfg
Wsl --shutdown | Out-Null

Say "4/5 inside $Distro"
$inner = @"
set -e
id aiagent >/dev/null 2>&1 || useradd -m -s /bin/bash -G sudo aiagent
echo 'aiagent ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/aiagent && chmod 440 /etc/sudoers.d/aiagent
printf '[boot]\nsystemd=true\n' > /etc/wsl.conf
export DEBIAN_FRONTEND=noninteractive
apt-get update -y && apt-get install -y openssh-server curl ca-certificates tmux git
mkdir -p /etc/ssh/sshd_config.d
printf 'Port $SshPort\nPasswordAuthentication no\nPermitRootLogin no\nAllowUsers aiagent\n' > /etc/ssh/sshd_config.d/aiagent.conf
install -d -m 700 -o aiagent -g aiagent /home/aiagent/.ssh
printf '%s\n' '$PublicKey' > /home/aiagent/.ssh/authorized_keys
chown aiagent:aiagent /home/aiagent/.ssh/authorized_keys && chmod 600 /home/aiagent/.ssh/authorized_keys
systemctl enable ssh
"@
$inner = $inner -replace "`r", ""
# Hand the script over as base64: piping text to a native command adds CRLF on Windows PowerShell and bash then
# sees "ssh\r" (this broke "systemctl enable ssh" once).
$b64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($inner))
$ErrorActionPreference = "Continue"
& wsl.exe -d $Distro -u root -- bash -c "echo $b64 | base64 -d | bash" 2>&1 | ForEach-Object { "$_" } | Write-Host
if ($LASTEXITCODE -ne 0) { throw "Setting up $Distro failed (exit $LASTEXITCODE). Read the lines above." }
$ErrorActionPreference = "Stop"
Wsl --shutdown | Out-Null
Start-Sleep -Seconds 3
Wsl -d $Distro -u root -- systemctl restart ssh | Out-Null

Say "5/5 Windows Firewall (LAN only)"
Get-NetFirewallRule -DisplayName "aiagent WSL ssh" -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName "aiagent WSL ssh" -Direction Inbound -Protocol TCP -LocalPort $SshPort -RemoteAddress $LanCidr -Action Allow | Out-Null
try {
  Set-NetFirewallHyperVVMSetting -Name '{40E0AC32-46A5-438A-A0B2-2B479E8F2E90}' -DefaultInboundAction Allow
} catch { Write-Warning "Could not set the Hyper-V firewall default (older Windows build?): $_" }

Say "6/6 keep WSL running (sshd dies when the WSL VM stops)"
$taskName = "aiagent WSL keepalive"
Unregister-ScheduledTask -TaskName $taskName -Confirm:$false -ErrorAction SilentlyContinue
$act = New-ScheduledTaskAction -Execute "wsl.exe" -Argument "-d $Distro -u root -- sleep infinity"
# WSL distros belong to a Windows user: the keepalive must run as the user who owns the distro, not as SYSTEM
# (SYSTEM has no Ubuntu and the task would silently do nothing). It starts when that user logs on.
$me = "$env:UserDomain\$env:UserName"
$trg = New-ScheduledTaskTrigger -AtLogOn -User $me
$set = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 5 -RestartInterval (New-TimeSpan -Minutes 1)
$prin = New-ScheduledTaskPrincipal -UserId $me -LogonType Interactive -RunLevel Limited
Register-ScheduledTask -TaskName $taskName -Action $act -Trigger $trg -Settings $set -Principal $prin | Out-Null
Start-ScheduledTask -TaskName $taskName
Start-Sleep -Seconds 8
Say "Windows must stay logged in (or sign in once after a reboot) for the keepalive to start; the PC can be locked."
Say "Done. From the other machine: ssh -i <key> -p $SshPort aiagent@<this PC's LAN address>"
Say "GPU check inside WSL: wsl -d $Distro -u aiagent -- nvidia-smi"
