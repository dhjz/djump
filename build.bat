@echo off
cd backend
if not exist ..\dist mkdir ..\dist
set GOOS=windows&&set GOARCH=amd64&&go build -ldflags "-s -w" -o ..\dist\ .
set GOOS=linux&&set GOARCH=amd64&&go build -ldflags "-s -w" -o ..\dist\djump-linux-amd64 .
set GOOS=linux&&set GOARCH=arm64&&go build -ldflags "-s -w" -o ..\dist\ .
echo Build completed!
pause
