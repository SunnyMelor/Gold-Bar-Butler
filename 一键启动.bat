@echo off
chcp 65001 >nul
setlocal
cd /d "%~dp0"
title 金条管家 v1.4
echo =========================================
echo        金条管家 v1.4 正在启动...
echo =========================================
if not exist "%~dp0金条管家.exe" (
    echo [错误] 找不到 金条管家.exe，请确认已完整解压。
    pause
    exit /b 1
)
start "" "%~dp0金条管家.exe" --autostart
exit /b 0
