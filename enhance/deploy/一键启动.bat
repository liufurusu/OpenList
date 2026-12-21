@echo off
title OpenList Enhanced
cd /d "%~dp0"

if not exist data mkdir data

echo ============================================
echo   OpenList Enhanced - Start
echo ============================================
echo.

echo [1/2] Starting OpenList on port 5244 ...
start "OpenList" /min cmd /c "openlist.exe server > data\openlist.log 2>&1"

echo [2/2] Starting member service on port 5260 ...
set OPENLIST_URL=http://127.0.0.1:5244
set MEMBER_DATA_DIR=%~dp0data
set MEMBER_LISTEN=:5260
start "MemberService" /min cmd /c "member-service-windows-amd64.exe > data\member.log 2>&1"

echo Waiting 8 seconds ...
ping -n 9 127.0.0.1 >nul

echo.
echo ============================================
echo   Started!
echo.
echo   OpenList:    http://127.0.0.1:5244
echo   Member site: http://127.0.0.1:5260
echo.
echo   Admin password: run "openlist.exe admin"
echo   Logs: data\openlist.log , data\member.log
echo ============================================
echo.
pause
