param([string]$OutputDirectory = (Join-Path $PSScriptRoot '../../internal/battle/loader'))
# Builds the Android ARM64 PvP engine library without the Android NDK and
# places it where the server embeds it (internal/battle/loader).
# The library has no libc import library to link against, so empty stub
# shared objects provide its DT_NEEDED entries; bionic resolves the symbols
# on the device. It runs inside the game process, translated like the game's
# own ARM64 code on x86-64 emulators.
$ErrorActionPreference = 'Stop'
$target = 'aarch64-linux-android'
$destination = [IO.Path]::GetFullPath($OutputDirectory)
$stubs = Join-Path $PSScriptRoot 'target/stubs'
New-Item -ItemType Directory -Force -Path $destination, $stubs | Out-Null
$sysroot = (rustc --print sysroot).Trim()
$hostTriple = ((rustc -vV | Select-String '^host: ').ToString() -replace '^host: ', '').Trim()
$linker = Join-Path $sysroot "lib/rustlib/$hostTriple/bin/rust-lld.exe"
if (!(Test-Path -LiteralPath $linker)) { throw "Missing Rust linker: $linker" }
if (!(rustup target list --installed | Select-String -SimpleMatch $target)) {
    throw "Missing Rust target $target. Install it with rustup target add $target."
}

# libptcgp_yaha.so is the game's (patched) Yaha library under its new name.
foreach ($name in @('c', 'dl', 'log', 'ptcgp_yaha')) {
    $stub = Join-Path $stubs "lib$name.so"
    rustc --edition 2021 --target $target --crate-type cdylib -C panic=abort -C opt-level=s `
        -C linker="$linker" -C linker-flavor=ld.lld -C "link-arg=-soname=lib$name.so" `
        -o $stub (Join-Path $PSScriptRoot 'stub.rs')
    if ($LASTEXITCODE -ne 0) { throw "Stub build failed for lib$name.so" }
}

$previousFlags = $env:RUSTFLAGS
$variable = 'CARGO_TARGET_' + $target.ToUpperInvariant().Replace('-', '_') + '_LINKER'
$previousLinker = [Environment]::GetEnvironmentVariable($variable)
try {
    [Environment]::SetEnvironmentVariable($variable, $linker)
    $env:RUSTFLAGS = "-C linker-flavor=ld.lld -C link-arg=-L$($stubs -replace '\\', '/') -C link-arg=--no-as-needed " +
        '-C link-arg=-lptcgp_yaha -C link-arg=-lc -C link-arg=-ldl -C link-arg=-llog -C link-arg=-znow'
    # Windows PowerShell turns cargo's progress on stderr into errors under 'Stop'.
    $ErrorActionPreference = 'Continue'
    cargo build --release --target $target --manifest-path (Join-Path $PSScriptRoot 'Cargo.toml') 2>&1 | Out-Host
    $ErrorActionPreference = 'Stop'
    if ($LASTEXITCODE -ne 0) { throw "PvP library build failed" }
} finally {
    $env:RUSTFLAGS = $previousFlags
    [Environment]::SetEnvironmentVariable($variable, $previousLinker)
}
Copy-Item -LiteralPath (Join-Path $PSScriptRoot "target/$target/release/libptcgp_pvp.so") -Destination (Join-Path $destination 'libptcgp_pvp.so')
Write-Host "Built $(Join-Path $destination 'libptcgp_pvp.so')"
