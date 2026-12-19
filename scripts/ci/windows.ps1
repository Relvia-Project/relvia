# SPDX-License-Identifier: GPL-3.0-or-later
# Windows CI: daemon tests, then GUI build and tests with the Qt MinGW kit.
#
# Environment (the GitHub workflow sets them after installing Qt):
#   QT_DIR     Qt kit, e.g. C:\Qt\6.12.0\mingw_64
#   MINGW_DIR  Qt's MinGW, e.g. C:\Qt\Tools\mingw1310_64
#   NINJA_DIR  optional, e.g. C:\Qt\Tools\Ninja (if ninja isn't on PATH)
$ErrorActionPreference = 'Stop'
$root = Resolve-Path "$PSScriptRoot\..\.."

function Invoke-Checked([scriptblock]$Block) {
    & $Block
    if ($LASTEXITCODE -ne 0) { throw "command failed with exit code $LASTEXITCODE" }
}

if (-not $env:QT_DIR -or -not $env:MINGW_DIR) { throw 'QT_DIR and MINGW_DIR must be set' }
$env:PATH = "$env:QT_DIR\bin;$env:MINGW_DIR\bin;" + $(if ($env:NINJA_DIR) { "$env:NINJA_DIR;" }) + $env:PATH

Write-Host '== daemon tests'
Push-Location "$root\daemon"
# go.mod sets the minimum Go version; with GOTOOLCHAIN=auto (the default
# outside the golang images) an older Go downloads it.
Invoke-Checked { go version }
Invoke-Checked { go vet ./... }
# The race detector needs cgo, built with Qt's MinGW (on PATH above).
# -short skips the big-corpus tests (TestBigLists, TestSearchSpeed) and makes
# TestSwarmSpeed log its rate instead of failing on it: they test nothing
# Windows-specific, the Linux job runs them in full, and Windows runners are
# far too slow at creating files and at -race QUIC throughput.
$env:CGO_ENABLED = '1'
Invoke-Checked { go test -race -short -count=1 ./... }
$env:CGO_ENABLED = '0'
Invoke-Checked { go build -o bin/ ./cmd/... }
Pop-Location

Write-Host '== GUI build'
Push-Location "$root\gui"
Invoke-Checked { cmake --preset debug "-DCMAKE_PREFIX_PATH=$env:QT_DIR" "-DCMAKE_CXX_COMPILER=$env:MINGW_DIR\bin\g++.exe" }
Invoke-Checked { cmake --build --preset debug }

Write-Host '== GUI tests'
$env:RELVIA_DAEMON = "$root\daemon\bin\relviad.exe"
Invoke-Checked { ctest --preset debug }
Pop-Location
