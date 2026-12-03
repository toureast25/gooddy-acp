param(
    [switch]$Force,
    [string]$Version = $(if ($env:GOODDY_NODE_VERSION) { $env:GOODDY_NODE_VERSION } else { 'v24.20.0' })
)
$ErrorActionPreference = 'Stop'
$runtime = Join-Path (Split-Path -Parent $MyInvocation.MyCommand.Path) '..\runtime'
$runtime = [System.IO.Path]::GetFullPath($runtime)
$target = Join-Path $runtime 'node.exe'

if ((Test-Path $target) -and -not $Force) {
    Write-Host "gooddy-acp: runtime\node.exe is ready"
    exit 0
}

New-Item -ItemType Directory -Force -Path $runtime | Out-Null
$tar = "$env:SystemRoot\System32\tar.exe"
$work = Join-Path $env:TEMP ("gooddy-node-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $work | Out-Null
$shipped = Join-Path $runtime 'node.tar.gz'
$archive = $shipped

try {
    if (-not (Test-Path $archive)) {
        # No payload next to the provider: fetch the official build once. The
        # archive is removed afterwards, only node.exe stays on disk.
        $archive = Join-Path $runtime "node-$Version-win-x64.zip"
        $url = "https://nodejs.org/dist/$Version/node-$Version-win-x64.zip"
        Write-Host "gooddy-acp: downloading $url"
        Invoke-WebRequest -Uri $url -OutFile $archive -UseBasicParsing
    }
    & $tar -xf $archive -C $work
    if ($LASTEXITCODE -ne 0) { throw "tar.exe failed with $LASTEXITCODE" }
    $found = Get-ChildItem -Path $work -Filter 'node.exe' -Recurse -File | Select-Object -First 1
    if (-not $found) { throw "the runtime archive has no node.exe" }
    Copy-Item -Path $found.FullName -Destination $target -Force
} finally {
    Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
    if ($archive -ne $shipped) { Remove-Item -Force $archive -ErrorAction SilentlyContinue }
}

Write-Host "gooddy-acp: runtime\node.exe is ready ($([math]::Round((Get-Item $target).Length / 1MB, 1)) MB)"
