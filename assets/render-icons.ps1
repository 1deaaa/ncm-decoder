# 从 assets/icon.svg 生成各尺寸 PNG 并合成 assets/app.ico
# 渲染策略（可靠版）：Edge headless 只渲一张 1024×1024 大图，
#   再用 System.Drawing 高质量缩放生成各尺寸 PNG，避免小窗口截图裁切/空白。
# 用法：pwsh -File assets\render-icons.ps1
$ErrorActionPreference = "Stop"
Add-Type -AssemblyName System.Drawing
$sizes = @(16, 24, 32, 48, 64, 128, 256)
$svgPath = Join-Path $PSScriptRoot "icon.svg"

$edgeCandidates = @(
    "${env:ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe",
    "$env:ProgramFiles\Microsoft\Edge\Application\msedge.exe",
    "$env:LOCALAPPDATA\Microsoft\Edge\Application\msedge.exe"
)
$edge = $edgeCandidates | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $edge) { throw "未找到 Microsoft Edge，无法渲染 SVG。请安装 Edge 后重试。" }

$tmp = Join-Path $env:TEMP "ncm-icon-render"
$prof = Join-Path $tmp "edge-profile"
New-Item -ItemType Directory -Force -Path $prof | Out-Null
$html = @"
<!doctype html><html><head><meta charset="utf-8"><style>
html,body{margin:0;padding:0;width:100%;height:100%;background:transparent;overflow:hidden}
svg{display:block;width:100vw;height:100vh}
</style></head><body>
$(Get-Content -Raw -LiteralPath $svgPath)
</body></html>
"@
$htmlPath = Join-Path $tmp "render.html"
[System.IO.File]::WriteAllText($htmlPath, $html, (New-Object System.Text.UTF8Encoding $false))
$fileUrl = "file:///" + ($htmlPath -replace '\\', '/')
$masterPng = Join-Path $tmp "master-1024.png"
Remove-Item -LiteralPath $masterPng -Force -ErrorAction SilentlyContinue

$proc = Start-Process -FilePath $edge -ArgumentList @(
    "--headless=new",
    "--user-data-dir=$prof",
    "--no-first-run",
    "--disable-gpu",
    "--hide-scrollbars",
    "--default-background-color=00000000",
    "--force-device-scale-factor=1",
    "--window-size=1024,1024",
    "--screenshot=$masterPng",
    $fileUrl
) -Wait -PassThru -NoNewWindow
if ($proc.ExitCode -ne 0 -or -not (Test-Path $masterPng)) { throw "Edge 大图渲染失败 (ExitCode=$($proc.ExitCode))" }
Write-Host "已渲染母版 master-1024.png ($((Get-Item $masterPng).Length) 字节)"

$master = [System.Drawing.Image]::FromFile($masterPng)
$attr = New-Object System.Drawing.Imaging.ImageAttributes
$attr.SetWrapMode([System.Drawing.Drawing2D.WrapMode]::TileFlipXY)
try {
    foreach ($s in $sizes) {
        $outPng = Join-Path $PSScriptRoot "icon-$s.png"
        $bmp = New-Object System.Drawing.Bitmap $s, $s
        $bmp.SetResolution(96, 96)
        $g = [System.Drawing.Graphics]::FromImage($bmp)
        $g.Clear([System.Drawing.Color]::Transparent)
        $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
        $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
        $g.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
        $destRect = New-Object System.Drawing.Rectangle 0, 0, $s, $s
        $g.DrawImage($master, $destRect, 0, 0, $master.Width, $master.Height, [System.Drawing.GraphicsUnit]::Pixel, $attr)
        $g.Dispose()
        $bmp.Save($outPng, [System.Drawing.Imaging.ImageFormat]::Png)
        $bmp.Dispose()
        Write-Host "已生成 icon-$s.png"
    }
}
finally {
    $attr.Dispose()
    $master.Dispose()
}

# 合成 ICO（PNG 压缩条目）
$icoPath = Join-Path $PSScriptRoot "app.ico"
$entries = @()
foreach ($s in $sizes) {
    $p = Join-Path $PSScriptRoot "icon-$s.png"
    $entries += ,@{ size = $s; bytes = [System.IO.File]::ReadAllBytes($p) }
}
$fs = [System.IO.File]::Create($icoPath)
$bw = New-Object System.IO.BinaryWriter $fs
$bw.Write([UInt16]0); $bw.Write([UInt16]1); $bw.Write([UInt16]$entries.Count)
$offset = 6 + 16 * $entries.Count
foreach ($e in $entries) {
    $sz = $e.size % 256
    $bw.Write([Byte]$sz); $bw.Write([Byte]$sz)
    $bw.Write([Byte]0); $bw.Write([Byte]0)
    $bw.Write([UInt16]1); $bw.Write([UInt16]32)
    $bw.Write([UInt32]$e.bytes.Length); $bw.Write([UInt32]$offset)
    $offset += $e.bytes.Length
}
foreach ($e in $entries) { $bw.Write($e.bytes) }
$bw.Close(); $fs.Close()
Write-Host "已合成 app.ico ($((Get-Item $icoPath).Length) 字节)"
