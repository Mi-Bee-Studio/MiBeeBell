# Community package recipe (issue #64) — drop the shim and the downloaded exe.
$ErrorActionPreference = 'Stop'
$toolsDir = "$(Split-Path -Parent $MyInvocation.MyCommand.Definition)"

Uninstall-BinFile -Name 'mibee-bell'
Remove-Item -Force "$toolsDir\mibee-bell.exe" -ErrorAction SilentlyContinue
