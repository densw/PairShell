$ErrorActionPreference = 'Stop'
$previousOS = $env:GOOS; $previousArch = $env:GOARCH; $previousCGO = $env:CGO_ENABLED
try {
. "$PSScriptRoot/build-tools.ps1"
$go = Find-PairShellTool 'go' @('go/bin/go.exe')
$targets = @('windows/amd64','linux/amd64','linux/arm64','darwin/amd64','darwin/arm64')
New-Item -ItemType Directory -Force "$PSScriptRoot/../bin" | Out-Null
foreach ($target in $targets) {
  $osName, $archName = $target.Split('/')
  $env:GOOS = $osName; $env:GOARCH = $archName; $env:CGO_ENABLED = '0'
  foreach ($program in @('pairshell','pairshelld')) {
    $suffix = if ($osName -eq 'windows') { '.exe' } else { '' }
    & $go -C "$PSScriptRoot/.." build -trimpath -o "bin/$program-$osName-$archName$suffix" "./cmd/$program"
    if ($LASTEXITCODE -ne 0) { throw "Build failed: $target $program" }
  }
}
Get-ChildItem "$PSScriptRoot/../bin" -File | Where-Object Name -match '^pairshell(d)?-(windows|linux|darwin)-(amd64|arm64)(\.exe)?$' | Get-FileHash -Algorithm SHA256 | ForEach-Object { "$($_.Hash.ToLower())  $(Split-Path $_.Path -Leaf)" } | Set-Content "$PSScriptRoot/../bin/SHA256SUMS"
} finally {
  $env:GOOS = $previousOS; $env:GOARCH = $previousArch; $env:CGO_ENABLED = $previousCGO
}
