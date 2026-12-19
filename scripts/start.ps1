param(
    [switch]$Build,
    [string]$Config = "",
    [string]$InstallDir = ""
)

$ErrorActionPreference = "Stop"
$repoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $repoRoot

if (-not (Test-Path "$repoRoot\go.sum")) {
    go mod tidy
}

$buildDir = Join-Path $repoRoot "build"
$exePath = Join-Path $buildDir "gemini-bridge.exe"
$cliPath = Join-Path $buildDir "gb.exe"
$ctlPath = Join-Path $buildDir "gbctl.exe"

if ($Build -or -not (Test-Path $exePath) -or -not (Test-Path $cliPath) -or -not (Test-Path $ctlPath)) {
    New-Item -ItemType Directory -Force -Path $buildDir | Out-Null
    $arch = (go env GOARCH).Trim()
    if (-not $arch) { $arch = "amd64" }
    $guiSyso = Join-Path $repoRoot "cmd\gemini-bridge\resource_windows_$arch.syso"
    $cliSyso = Join-Path $repoRoot "cmd\gb\resource_windows_$arch.syso"
    if (-not (Test-Path $guiSyso) -or -not (Test-Path $cliSyso)) {
        go run .\scripts\genicon -out $repoRoot -arch $arch
        if ($LASTEXITCODE -ne 0) { throw "genicon failed." }
    }
    $env:CGO_ENABLED = "0"
    go build -ldflags "-H=windowsgui" -o $exePath .\cmd\gemini-bridge
    if ($LASTEXITCODE -ne 0) { throw "go build gemini-bridge failed." }
    go build -o $cliPath .\cmd\gb
    if ($LASTEXITCODE -ne 0) { throw "go build gb failed." }
    go build -o $ctlPath .\cmd\gbctl
    if ($LASTEXITCODE -ne 0) { throw "go build gbctl failed." }
}

# The service is started through gbctl so the single-instance config lock and
# admin pipe readiness are checked the same way as for local agents.
$ctlArgs = @()
if ($Config -ne "") { $ctlArgs += @("-config", $Config) }
if ($InstallDir -ne "") { $ctlArgs += @("-install-dir", $InstallDir) }
$ctlArgs += "start"
& $ctlPath @ctlArgs
exit $LASTEXITCODE
