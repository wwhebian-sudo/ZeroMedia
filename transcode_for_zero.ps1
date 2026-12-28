param(
  [Parameter(Mandatory=$true)]
  [string]$InputFile,
  [switch]$Upload
)

if (!(Get-Command ffmpeg -ErrorAction SilentlyContinue)) {
  Write-Error "未检测到 ffmpeg，请先安装 ffmpeg 并加入 PATH。"
  exit 1
}

$base = [System.IO.Path]::GetFileNameWithoutExtension($InputFile)
$outDir = Split-Path -Parent $InputFile
if ([string]::IsNullOrEmpty($outDir)) { $outDir = "." }
$outFile = Join-Path $outDir "${base}_zero.mp4"

Write-Host "正在压制为 Cardputer Zero 专用 320x170 H.264/24fps..." -ForegroundColor Cyan
ffmpeg -y -i $InputFile `
  -vf "scale=320:170:force_original_aspect_ratio=decrease,pad=320:170:(ow-iw)/2:(oh-ih)/2:color=black" `
  -r 24 -c:v libx264 -preset veryfast -crf 24 -pix_fmt yuv420p `
  -c:a aac -b:a 96k -ac 2 -ar 48000 `
  -movflags +faststart `
  $outFile

if ($LASTEXITCODE -ne 0) {
  Write-Error "转码失败"
  exit 1
}
$sz = [math]::Round((Get-Item $outFile).Length / 1MB, 2)
Write-Host "完成：$outFile ($sz MB)" -ForegroundColor Green

if ($Upload) {
  Write-Host "正在上传到 http://192.168.31.232:8088 ..." -ForegroundColor Cyan
  curl.exe -sS -F "target=video" -F "file=@$outFile" "http://192.168.31.232:8088/api/upload"
  Write-Host "`n上传完成！" -ForegroundColor Green
}
