
$ErrorActionPreference = "Stop"
$version = $args[0]
$arch = $args[1]
$exe = $args[2] # a skywire.exe beside a skywirew.exe, to use in place of the release
function CleanStage
{
    if (Test-Path ".\archive.zip") { Remove-Item ".\archive.zip" -Recurse -Force}
    if (Test-Path ".\archive") { Remove-Item ".\archive" -Recurse -Force}
    if (Test-Path ".\scripts\win_installer\build") { Remove-Item ".\scripts\win_installer\build" -Recurse -Force}
    if (Test-Path ".\scripts\win_installer\wintun.zip") { Remove-Item ".\scripts\win_installer\wintun.zip" -Recurse -Force}
    if (Test-Path ".\scripts\win_installer\wintun") { Remove-Item ".\scripts\win_installer\wintun" -Recurse -Force}
    if (Test-Path ".\scripts\win_installer\wix.zip") { Remove-Item ".\scripts\win_installer\wix.zip" -Recurse -Force}
    if (Test-Path ".\scripts\win_installer\wix") { Remove-Item ".\scripts\win_installer\wix" -Recurse -Force}
    if (Test-Path ".\scripts\win_installer\UI.wixobj") { Remove-Item ".\scripts\win_installer\UI.wixobj" -Recurse -Force}
    if (Test-Path ".\scripts\win_installer\Product.wixobj") { Remove-Item ".\scripts\win_installer\Product.wixobj" -Recurse -Force}
    if (Test-Path ".\scripts\win_installer\skywire.msi") { Remove-Item ".\scripts\win_installer\skywire.msi" -Recurse -Force}
}

function InstallWix
{
    Set-Location .\scripts\win_installer
    Invoke-WebRequest "https://github.com/wixtoolset/wix3/releases/download/wix3112rtm/wix311-binaries.zip" -OutFile wix.zip
    Expand-Archive wix.zip
    Set-Location ../../
}

function BuildInstaller()
{
    if ($arch -eq "386") {
        $wintun_arch="x86"
        $arch_title="386  "
        $wix_arch="x86"
    } elseif ($arch -eq "arm64") {
        $wintun_arch="arm64"
        $arch_title="arm64"
        $wix_arch="x64"
    } else {
        $wintun_arch="amd64"
        $arch_title="amd64"
        $wix_arch="x64"
    }

    Write-Output "#                                                        #"
    Write-Output "#    => Create Installer for $arch_title                       #"
    Write-Output "#       0. Preparing Stage...                            #"
    CleanStage
    Write-Output "#       1. Installing Wix...                             #"
    InstallWix
    Write-Output "#       2. Fetching Archive from GitHub...               #"
    if ($exe) {
        $msiName = "skywire-installer-$version-windows-$arch"
        New-Item -ItemType Directory archive > $null
        Copy-Item $exe archive\skywire.exe
        Copy-Item (Join-Path (Split-Path $exe) skywirew.exe) archive\skywirew.exe
    } elseif ($version -eq "latest") {
        $url = 'https://github.com/skycoin/skywire/releases/latest'
        $request = [System.Net.WebRequest]::Create($url)
        $response = $request.GetResponse()
        $realTagUrl = $response.ResponseUri.OriginalString
        $version = $realTagUrl.split('/')[-1].Trim('v')
        $fileName = "skywire-v$version-windows-$arch"
        $msiName = "skywire-installer-v$version-windows-$arch"
        $downloadURL = "https://github.com/skycoin/skywire/releases/download/v$version/$filename.zip"
        Invoke-WebRequest $downloadURL -OutFile archive.zip -ErrorAction Stop
    } else {
        $fileName = "skywire-$version-windows-$arch"
        $msiName = "skywire-installer-$version-windows-$arch"
        $downloadURL = "https://github.com/skycoin/skywire/releases/download/$version/$filename.zip"
        Invoke-WebRequest $downloadURL -OutFile archive.zip
    }

    Write-Output "#       3. Extracing Downloaded Archive File...          #"
    if (-not $exe) { Expand-Archive -Path archive.zip }

    Write-Output "#       4. Preparing Environment for Wix...              #"
    Set-Location .\scripts\win_installer
    mkdir -p ".\build\apps" > $null
    Move-Item ..\..\archive\skywire.exe .\build\skywire.exe
    Move-Item ..\..\archive\skywirew.exe .\build\skywirew.exe
    Copy-Item skywire.bat .\build\skywire.bat
    Copy-Item skywire-autoconfig.bat .\build\skywire-autoconfig.bat
    Invoke-WebRequest "https://www.wintun.net/builds/wintun-0.14.1.zip" -OutFile wintun.zip
    Expand-Archive wintun.zip
    Copy-Item .\wintun\wintun\bin\$wintun_arch\wintun.dll .\build\wintun.dll
    $installerVersion = $version -replace '(^v|-.+$)', ''
    $productWxs = Get-Content -Path Product.wxs
    $newContent = $productWxs -replace "skywireVersion", $installerVersion
    Set-Content -Path Product.wxs -Value $newContent

    Write-Output "#       5. Building MSI Installer...                     #"
    .\wix\candle.exe -ext WixUtilExtension UI.wxs Product.wxs -arch $wix_arch  > $null
    if ($LASTEXITCODE -ne 0) { throw "candle failed" }
    .\wix\light.exe -ext WixUIExtension -ext WixUtilExtension -sacl -spdb -out skywire.msi UI.wixobj Product.wixobj  > $null
    if ($LASTEXITCODE -ne 0) { throw "light failed" }
    Move-Item skywire.msi ../../$msiName.msi -Force

    Write-Output "#          ==> Build Completed for $arch_title!                #"
    
    Write-Output "#       6. Cleaning Stage...                             #"
    $productWxs = Get-Content -Path Product.wxs
    $newContent = $productWxs -replace $installerVersion, "skywireVersion"
    Set-Content -Path Product.wxs -Value $newContent
    Set-Location ../../
    CleanStage

    Write-Output "#       7. Done!                                         #"
} 

Write-Output "`n##########################################################"
Write-Output "#                                                        #"
Write-Output "#        .:::: Create MSI Installer Package ::::.        #"
BuildInstaller
Write-Output "#                                                        #"
Write-Output "##########################################################`n"
