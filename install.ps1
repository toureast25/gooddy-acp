param(
    [string]$NodeMsi = '',
    [string]$NodeVersion = 'v24.20.0',
    [switch]$Portable
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path

function Get-NodeMajor {
    try {
        $value = (& node -v) 2>$null
        if ($value -match '^v(\d+)\.') { return [int]$Matches[1] }
    } catch {}
    return 0
}

# A Node-compatible runtime cannot be a few megabytes: V8 and the Node API
# surface alone are tens of megabytes. The installer therefore uses the
# standard Node.js installation when it is missing or too old, and the
# portable runtime in runtime/ as the offline fallback.
if (-not $Portable -and (Get-NodeMajor) -lt 22) {
    $msi = $NodeMsi
    if (-not $msi) {
        $msi = Join-Path $env:TEMP ("node-$NodeVersion-x64.msi")
        if (-not (Test-Path $msi)) {
            $url = "https://nodejs.org/dist/$NodeVersion/node-$NodeVersion-x64.msi"
            Write-Host "Downloading $url"
            Invoke-WebRequest -Uri $url -OutFile $msi -UseBasicParsing
        }
    }
    Write-Host "Installing Node.js from $msi"
    $process = Start-Process msiexec.exe -ArgumentList @('/i', "`"$msi`"", '/qn', '/norestart') -Wait -PassThru
    if ($process.ExitCode -ne 0) {
        Write-Warning "msiexec exited with $($process.ExitCode); falling back to the portable runtime"
    }
}

if ((Get-NodeMajor) -ge 22) {
    & node "$root\bin\gooddy-acp.js" setup
} else {
    Write-Host 'Node.js is unavailable; using the bundled portable runtime'
    & "$root\bin\ensure-runtime.cmd" setup
}
