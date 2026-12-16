# Community package recipe (issue #64) — portable binary on PATH.
# Bump InstallerSha256 (checksum64 below) from the release's checksums.txt.
$ErrorActionPreference = 'Stop'
$toolsDir = "$(Split-Path -Parent $MyInvocation.MyCommand.Definition)"

$packageArgs = @{
  packageName    = $env:ChocolateyPackageName
  fileFullPath   = "$toolsDir\mibee-bell.exe"
  url64bit       = 'https://github.com/Mi-Bee-Studio/MiBeeBell/releases/download/v0.2.1/mibee-bell-windows-amd64.exe'
  checksum64     = '5967447362353cc9a207dc408ffffd7de03b53582fb414ec40736b6b0a2515cd'
  checksumType64 = 'sha256'
}
Get-ChocolateyWebFile @packageArgs

Install-BinFile -Name 'mibee-bell' -Path "$toolsDir\mibee-bell.exe"
Write-Host "MiBeeBell installed. Start it with: mibee-bell serve --config <bell.yaml>"
