# 一键构建：图标资源 + windowsgui exe（Go 1.27，国内镜像）
$ErrorActionPreference = "Stop"
$env:GOPROXY = "https://goproxy.cn,direct"
$env:GOSUMDB = "sum.golang.cn"
$env:CGO_ENABLED = "1"

if (-not (Get-Command rsrc -ErrorAction SilentlyContinue)) {
    Write-Host "正在安装 rsrc（嵌入图标/版本信息）..."
    go install github.com/akavel/rsrc@v0.10.2
    $env:Path = "$env:USERPROFILE\go\bin;$env:Path"
}

if (-not (Test-Path resource.syso) -or ((Get-Item "assets\app.ico").LastWriteTime -gt (Get-Item "resource.syso").LastWriteTime)) {
    rsrc -arch amd64 -ico assets\app.ico -o resource.syso
}

New-Item -ItemType Directory -Force -Path dist | Out-Null
go build -trimpath -ldflags="-s -w -H=windowsgui" -o "dist\ncm-decoder.exe" .
Write-Host "完成: dist\ncm-decoder.exe"
