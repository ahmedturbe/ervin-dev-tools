@echo off
rem Installs Ervin Dev Tools: Start menu and desktop shortcuts, then opens it. Double-click this file.
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0install.ps1" %*
if errorlevel 1 pause
