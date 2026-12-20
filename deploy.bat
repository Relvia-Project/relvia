@echo off
rem SPDX-License-Identifier: GPL-3.0-or-later
rem Runs deploy.sh (tags a release) with the sh that comes with Git for
rem Windows. Takes the same arguments: deploy.bat --help
setlocal

set "EXEC="
for /f "delims=" %%P in ('git --exec-path 2^>nul') do set "EXEC=%%P"
if not defined EXEC (
    echo deploy: git isn't on PATH 1>&2
    exit /b 1
)

rem git-core sits in Git\mingw64\libexec, so Git\ is three folders up.
rem bin\sh.exe sets up PATH itself; usr\bin\sh.exe needs it done here.
set "SH="
for %%S in ("%EXEC%\..\..\..\bin\sh.exe" "%EXEC%\..\..\..\usr\bin\sh.exe") do (
    if not defined SH if exist "%%~fS" set "SH=%%~fS"
)
if not defined SH (
    echo deploy: can't find the sh of Git for Windows near %EXEC% 1>&2
    exit /b 1
)
for %%D in ("%SH%\..") do set "PATH=%%~fD;%PATH%"

pushd "%~dp0"
"%SH%" ./deploy.sh %*
set "STATUS=%ERRORLEVEL%"
popd
exit /b %STATUS%
