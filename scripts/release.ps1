#requires -Version 7.3
# Build, test and package locally. This script never uploads release files.
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$variables = @('GOOS','GOARCH','CGO_ENABLED','RELAY_TEST_BINARY')
$saved = @{}
foreach ($key in $variables) { $saved[$key] = [Environment]::GetEnvironmentVariable($key) }
Push-Location (Split-Path -Parent $PSScriptRoot)
try {
    $env:CGO_ENABLED = '0'
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    if ((go env GOHOSTOS) -ne 'windows' -or (go env GOHOSTARCH) -ne 'amd64') {
        throw 'Run the full release build on Windows x64 for the executable smoke test.'
    }
    $env:RELAY_TEST_BINARY = $null
    go mod download
    go mod verify
    npm.cmd --prefix web ci
    npm.cmd --prefix web test
    npm.cmd --prefix web run build
    go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -ico assets/relay.ico -o relay_windows_amd64.syso
    go vet ./...
    go test -count=1 ./...
    $version = go run . --version
    if ($version -notmatch '^\d+\.\d+\.\d+$') { throw 'Unexpected version number' }
    $out = "dist/v$version"
    New-Item -ItemType Directory -Force -Path $out | Out-Null
    go run ./cmd/relay-notices -out "$out/THIRD_PARTY_NOTICES.txt"
    $flags = @('-p','4','-trimpath','-buildvcs=false','-ldflags=-s -w')
    $exe = "$out/Relay-Windows-x64.exe"
    go build @flags -o $exe .
    $env:RELAY_TEST_BINARY = (Resolve-Path -LiteralPath $exe).Path
    go test -count=1 -v ./tests
    foreach ($os in 'linux','darwin') {
        foreach ($arch in 'amd64','arm64') {
            $env:GOOS = $os
            $env:GOARCH = $arch
            go build @flags -o "$out/relay-$os-$arch" .
        }
    }
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    go run ./cmd/relay-package $out
} finally {
    foreach ($key in $variables) { [Environment]::SetEnvironmentVariable($key, $saved[$key]) }
    Pop-Location
}
