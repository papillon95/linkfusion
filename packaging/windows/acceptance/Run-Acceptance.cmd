@echo off
rem LinkFusion Windows acceptance test: double-click this file.
cd /d "%~dp0"
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0acceptance.ps1"
