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
# cmd loses its place in a script with LF line ends or other characters when the
# character set is a multibyte one, so run it with the Chinese one.
foreach ($bat in "skywire.bat", "skywire-autoconfig.bat") {
    $text = [IO.File]::ReadAllText("$PSScriptRoot\$bat")
    if ($text -match "[^\x00-\x7F]") { throw "$bat is not plain ASCII" }
    if ($text -match "(?<!\r)\n") { throw "$bat has LF line ends" }
}
function Run { cmd /c "chcp 936 >nul & call `"$dir\skywire-autoconfig.bat`""; Get-Content $json -Raw | ConvertFrom-Json }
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
    # A file for the user mode, as a failed first setup leaves it.
    (Get-Content $conf) -replace "^PKGENV=.*", "USRENV=true" | Set-Content $conf
    $third = Run
    if ((Setting PKGENV) -notmatch "true") { throw "the file is still for the user mode" }
    if ($first.pk -ne $third.pk) { throw "the key changed after the repair" }
    if (Test-Path "$env:USERPROFILE\skywire-config.json") { throw "a config was written to the user folder" }
    # An install into another folder takes the config, its key and the data along.
    New-Item -ItemType Directory -Force "$dir\local\skychat" | Out-Null
    Set-Content "$dir\local\skychat\kept.txt" "kept"
    $old = $dir
    $dir = "$env:RUNNER_TEMP\Skywire Other"
    $json = "$dir\skywire-config.json"
    New-Item -ItemType Directory -Force $dir | Out-Null
    Copy-Item "$old\skywire.exe", "$old\skywire-autoconfig.bat" $dir
    $moved = Run
    if ($first.pk -ne $moved.pk) { throw "the key changed in the other folder" }
    if ($moved.local_path -ne ($dir -replace "\\", "/") + "/local") { throw "the data folder is $($moved.local_path)" }
    if (-not (Test-Path "$dir\local\skychat\kept.txt")) { throw "the data stayed behind" }
    if (Test-Path "$old\skywire-config.json") { throw "the config is in both folders" }
    "the settings of the user stay"
} finally { Get-Content "$env:ProgramData\Skywire\autoconfig-install.log" }
