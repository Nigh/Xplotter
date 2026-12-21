@echo off
cd /d "%~dp0" || exit /b 1
go build -ldflags="-H=windowsgui" -o xplotter.exe .
