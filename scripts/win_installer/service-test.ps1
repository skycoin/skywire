# Tests the Windows service on a throwaway machine, used by the CI only:
# service-test.ps1 <released.msi> <new.msi> <new.msi built again>
$ErrorActionPreference = "Stop"
if ($env:CI -ne "true") { throw "this changes the system, run it in the CI" }
$released, $new, $again = $args
$conf = "$env:ProgramData\Skywire\skywire.conf"
$log = "$env:ProgramData\Skywire\autoconfig-install.log"
$dir = "C:\Program Files\Skywire"

function Step($text) { Write-Host "`n== $text" }
function Check($condition, $text) { if (-not $condition) { throw "FAILED: $text" }; Write-Host "ok: $text" }
function Msi($line) {
    $p = Start-Process msiexec.exe -ArgumentList "$line /qn /norestart /l*v C:\msi.log" -Wait -PassThru
    if ($p.ExitCode -ne 0) { Get-Content C:\msi.log -Tail 60; throw "msiexec $line gave $($p.ExitCode)" }
}
# An error message on stderr must not end this script.
function Sky { $ErrorActionPreference = "Continue"; $out = & "$dir\skywire.exe" @args 2>&1 | Out-String; $script:code = $LASTEXITCODE; Write-Host "> skywire $args`n$out($code)"; $out }
function State { (Get-Service skywire).Status.ToString() }
function StartType { (Get-CimInstance Win32_Service -Filter "Name='skywire'").StartMode }
function Visors { ,@(Get-CimInstance Win32_Process -Filter "Name='skywire.exe'" | Where-Object { $_.CommandLine -match " visor " -and $_.CommandLine -notmatch "systray-only" }) }
function Trays { ,@(Get-CimInstance Win32_Process -Filter "Name='skywire.exe'" | Where-Object { $_.CommandLine -match "systray-only" }) }
function Windows($id) { (Get-Process -Id $id).MainWindowHandle -ne 0 }
function TrayAtLogin { (Get-ItemProperty HKLM:\Software\Microsoft\Windows\CurrentVersion\Run -ErrorAction SilentlyContinue).SkywireTray }
function Denied { (Get-Content "$dir\skywire-config.json" -Raw | ConvertFrom-Json).transport.network.deny -join "," }
function Key { (Get-Content "$dir\skywire-config.json" -Raw | ConvertFrom-Json).pk }
function Page {
    foreach ($i in 1..60) {
        try { if ((Invoke-WebRequest http://127.0.0.1:8000 -UseBasicParsing -TimeoutSec 5).StatusCode -eq 200) { return $true } } catch { }
        Start-Sleep 2
    }
    $false
}
# Nobody but the system and the administrators may change what the service runs and reads.
function Closed($folder) {
    $write = [Security.AccessControl.FileSystemRights]"Write,Delete,DeleteSubdirectoriesAndFiles,ChangePermissions,TakeOwnership"
    foreach ($item in @(Get-Item $folder) + @(Get-ChildItem $folder -Recurse -Force)) {
        $acl = Get-Acl -LiteralPath $item.FullName
        $sids = @($acl.GetOwner([Security.Principal.SecurityIdentifier]).Value)
        $sids += $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier]) |
            Where-Object { $_.AccessControlType -eq "Allow" -and ($_.FileSystemRights -band $write) } | ForEach-Object { $_.IdentityReference.Value }
        $open = $sids | Where-Object { $_ -notin "S-1-5-18", "S-1-5-32-544" }
        if ($open) { throw "FAILED: $($item.FullName) is open for $open" }
    }
    Write-Host "ok: $folder is closed"
}

# autoconfig-test.ps1 runs before this in the CI and leaves a service and its folders.
if (Get-Service skywire -ErrorAction SilentlyContinue) { Stop-Service skywire; sc.exe delete skywire | Out-Null }
Get-Process skywire -ErrorAction SilentlyContinue | Stop-Process -Force; Start-Sleep 2
Remove-Item $dir, "$env:ProgramData\Skywire" -Recurse -Force -ErrorAction SilentlyContinue
if (Test-Path "$env:ProgramData\Skywire") { throw "the machine is not clean" }

Add-Type -AssemblyName System.Web
$password = [Web.Security.Membership]::GeneratePassword(20, 4) + "aA1!"
$secure = ConvertTo-SecureString $password -AsPlainText -Force
New-LocalUser tester -Password $secure | Out-Null
Add-LocalGroupMember -SID S-1-5-32-545 -Member tester -ErrorAction SilentlyContinue
$tester = New-Object Management.Automation.PSCredential("$env:COMPUTERNAME\tester", $secure)
New-Item -ItemType Directory C:\t -Force | Out-Null
icacls C:\t /grant "*S-1-5-32-545:(OI)(CI)M" | Out-Null
# An administrator like those of a home computer. A click runs without administrator rights
# and skywire.bat asks for them. The CI machines say yes to that without a window.
New-LocalUser boss -Password $secure | Out-Null
Add-LocalGroupMember -SID S-1-5-32-544 -Member boss
$boss = New-Object Management.Automation.PSCredential("$env:COMPUTERNAME\boss", $secure)
function Icon {
    Start-Process cmd.exe -ArgumentList "/c `"$dir\skywire.bat`"" -Credential $boss -WorkingDirectory C:\t -LoadUserProfile
    Start-Sleep 10
}
# The tray needs the desktop, and that belongs to the account of the CI machine. runas takes
# the administrator rights from that account.
Set-Content C:\t\icon.cmd "@start `"`" `"$dir\skywirew.exe`" icon"
function IconDesktop { runas.exe /trustlevel:0x20000 "cmd /c C:\t\icon.cmd" | Out-Null; Start-Sleep 15 }
# The tray icon alone, as at login, in the session of the account of the CI machine.
Set-Content C:\t\tray.cmd "@start `"`" `"$dir\skywirew.exe`" visor --systray-only"
function TraysClose { $open = Trays; foreach ($tray in $open) { Stop-Process -Id $tray.ProcessId -Force }; Start-Sleep 2; Check ((Trays).Count -eq 0) "no tray icon is open" }
function TrayOpen {
    TraysClose
    runas.exe /trustlevel:0x20000 "cmd /c C:\t\tray.cmd" | Out-Null; Start-Sleep 15
    Check ((Trays).Count -eq 1 -and (Trays)[0].SessionId -ne 0) "a user has one tray icon"
    (Trays)[0]
}
function TrayBack($old, $text) {
    foreach ($i in 1..30) { if ((Trays).Count) { break }; Start-Sleep 1 }
    Start-Sleep 5 # a second icon, or one that cannot run there, would show by now
    $trays = Trays
    foreach ($tray in $trays) { Write-Host "tray $($tray.ProcessId) session $($tray.SessionId) user $((Invoke-CimMethod -InputObject $tray -MethodName GetOwner).User)" }
    Check ($trays.Count -eq 1) "$text, one tray icon is open"
    Check ($trays[0].SessionId -eq $old.SessionId) "in the session of before"
    Check ((Invoke-CimMethod -InputObject $trays[0] -MethodName GetOwner).User -eq $env:USERNAME) "as the user of that session"
    Check (-not (Windows $trays[0].ProcessId)) "without a window"
}
# Runs install.cmd as the service does, and returns the exit code of the installer.
function PageUpdate($msi) {
    New-Item -ItemType Directory "$dir\update" -Force | Out-Null
    Remove-Item "$dir\update\result.txt" -ErrorAction SilentlyContinue
    Copy-Item $msi "$dir\update\skywire-installer.msi"
    Copy-Item "$PSScriptRoot\..\..\pkg\winupdate\install.cmd" "$dir\update\install.cmd"
    schtasks /create /tn update /ru SYSTEM /sc once /st 00:00 /f /tr "cmd /c set SKYWIRE_SERVICE=skywire&call \`"$dir\update\install.cmd\`"" | Out-Null
    schtasks /run /tn update | Out-Null
    foreach ($i in 1..60) { if (Test-Path "$dir\update\result.txt") { break }; Start-Sleep 3 }
    Start-Sleep 5
    (Get-Content "$dir\update\result.txt").Trim()
}
# Runs one line of cmd as a user without rights and returns what it printed.
function AsTester($line) {
    Set-Content C:\t\run.cmd "@echo off`r`n$line`r`necho exit %errorlevel%"
    # -Wait would wait for the service of the user too, which the line can start.
    $p = Start-Process cmd.exe -ArgumentList "/c C:\t\run.cmd" -Credential $tester -WorkingDirectory C:\t -LoadUserProfile -PassThru -RedirectStandardOutput C:\t\out.txt -RedirectStandardError C:\t\err.txt
    $p.WaitForExit()
    $out = (Get-Content C:\t\out.txt, C:\t\err.txt -Raw) -join ""
    Write-Host "tester> $line`n$out"
    $out
}

try {
    Step "a skywire.conf that a normal user wrote before the first install is not used"
    AsTester "mkdir C:\ProgramData\Skywire & echo PKGENV=true> $conf" | Out-Null
    Check (Test-Path $conf) "the user can write there"
    Msi "/i $new"
    Check (Test-Path "$conf.not-used-*") "it was put aside"
    Check ((State) -eq "Stopped" -and (StartType) -eq "Manual") "a new install does not start the service, nor at boot"
    Check (-not (TrayAtLogin)) "and shows no tray icon at login"
    foreach ($link in Get-ChildItem "$env:PUBLIC\Desktop", "$env:ProgramData\Microsoft\Windows\Start Menu", "$env:USERPROFILE\Desktop", "$env:APPDATA\Microsoft\Windows\Start Menu" -Recurse -Filter Skywire.lnk -ErrorAction SilentlyContinue) {
        $to = (New-Object -ComObject WScript.Shell).CreateShortcut($link.FullName); $links++
        Check ($to.TargetPath -like "*\skywirew.exe" -and $to.Arguments -eq "icon") "$($link.FullName) opens no console"
    }
    Check ($links -ge 1) "there is an icon"
    Msi "/x $new"
    Check (-not (Get-Service skywire -ErrorAction SilentlyContinue)) "an uninstall removes the service"
    Remove-Item $dir, "$env:ProgramData\Skywire" -Recurse -Force

    Step "update from the release while the icon runs the visor"
    Start-Process cmd.exe -ArgumentList "/c fltmc >nul 2>&1 && echo full> C:\t\boss.txt || echo filtered> C:\t\boss.txt" -Credential $boss -WorkingDirectory C:\t -LoadUserProfile
    Start-Sleep 10
    Check ((Get-Content C:\t\boss.txt).Trim() -eq "filtered") "a click of an administrator has no administrator rights"
    Msi "/i $released"
    Add-Content $conf "# kept"
    $key = Key
    Icon
    Check (Page) "the released version answers"
    Sky cli visor network set --deny icontest0* | Out-Null
    Msi "/i $new"
    Check ((Visors).Count -eq 0) "the update closed the visor of the icon"
    Check ((State) -eq "Stopped" -and (StartType) -eq "Manual") "the service is registered and off"
    Check ((Key) -eq $key) "the key is the same"
    Check (Select-String -Path $conf -Pattern "# kept" -Quiet) "the settings are the same"
    Closed $dir
    Closed "$env:ProgramData\Skywire"

    Step "the icon without the service, as before"
    Icon
    Check (Page) "the page answers"
    Check ((Visors)[0].CommandLine -match "--browser") "the visor opens the page when it is ready"
    Check ((Key) -eq $key -and (Denied) -eq "icontest0*") "with the key and the settings from before the update"
    Sky cli visor network set --deny icontest1* | Out-Null
    Check ((Denied) -eq "icontest1*") "it saves a setting"
    Start-Service skywire
    Start-Sleep 5
    Check ((Get-NetTCPConnection -LocalPort 8000 -State Listen).OwningProcess -ne (Get-CimInstance Win32_Service -Filter "Name='skywire'").ProcessId) "the service waits for the visor of the icon"
    Sky cli halt | Out-Null
    Start-Sleep 10
    Check (Page) "the service takes over when that is closed"
    Check ((Get-NetTCPConnection -LocalPort 8000 -State Listen).OwningProcess -contains (Get-CimInstance Win32_Service -Filter "Name='skywire'").ProcessId) "it is the service"
    Sky service stop | Out-Null
    Check ($code -eq 0 -and (State) -eq "Stopped" -and (Visors).Count -eq 0) "skywire service stop"

    Step "a normal user"
    Check ((AsTester "`"$dir\skywire.exe`" service status") -match "stopped, does not start at boot") "can see the status"
    foreach ($verb in "start", "stop", "restart", "enable", "disable") {
        $out = AsTester "`"$dir\skywire.exe`" service $verb"
        Check ($out -match "administrator rights" -and $out -match "skywire service $verb" -and $out -match "exit 1") "$verb is refused"
    }
    Check ((AsTester "sc.exe start skywire") -match "exit 5") "sc.exe start is refused"
    foreach ($file in "$dir\skywire.exe", "$dir\skywire-config.json", "$dir\new.dll", "$dir\local\new.txt", $conf, "$env:ProgramData\Skywire\new.txt") {
        AsTester "(echo x>> `"$file`") 2>nul && echo WRITTEN" | ForEach-Object { Check ($_ -notmatch "WRITTEN") "cannot write $file" }
    }
    Check ((AsTester "type `"$dir\skywire-config.json`" >nul 2>nul && echo READ") -notmatch "READ") "cannot read the key"

    Step "the service of a normal user"
    $sky = "`"$dir\skywire.exe`" service"
    Check ((AsTester "$sky status --user") -match "stopped, does not start at boot[\s\S]*exit 3") "it is off"
    Check ((AsTester "$sky enable --user") -match "exit 0") "enable --user"
    $run = AsTester "reg query HKCU\Software\Microsoft\Windows\CurrentVersion\Run /v Skywire"
    Check ($run -match "skywirew.exe.* service run") "it starts at login"
    Check ((AsTester "$sky start --user") -match "exit 0" -and (Page)) "start --user, and the page answers"
    $visor = (Visors)[0]
    Check ((Invoke-CimMethod -InputObject $visor -MethodName GetOwner).User -eq "tester") "the visor runs as the user"
    foreach ($p in Get-CimInstance Win32_Process | Where-Object { $_.CommandLine -match "service run" }) { Check (-not (Windows $p.ProcessId)) "$($p.Name) has no window" }
    Check (-not (Windows $visor.ProcessId)) "the visor has no window"
    Check ((AsTester "$sky status --user") -match "running, starts at boot[\s\S]*exit 0") "status --user"
    Check ((Test-Path C:\Users\tester\skywire-config.json) -and (Test-Path C:\Users\tester\AppData\Local\Skywire\skywire.conf)) "its config is in the folder of the user"
    Check ((Test-Path C:\Users\tester\local) -and -not (Test-Path C:\t\local)) "its data is in the folder of the user"
    $out = AsTester "`"$dir\skywire.exe`" cli vpn start --pk $key --timeout 20"
    Start-Sleep 5
    Check (($out + (Get-Content C:\Users\tester\AppData\Local\Skywire\visor.log -Raw)) -match "VPN client needs administrator rights") "the VPN client says that it needs rights"
    Check (-not (Get-NetAdapter -Name tun0 -ErrorAction SilentlyContinue)) "and makes no adapter"
    Stop-Process -Id $visor.ProcessId -Force; Start-Sleep 30
    Check ((Page) -and (Visors)[0].ProcessId -ne $visor.ProcessId) "it is started again after a crash"
    $id = (Visors)[0].ProcessId
    Check ((AsTester "$sky restart --user") -match "exit 0" -and (Page) -and (Visors)[0].ProcessId -ne $id) "restart --user"
    Check ((AsTester "$sky stop --user") -match "exit 0" -and (Visors).Count -eq 0) "stop --user"
    Check (Select-String -Path C:\Users\tester\AppData\Local\Skywire\visor.log -Pattern "Closing with received signal|Visor closed|Stopping" -Quiet) "with a clean end"
    Set-Content C:\t\login.cmd (($run -split "REG_SZ")[1].Trim() -split "`r?`n")[0]
    AsTester "start `"`" /b cmd /c C:\t\login.cmd" | Out-Null
    Check ((Page) -and (Visors).Count -eq 1) "the line for the login starts it"
    Check (-not (Test-Path C:\t\local)) "with its data in the folder of the user"
    AsTester "$sky stop --user" | Out-Null
    Check ((AsTester "$sky disable --user") -match "exit 0" -and (AsTester "$sky status --user") -match "stopped, does not start at boot") "disable --user"
    Sky service start | Out-Null; Page | Out-Null
    Check ((AsTester "$sky start --user") -match "a visor runs already" -and (Visors).Count -eq 1) "start --user does not start a second visor"
    Sky service stop | Out-Null

    Step "start, stop, enable and disable"
    Sky service enable | Out-Null
    Check ((StartType) -eq "Auto") "skywire service enable"
    Check ((TrayAtLogin) -match "skywirew.exe.* visor --systray-only") "it shows the tray icon at login"
    Sky service start | Out-Null
    Check ($code -eq 0 -and (State) -eq "Running") "skywire service start"
    Check (Page) "the page answers"
    Check ((Sky service status) -match "running, starts at boot" -and $code -eq 0) "skywire service status"
    Check (Test-Path "$dir\local\logs\skywire_service.log") "the log is written"
    # Who can connect to this socket gets a shell of the service.
    $socket = (Get-Content "$dir\skywire-config.json" -Raw | ConvertFrom-Json).pty.cli_address
    $sddl = (& icacls.exe $socket /L | Out-String)
    Write-Host "terminal socket: $sddl"
    Check ($LASTEXITCODE -eq 0 -and $sddl -match "SYSTEM:" -and $sddl -notmatch "Users:|Everyone:|Authenticated") "only administrators can use the terminal of the service"
    # The arm64 machine of the CI shows the first setup of Windows, which allows no tray icons.
    Get-Process WWAHost -ErrorAction SilentlyContinue | Stop-Process -Force; Start-Sleep 5
    IconDesktop
    Check ((Visors).Count -eq 1) "the icon starts no second visor"
    IconDesktop
    Get-CimInstance Win32_Process -Filter "Name='skywire.exe'" | ForEach-Object { Write-Host "$($_.SessionId) $($_.CommandLine)" }
    $trays = Trays
    Check ($trays.Count -eq 1) "two clicks give one tray"
    Check (-not (Windows $trays[0].ProcessId)) "the tray has no window"
    $id = (Visors)[0].ProcessId
    Sky service restart | Out-Null
    Check ((Page) -and (Visors)[0].ProcessId -ne $id) "skywire service restart"
    Start-Sleep 5
    Check (netstat -ano | Select-String "127.0.0.1:3435 +ESTABLISHED +$($trays[0].ProcessId)$") "the tray connects to the new visor"
    Sky autoconfig | Out-Null
    Check ((Page) -and (Visors).Count -eq 1) "skywire autoconfig restarts it"
    Stop-Process -Id (Visors)[0].ProcessId -Force
    Start-Sleep 30
    Check ((State) -eq "Running" -and (Page)) "it is started again after a crash"
    sc.exe stop skywire | Out-Null; (Get-Service skywire).WaitForStatus("Stopped", "00:00:45")
    Check ((Visors).Count -eq 0) "sc.exe stop"
    sc.exe start skywire | Out-Null; (Get-Service skywire).WaitForStatus("Running", "00:00:45")
    Check (Page) "sc.exe start"
    Check ((sc.exe query skywire | Out-String) -match "RUNNING") "sc.exe query"
    $id = (Visors)[0].ProcessId; Restart-Service skywire
    Check ((Page) -and (Visors)[0].ProcessId -ne $id) "Restart-Service"
    Stop-Service skywire; Start-Service skywire
    Check (Page) "Stop-Service and Start-Service"
    sc.exe config skywire start= disabled | Out-Null
    Check ((StartType) -eq "Disabled") "sc.exe config start= disabled"
    sc.exe config skywire start= demand | Out-Null
    Check ((StartType) -eq "Manual") "sc.exe config start= demand"
    sc.exe config skywire start= auto | Out-Null
    Check ((StartType) -eq "Auto") "sc.exe config start= auto"

    Step "the icon starts a stopped service"
    Get-Process skywire -ErrorAction SilentlyContinue | Where-Object { $_.Id -in (Trays).ProcessId } | Stop-Process -Force
    Sky service stop | Out-Null
    # The account of IconDesktop has no administrator rights to ask for.
    Start-Process "$dir\skywirew.exe" -ArgumentList "icon" -Credential $boss -WorkingDirectory C:\t -LoadUserProfile
    $answers = Page
    Get-CimInstance Win32_Process -Filter "Name like 'skywire%'" | ForEach-Object { Write-Host "$($_.SessionId) $($_.CommandLine)" }
    Check $answers "the page answers"
    Check ((State) -eq "Running" -and (Visors).Count -eq 1) "the service runs, and no other visor"

    Step "a normal user starts the VPN client of the service"
    $servers = [regex]::Matches((AsTester "`"$dir\skywire.exe`" cli vpn list"), "\b0[23][0-9a-f]{64}\b") | ForEach-Object Value | Select-Object -Unique -First 6
    $adapter = $null
    foreach ($server in $servers) {
        AsTester "start `"`" /b `"$dir\skywire.exe`" cli vpn start --pk $server --timeout 40 >nul 2>&1" | Out-Null
        foreach ($i in 1..45) { if ($adapter = Get-NetAdapter -Name tun0 -ErrorAction SilentlyContinue) { break }; Start-Sleep 1 }
        AsTester "`"$dir\skywire.exe`" cli vpn stop" | Out-Null
        if ($adapter) { break }
    }
    Get-Content "$dir\local\logs\skywire_service.log" | Select-String "vpn" | Select-Object -Last 25 | ForEach-Object { $_.Line }
    # The servers are on the public network, so a run without an answer is no failure.
    if ($adapter) {
        Write-Host "ok: the service makes the adapter tun0 ($($adapter.InterfaceDescription))"
        Start-Sleep 5
        Check (-not (Get-NetAdapter -Name tun0 -ErrorAction SilentlyContinue)) "and removes it at the stop"
    } else { Write-Host "not tested: no VPN server answered" }

    Step "update while it runs and starts at boot"
    TraysClose
    Msi "/i $again"
    Check ((State) -eq "Running" -and (StartType) -eq "Auto" -and (Page)) "it runs again and still starts at boot"
    Check (TrayAtLogin) "with the tray icon at login"
    Check ((Trays).Count -eq 0) "the tray icon that the user closed stays closed"
    Check ((Key) -eq $key) "the key is the same"

    Step "update while it is stopped, and off at boot"
    Sky service stop | Out-Null
    Sky service disable | Out-Null
    Check ((StartType) -eq "Manual") "skywire service disable"
    Check (-not (TrayAtLogin)) "and no tray icon at login"
    Msi "/i $new"
    Check ((State) -eq "Stopped" -and (StartType) -eq "Manual") "both stay"

    Step "update while the service of a user runs"
    Check ((AsTester "$sky start --user") -match "exit 0" -and (Page)) "it runs"
    Msi "/i $again"; Start-Sleep 25
    Check ((Visors).Count -eq 0 -and (State) -eq "Stopped") "the update stops it"
    Check ((AsTester "$sky start --user") -match "exit 0" -and (Page)) "it starts again"
    AsTester "$sky stop --user" | Out-Null
    Msi "/i $new"

    Step "update while it is disabled"
    sc.exe config skywire start= disabled | Out-Null
    Check ((Sky service start) -match "skywire service enable" -and $code -ne 0) "start names the command that enables it"
    Msi "/i $again"
    Check ((State) -eq "Stopped" -and (StartType) -eq "Disabled") "it stays disabled"

    Step "update from the page of the service"
    Sky service enable | Out-Null; Sky service start | Out-Null
    Check (Page) "the page answers"
    $id = (Visors)[0].ProcessId
    $tray = TrayOpen
    Check ((PageUpdate $new) -eq "0") "the installer worked"
    Check ((State) -eq "Running" -and (Page) -and (Visors).Count -eq 1 -and (Visors)[0].ProcessId -ne $id) "the new version runs"
    Check (-not (Get-Process -Id $tray.ProcessId -ErrorAction SilentlyContinue)) "the update closed the tray icon"
    TrayBack $tray "after the update"

    Step "a failed update from the page"
    Set-Content C:\build\broken.msi "x"
    $tray = (Trays)[0]
    Check ((PageUpdate C:\build\broken.msi) -ne "0") "the installer failed"
    Check ((State) -eq "Running" -and (Page)) "the old version runs"
    TrayBack $tray "after the failure"
    # An update that Windows undoes leaves the same state as this.
    Sky service installer pause | Out-Null
    TraysClose
    Check ((State) -eq "Stopped") "the installer stopped the service"
    Check ((PageUpdate C:\build\broken.msi) -ne "0") "the installer failed"
    Check ((State) -eq "Running" -and (Page)) "the old version runs"
    TrayBack $tray "after the undone update"
    TraysClose
    Sky service restart | Out-Null; Start-Sleep 10
    Check ((Page) -and (Trays).Count -eq 0) "a later start of the service opens no tray icon"

    Step "update by hand with a tray icon"
    $tray = TrayOpen
    Msi "/i $again"
    Check ((State) -eq "Running" -and (Page)) "the service runs again"
    TrayBack $tray "after the update"
    Sky service stop | Out-Null
    $tray = (Trays)[0]
    Msi "/i $new"
    Check ((State) -eq "Stopped") "the service stays stopped"
    TrayBack $tray "after the update of the stopped service"
    TraysClose
    Sky service start | Out-Null
    Check (Page) "the page answers"

    Step "move the running service to another folder"
    New-Item -ItemType Directory "$dir\contacts", "$dir\mail" -Force | Out-Null; Set-Content "$dir\contacts\friend.vcf" "x"
    $dir = if (Test-Path D:\) { "D:\Skywire" } else { "C:\Skywire" }
    Msi "/i $again INSTALLDIR=$dir"
    Check ((State) -eq "Running" -and (StartType) -eq "Auto" -and (Page)) "it runs again"
    Check ((Get-CimInstance Win32_Service -Filter "Name='skywire'").PathName -like "*$dir\skywire.exe*") "from there"
    Check ((TrayAtLogin) -like "*$dir\skywirew.exe*") "the tray icon too"
    Check ((Key) -eq $key) "the key is the same"
    Check ((Test-Path "$dir\contacts\friend.vcf") -and (Test-Path "$dir\mail")) "the address book and the mail came along"
    Closed $dir
    Check ((AsTester "(echo x> $dir\new.dll) 2>nul && echo WRITTEN") -notmatch "WRITTEN") "a normal user cannot write there"

    Step "uninstall"
    Msi "/x $again"
    Check (-not (Get-Service skywire -ErrorAction SilentlyContinue) -and (Visors).Count -eq 0) "the service is gone"
    Check (-not (TrayAtLogin)) "and the tray icon at login"
    Check (Test-Path "$dir\skywire-config.json") "the config stays"

    Step "uploads in the Skywire folder"
    $dir = if (Test-Path D:\) { "D:\Program Files\Skywire" } else { "C:\Other\Skywire" }
    New-Item -ItemType Directory $dir -Force | Out-Null; Set-Content "$dir\.film.mp4.skywire-part" "x"
    Msi "/i $new INSTALLDIR=`"$dir`""
    Check ([bool](Get-Service skywire -ErrorAction SilentlyContinue)) "keep the service"
    Set-Content "$dir\film.mp4" "x"
    Sky service installer register | Out-Null
    Check ($code -eq 0 -and (Get-Service skywire -ErrorAction SilentlyContinue)) "also when they come later"
    Closed $dir
    Msi "/x $new"

    Step "a folder with other files"
    $dir = if (Test-Path D:\) { "D:\Skywire-shared" } else { "C:\Skywire-shared" }
    New-Item -ItemType Directory $dir | Out-Null; Set-Content "$dir\letter.txt" "x"
    $before = (Get-Acl $dir).Sddl
    Msi "/i $new INSTALLDIR=$dir"
    Check (-not (Get-Service skywire -ErrorAction SilentlyContinue)) "gets no service"
    Check ((Get-Acl $dir).Sddl -eq $before) "keeps its access list"
    Check (Select-String -Path $log -Pattern "letter.txt" -Quiet) "the log tells why"
    Msi "/x $new"
    Write-Host "`nall steps work"
} finally {
    if (Test-Path $log) { Write-Host "`n-- autoconfig-install.log"; Select-String -Path $log -Pattern "^service |exit " | ForEach-Object { $_.Line } }
    Get-ChildItem "C:\Program Files\Skywire*\local\logs\skywire_service.log", "D:\Skywire*\local\logs\skywire_service.log" -ErrorAction SilentlyContinue | ForEach-Object { Write-Host "`n-- $_"; Get-Content $_ -Tail 40 }
}
