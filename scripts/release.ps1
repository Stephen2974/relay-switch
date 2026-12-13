#requires -Version 7.3
# Build, test and package locally. This script never uploads release files.
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true

function New-RelayWindowsResources {
    param([Parameter(Mandatory)][string]$Version)

    # The XML is embedded verbatim. Fail on version drift before compiling.
    [xml]$manifest = Get-Content -LiteralPath 'assets/relay.manifest' -Raw
    if ($manifest.assembly.assemblyIdentity.version -ne "$Version.0") {
        throw 'The Windows manifest version must match the application version.'
    }
    $folder = '.local/relay-winres'
    New-Item -ItemType Directory -Path $folder -Force | Out-Null
    $json = Join-Path $folder 'winres.json'
    $resources = [ordered]@{
        RT_GROUP_ICON = @{ '#1' = @{ '0409' = '../../assets/relay.ico' } }
        RT_MANIFEST = @{ '#1' = @{ '0409' = '../../assets/relay.manifest' } }
        RT_VERSION = @{ '#1' = @{ '0000' = @{
            fixed = @{ file_version = "$Version.0"; product_version = "$Version.0" }
            info = @{ '0409' = [ordered]@{
                FileDescription = 'Relay Switch'
                FileVersion = "$Version.0"
                InternalName = 'relay-switch'
                ProductName = 'Relay Switch'
                ProductVersion = $Version
            } }
        } } }
    }
    $resources | ConvertTo-Json -Depth 10 | Set-Content -LiteralPath $json -Encoding utf8NoBOM
    # A versioned go run keeps the resource compiler outside the app's module.
    go run github.com/tc-hib/go-winres@v0.3.3 make --in $json --arch 'amd64,arm64' --out relay
}

function Build-RelayDesktop {
    param(
        [Parameter(Mandatory)][string]$Platform,
        [Parameter(Mandatory)][string]$Architecture,
        [Parameter(Mandatory)][string]$Destination
    )
    $env:GOOS = $Platform
    $env:GOARCH = $Architecture
    $link = '-s -w -buildid='
    switch ($Platform) {
        'windows' {
            $tags = 'production'
            $link += ' -H windowsgui'
        }
        'darwin' { $tags = 'production,purego' }
        'linux'  { $tags = 'production,purego,gtk3' }
        default  { throw "Unsupported platform $Platform" }
    }
    Write-Host "Building $Platform/$Architecture with $tags"
    go build -p 4 -trimpath -buildvcs=false "-tags=$tags" "-ldflags=$link" -o $Destination .
}

function Test-RelayWindowsVersion {
    param([Parameter(Mandatory)][string]$Path, [Parameter(Mandatory)][string]$Version)
    $info = (Get-Item -LiteralPath $Path).VersionInfo
    if ($info.ProductName -ne 'Relay Switch' -or $info.FileDescription -ne 'Relay Switch' -or
        $info.ProductVersion -ne $Version -or $info.FileVersion -ne "$Version.0") {
        throw "Missing or inconsistent Windows VERSIONINFO in $Path"
    }
}

function Copy-RelayArtifacts {
    param([Parameter(Mandatory)][string]$Stage, [Parameter(Mandatory)][string]$Destination)
    $names = @(
        'Relay-Windows-x64.exe', 'Relay-Windows-arm64.exe',
        'Relay-Linux-x64.tar.gz', 'Relay-Linux-arm64.tar.gz',
        'Relay-macOS-x64.tar.gz', 'Relay-macOS-arm64.tar.gz',
        'THIRD_PARTY_NOTICES.txt'
    )
    $manifest = 'SHA256SUMS.txt'
    $checksums = @(Get-Content -LiteralPath (Join-Path $Stage $manifest))
    if ($checksums.Count -ne $names.Count) { throw 'Unexpected release checksum count.' }
    $expected = @{}
    foreach ($name in $names) {
        $hash = (Get-FileHash -LiteralPath (Join-Path $Stage $name) -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($checksums -cnotcontains "$hash  $name") { throw "Checksum mismatch for $name" }
        $expected[$name] = $hash
    }
    $expected[$manifest] = (Get-FileHash -LiteralPath (Join-Path $Stage $manifest) -Algorithm SHA256).Hash
    New-Item -ItemType Directory -Path $Destination -Force | Out-Null
    foreach ($name in ($names + $manifest)) {
        $file = Join-Path $Destination $name
        Copy-Item -LiteralPath (Join-Path $Stage $name) -Destination $file -Force
        if ((Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash -ne $expected[$name]) {
            throw "Copied release file failed verification for $name"
        }
    }
    Write-Host "Verified local release in $Destination"
    ($names + $manifest) | ForEach-Object { Get-Item -LiteralPath (Join-Path $Destination $_) } |
        Format-Table Name, Length -AutoSize
}

$variables = @('GOOS', 'GOARCH', 'GOAMD64', 'GOARM64', 'CGO_ENABLED', 'GOFLAGS', 'GOWORK',
               'RELAY_TEST_BINARY', 'RELAY_TEST_RELEASE_DIR')
$saved = @{}
foreach ($key in $variables) { $saved[$key] = [Environment]::GetEnvironmentVariable($key) }
Push-Location (Split-Path -Parent $PSScriptRoot)
try {
    if (-not $IsWindows) { throw 'Run the release build on Windows x64.' }
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:GOAMD64 = 'v1'
    $env:GOARM64 = 'v8.0'
    $env:CGO_ENABLED = '0'
    $env:GOWORK = 'off'
    $env:GOFLAGS = '-mod=readonly'
    $env:RELAY_TEST_BINARY = $null
    $env:RELAY_TEST_RELEASE_DIR = $null
    if ((go env GOHOSTOS) -ne 'windows' -or (go env GOHOSTARCH) -ne 'amd64') {
        throw 'The release executable smoke test requires Windows x64 and a native Go toolchain.'
    }
    if ([int](node.exe -p "process.versions.node.split('.')[0]") -lt 24) {
        throw 'The SDK integration tests require Node.js 24 or newer.'
    }

    go mod download
    go mod verify
    npm.cmd --prefix web ci
    npm.cmd --prefix web test
    npm.cmd --prefix web run build
    npm.cmd --prefix tests/sdk ci
    npm.cmd --prefix tests/sdk run check
    npm.cmd --prefix tests/sdk test

    $version = go run -tags=production -buildvcs=false . --version
    if ($version -notmatch '^\d+\.\d+\.\d+$') { throw 'Unexpected application version.' }
    New-RelayWindowsResources -Version $version
    go vet ./...
    go test -count=1 ./...

    $stage = ".local/relay-release/v$version"
    New-Item -ItemType Directory -Path $stage -Force | Out-Null
    go run ./cmd/relay-notices -out "$stage/THIRD_PARTY_NOTICES.txt"
    foreach ($arch in 'amd64', 'arm64') {
        $label = if ($arch -eq 'amd64') { 'x64' } else { 'arm64' }
        $exe = "$stage/Relay-Windows-$label.exe"
        Build-RelayDesktop windows $arch $exe
        Test-RelayWindowsVersion $exe $version
        Build-RelayDesktop darwin $arch "$stage/relay-darwin-$arch"
        Build-RelayDesktop linux $arch "$stage/relay-linux-$arch"
    }
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:RELAY_TEST_RELEASE_DIR = (Resolve-Path -LiteralPath $stage).Path
    $env:RELAY_TEST_BINARY = Join-Path $env:RELAY_TEST_RELEASE_DIR 'Relay-Windows-x64.exe'
    go test -count=1 -v ./tests
    go test -count=1 -run '^TestReleaseExecutables$' -v ./cmd/relay-package
    go run ./cmd/relay-package $stage
    Copy-RelayArtifacts $stage "dist/v$version"
} finally {
    foreach ($key in $variables) { [Environment]::SetEnvironmentVariable($key, $saved[$key]) }
    Pop-Location
}
