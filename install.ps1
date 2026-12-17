param(
    [string]$GoVersion = '1.27.4',
    [string]$GoZip = '',
    [string]$GoExe = '',
    [switch]$Force
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$binary = Join-Path $root 'dist\gooddy.exe'

# The provider is a single Go binary. Node is only needed by the test suite and
# by the legacy implementation that still lives in src/ and bin/; it is not
# needed to build or run the provider itself.

function Find-Go {
    if ($GoExe) {
        if (-not (Test-Path $GoExe)) { throw "Go executable not found: $GoExe" }
        return $GoExe
    }
    $command = Get-Command go -ErrorAction SilentlyContinue
    if ($command) { return $command.Source }
    $cached = Join-Path $env:LOCALAPPDATA 'gooddy-go\go\bin\go.exe'
    if (Test-Path $cached) { return $cached }
    return ''
}

function Install-Go {
    $arch = 'amd64'
    if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { $arch = 'arm64' }
    $cache = Join-Path $env:LOCALAPPDATA 'gooddy-go'
    New-Item -ItemType Directory -Force -Path $cache | Out-Null
    $zip = $GoZip
    if (-not $zip) {
        $zip = Join-Path $cache ("go-$GoVersion-windows-$arch.zip")
    }
    if (-not (Test-Path $zip)) {
        $url = "https://go.dev/dl/go$GoVersion.windows-$arch.zip"
        Write-Host "Downloading $url"
        Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing
    }
    Write-Host "Extracting Go $GoVersion"
    Expand-Archive -Path $zip -DestinationPath $cache -Force
    $go = Join-Path $cache 'go\bin\go.exe'
    if (-not (Test-Path $go)) { throw "The Go archive did not contain go\bin\go.exe: $zip" }
    return $go
}

$go = Find-Go
if (-not $go) {
    if ((Test-Path $binary) -and -not $Force) {
        Write-Host "Go is not installed; using the existing $binary"
    } else {
        $go = Install-Go
    }
}

if ($go) {
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $binary) | Out-Null
    Write-Host "Building $binary"
    Push-Location $root
    try {
        & $go build -o $binary .\cmd\gooddy
        if ($LASTEXITCODE -ne 0) { throw "go build exited with $LASTEXITCODE" }
    } finally {
        Pop-Location
    }
}

if (-not (Test-Path $binary)) {
    throw "No provider binary: install Go $GoVersion or put gooddy.exe in dist\\"
}

& $binary setup @args
