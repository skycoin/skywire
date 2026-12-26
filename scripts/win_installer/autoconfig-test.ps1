# Runs skywire-autoconfig.bat like the installer does, on a throwaway machine:
# autoconfig-test.ps1 <skywire.exe>. Used by the CI only.
$ErrorActionPreference = "Stop"
if ($env:CI -ne "true") { throw "this changes the system, run it in the CI" }
$dir = "C:\Program Files\Skywire"
$conf = "$env:ProgramData\Skywire\skywire.conf"
$json = "$dir\skywire-config.json"
New-Item -ItemType Directory -Force $dir | Out-Null
Copy-Item $args[0] "$dir\skywire.exe"
Copy-Item "$PSScriptRoot\skywire-autoconfig.bat" $dir
function Run { cmd /c "`"$dir\skywire-autoconfig.bat`""; Get-Content $json -Raw | ConvertFrom-Json }
function Setting($name) { (Select-String -Path $conf -Pattern "^$name=").Line }
try {
    $first = Run
    if ((Setting ISHYPERVISOR) -notmatch "true") { throw "a new install has no hypervisor" }
    if (-not $first.hypervisor.enable) { throw "the hypervisor of a new install is off" }
    if ((Setting VPNSERVER) -notmatch "false") { throw "a new install has the VPN server on" }
    (Get-Content $conf) -replace "^ISHYPERVISOR=.*", "ISHYPERVISOR=false" -replace "^VPNSERVER=.*", "VPNSERVER=true" | Set-Content $conf
    $second = Run
    if ((Setting ISHYPERVISOR) -notmatch "false") { throw "the hypervisor setting was overwritten" }
    if ($second.hypervisor.enable) { throw "the hypervisor is on against the setting" }
    if ((Setting VPNSERVER) -notmatch "true") { throw "the VPN server setting was overwritten" }
    if ($first.pk -ne $second.pk) { throw "the key changed" }
    "the settings of the user stay"
} finally { Get-Content "$env:ProgramData\Skywire\autoconfig-install.log" }
