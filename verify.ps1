# 验收脚本：对真实 NCM 文件同时跑 Go 版与原版 Java 版，
# 并用 ffprobe 交叉比对标签与封面（本脚本只读不删除任何文件）。
param(
    [string]$NcmPath = "D:\0\音乐\VipSongsDownload\杨丞琳 - 雨爱.ncm",
    [string]$WorkDir = "C:\Users\AIDEA\AppData\Local\Temp\opencode\ncm-verify"
)
$ErrorActionPreference = "Stop"
$env:GOPROXY = "https://goproxy.cn,direct"
$env:GOSUMDB = "sum.golang.cn"

if (-not (Test-Path -LiteralPath $NcmPath)) { throw "文件不存在: $NcmPath" }
New-Item -ItemType Directory -Force -Path $WorkDir | Out-Null
$goOut = Join-Path $WorkDir "go.flac"
$javaDir = Join-Path $WorkDir "java"
New-Item -ItemType Directory -Force -Path $javaDir | Out-Null

Write-Host "== Go 版转换（含标签转写）=="
go run verify.go $NcmPath $goOut
Write-Host "`n== 原版 Java 转换 =="
Copy-Item -LiteralPath $NcmPath -Destination (Join-Path $javaDir (Split-Path $NcmPath -Leaf)) -Force
$classes = (Resolve-Path "target\classes").Path
$cp = @($classes,
    "$env:USERPROFILE\.m2\repository\net\jthink\jaudiotagger\3.0.1\jaudiotagger-3.0.1.jar",
    "$env:USERPROFILE\.m2\repository\com\alibaba\fastjson\1.2.83\fastjson-1.2.83.jar") -join ";"
Push-Location $javaDir
& java -cp $cp main -c (Split-Path $NcmPath -Leaf) 2>&1 | Select-Object -Last 2
Pop-Location
$javaOut = Join-Path $javaDir "output\杨丞琳 - 雨爱.flac"
if (-not (Test-Path $javaOut)) { $javaOut = Get-ChildItem (Join-Path $javaDir "output") -Filter *.flac | Select-Object -First 1 -ExpandProperty FullName }

function Show-Probe($label, $file) {
    Write-Host "`n===== $label : $file ====="
    & ffprobe -hide_banner -v error -show_streams -show_format $file
}
Show-Probe "GO" $goOut
Show-Probe "JAVA" $javaOut

Write-Host "`n===== 封面提取比对 ====="
& ffmpeg -y -hide_banner -loglevel error -i $goOut -map 0:v:0 -frames:v 1 (Join-Path $WorkDir "go-cover.png")
& ffmpeg -y -hide_banner -loglevel error -i $javaOut -map 0:v:0 -frames:v 1 (Join-Path $WorkDir "java-cover.png")
$a = [System.IO.File]::ReadAllBytes((Join-Path $WorkDir "go-cover.png"))
$b = [System.IO.File]::ReadAllBytes((Join-Path $WorkDir "java-cover.png"))
Write-Host ("封面字节一致: " + [System.Linq.Enumerable]::SequenceEqual($a, $b) + "  (GO=$($a.Length)B JAVA=$($b.Length)B)")
Write-Host "`n验收完成。产物目录: $WorkDir"
