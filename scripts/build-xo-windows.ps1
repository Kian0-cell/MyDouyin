param(
    [switch]$Release,
    [switch]$Test
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$xoDir = Join-Path $root 'xo'

Push-Location $xoDir
try {
    if ($Test) {
        Write-Host "==> Running Xo Rust Core workspace tests..."
        cargo test --workspace -- --nocapture
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    }

    if ($Release) {
        Write-Host "==> Building Xo Rust Core (release: xo.exe + xo_core.dll + xo_core.lib)..."
        cargo build --workspace --release
    } else {
        Write-Host "==> Building Xo Rust Core (debug)..."
        cargo build --workspace
    }
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    if ($Test) {
        Write-Host "==> Running live Xo --self-test..."
        if ($Release) {
            cargo run --release -p xo-cli -- --self-test
        } else {
            cargo run -p xo-cli -- --self-test
        }
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    }
} finally {
    Pop-Location
}
