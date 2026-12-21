# SPDX-License-Identifier: GPL-3.0-or-later
# Builds the Windows installer, packaging\out\Relvia-<version>-setup.exe:
# a release GUI with its Qt files (windeployqt), the daemon and the CLI,
# packed by Inno Setup (packaging\windows\relvia.iss).
#
#   scripts\release\windows.ps1 -Version 1.2.3
#
# Environment: QT_DIR (e.g. C:\Qt\6.12.0\mingw_64) and MINGW_DIR (e.g.
# C:\Qt\Tools\mingw1310_64), as for scripts\ci\windows.ps1, and optionally
# NINJA_DIR (default C:\Qt\Tools\Ninja). Inno Setup's
# ISCC.exe is used if it is on PATH or in its default folder; otherwise
# the amake/innosetup:innosetup6 Docker image runs it.
param([Parameter(Mandatory)][string]$Version)
$ErrorActionPreference = 'Stop'
$root = Resolve-Path "$PSScriptRoot\..\.."
$out = "$root\packaging\out"
$stage = "$out\win-stage"
$build = "$out\win-build"

function Invoke-Checked([scriptblock]$Block) {
    & $Block
    if ($LASTEXITCODE -ne 0) { throw "command failed with exit code $LASTEXITCODE" }
}

if (-not $env:QT_DIR -or -not $env:MINGW_DIR) { throw 'QT_DIR and MINGW_DIR must be set' }
$ninja = if ($env:NINJA_DIR) { $env:NINJA_DIR } else { 'C:\Qt\Tools\Ninja' }
$env:PATH = "$env:QT_DIR\bin;$env:MINGW_DIR\bin;$ninja;" + $env:PATH

if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
# A build left from another Qt keeps that Qt in its CMake cache whatever
# QT_DIR says, and windeployqt would then ship DLLs it wasn't linked with.
if (Test-Path $build) { Remove-Item -Recurse -Force $build }
New-Item -ItemType Directory -Force $stage | Out-Null

Write-Host '== daemon'
Push-Location "$root\daemon"
$env:CGO_ENABLED = '0'
$ld = "-s -w -X git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo.Version=$Version -X git.drakia.xyz/Relvia/relvia/daemon/internal/buildinfo.Packaging=windows"
# The daemon has no console window: it runs in the background at sign-in,
# or started by the app. Its log is in the log folder (relvia log).
Invoke-Checked { go build -trimpath -tags timetzdata -ldflags "$ld -H windowsgui" -o "$stage\relviad.exe" ./cmd/relviad }
Invoke-Checked { go build -trimpath -tags timetzdata -ldflags $ld -o "$stage\relvia.exe" ./cmd/relvia }
Pop-Location

Write-Host '== GUI'
Invoke-Checked { cmake -S "$root\gui" -B $build -G Ninja -DCMAKE_BUILD_TYPE=Release "-DCMAKE_PREFIX_PATH=$env:QT_DIR" `
    "-DCMAKE_CXX_COMPILER=$env:MINGW_DIR\bin\g++.exe" -DRELVIA_BUILD_TESTS=OFF "-DRELVIA_VERSION=$Version" }
Invoke-Checked { cmake --build $build }
Copy-Item "$build\relvia-gui.exe" $stage
Invoke-Checked { strip "$stage\relvia-gui.exe" }
# Widgets draw in software: no shader compilers or software OpenGL.
$deploy = @('--release', '--no-translations', '--no-system-d3d-compiler', '--no-opengl-sw')
if ((windeployqt --help 2>&1 | Out-String) -match 'no-system-dxc-compiler') { $deploy += '--no-system-dxc-compiler' }
Invoke-Checked { windeployqt @deploy --dir "$stage\qt" "$stage\relvia-gui.exe" }
Copy-Item "$root\LICENSE" "$stage\LICENSE.txt"
Copy-Item "$root\docs\headless.md" $stage

Write-Host '== third-party licenses'
# Go and its modules (daemon and CLI), Qt and what it contains (from Qt's
# SBOM), and the MinGW runtime DLLs windeployqt copied (packaging/README.md).
$licenses = "$stage\licenses"
New-Item -ItemType Directory -Force $licenses | Out-Null
$runtimeDlls = 'libgcc_s_seh-1.dll', 'libstdc++-6.dll', 'libwinpthread-1.dll'
Push-Location "$root\daemon"
Invoke-Checked { go run ./tools/notices go -goos windows -goarch amd64 -tags timetzdata `
    -o "$licenses\relviad-relvia.txt" ./cmd/relviad ./cmd/relvia }
Invoke-Checked { go run ./tools/notices qt -sbom "$env:QT_DIR\sbom" -texts "$root\packaging\licenses\spdx" `
    -ignore ($runtimeDlls -join ',') -o "$licenses\qt.txt" "$stage\qt" }
Pop-Location
foreach ($dll in $runtimeDlls) {
    if (-not (Test-Path "$stage\qt\$dll")) { throw "windeployqt didn't copy ${dll}: check what the MinGW notice covers" }
}
$gcc = (& "$env:MINGW_DIR\bin\gcc.exe" -dumpfullversion).Trim()
$rule = '-' * 80
$notice = @"
MinGW-w64 runtime
=================

The Relvia app is built with MinGW-w64 GCC $gcc and includes its runtime
libraries: libgcc_s_seh-1.dll and libstdc++-6.dll from GCC, under the GNU
General Public License version 3 with the GCC Runtime Library Exception, and
libwinpthread-1.dll from MinGW-w64. Their licenses follow. Source code:
https://gcc.gnu.org/ (GCC $gcc) and https://www.mingw-w64.org/.
"@
$notice += "`n`n"
foreach ($f in 'gcc\COPYING.RUNTIME', 'gcc\COPYING3', 'winpthreads\COPYING', 'mingw-w64\COPYING.MinGW-w64-runtime.txt') {
    $path = "$env:MINGW_DIR\licenses\$f"
    if (-not (Test-Path $path)) { throw "$path is missing" }
    $notice += "$rule`n$($f -replace '\\', '/')`n`n" + ((Get-Content -Raw $path) -replace "`r`n", "`n").TrimEnd() + "`n`n"
}
[IO.File]::WriteAllText("$licenses\mingw-runtime.txt", ($notice -replace "`r`n", "`n"))

Write-Host '== installer'
$iscc = (Get-Command ISCC.exe -ErrorAction SilentlyContinue).Source
if (-not $iscc -and (Test-Path "${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe")) {
    $iscc = "${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe"
}
if ($iscc) {
    Invoke-Checked { & $iscc "/DAppVersion=$Version" "$root\packaging\windows\relvia.iss" }
} else {
    # Wine in the container can't write to the mounted folder: compile
    # inside the container, then copy the result out.
    $name = "relvia-iscc-$PID"
    try {
        Invoke-Checked { docker run --name $name -v "${root}:/work:ro" --entrypoint sh amake/innosetup:innosetup6 -c `
            "iscc /DAppVersion=$Version /O/tmp/out packaging/windows/relvia.iss" }
        Invoke-Checked { docker cp "${name}:/tmp/out/Relvia-$Version-setup.exe" $out }
    } finally {
        docker rm -f $name | Out-Null
    }
}
Get-Item "$out\Relvia-$Version-setup.exe"
