param([string]$OutputDirectory = (Join-Path $PSScriptRoot '../../internal/nativemods/lib'))
# Builds the Android ARM64 libraries the game loads (see README.md) without
# the Android NDK and places them where the server embeds them
# (internal/nativemods/lib): the loader and every module under mods/.
# The libraries have no libc import library to link against, so empty stub
# shared objects provide their DT_NEEDED entries; bionic resolves the
# symbols on the device. They run inside the game process, translated like
# the game's own ARM64 code on x86-64 emulators.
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

# libptcgp_yaha.so is the game's real Yaha library under its new name.
foreach ($name in @('c', 'dl', 'log', 'ptcgp_yaha')) {
    $stub = Join-Path $stubs "lib$name.so"
    rustc --edition 2021 --target $target --crate-type cdylib -C panic=abort -C opt-level=s `
        -C linker="$linker" -C linker-flavor=ld.lld -C "link-arg=-soname=lib$name.so" `
        -o $stub (Join-Path $PSScriptRoot 'stub.rs')
    if ($LASTEXITCODE -ne 0) { throw "Stub build failed for lib$name.so" }
}

# Game modules: every package under mods/ (named ptcgp-mod-<name>).
$modules = Get-ChildItem -Directory -LiteralPath (Join-Path $PSScriptRoot 'mods') | ForEach-Object { $_.Name } | Sort-Object

$manifest = Join-Path $PSScriptRoot 'Cargo.toml'
$previousFlags = $env:RUSTFLAGS
$variable = 'CARGO_TARGET_' + $target.ToUpperInvariant().Replace('-', '_') + '_LINKER'
$previousLinker = [Environment]::GetEnvironmentVariable($variable)
try {
    [Environment]::SetEnvironmentVariable($variable, $linker)
    $env:RUSTFLAGS = "-C linker-flavor=ld.lld -C link-arg=-L$($stubs -replace '\\', '/') -C link-arg=--no-as-needed " +
        '-C link-arg=-lc -C link-arg=-ldl -C link-arg=-llog -C link-arg=-znow'
    # Windows PowerShell turns cargo's progress on stderr into errors under 'Stop'.
    $ErrorActionPreference = 'Continue'
    $packages = @()
    foreach ($module in $modules) { $packages += @('-p', "ptcgp-mod-$module") }
    cargo build --release --target $target --manifest-path $manifest @packages 2>&1 | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "Game module build failed" }
    # Only the loader stands in for the Yaha library: it alone needs it.
    cargo rustc --release --target $target --manifest-path $manifest -p ptcgp-loader -- -C link-arg=--no-as-needed -C link-arg=-lptcgp_yaha 2>&1 | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "Loader build failed" }
    $ErrorActionPreference = 'Stop'
} finally {
    $env:RUSTFLAGS = $previousFlags
    [Environment]::SetEnvironmentVariable($variable, $previousLinker)
}

# Only this build's libraries stay: a removed module must not ship.
Get-ChildItem -LiteralPath $destination -Filter '*.so' | Remove-Item
$built = Join-Path $PSScriptRoot "target/$target/release"
$files = @('libptcgp_loader.so') + ($modules | ForEach-Object { "libptcgp_mod_$_.so" })
foreach ($file in $files) {
    Copy-Item -LiteralPath (Join-Path $built $file) -Destination (Join-Path $destination $file)
    Write-Host "Built $(Join-Path $destination $file)"
}
