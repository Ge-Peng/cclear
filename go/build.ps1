# 构建 Cclear.exe（免安装单文件）
# 用法：在 PowerShell 中执行 .\build.ps1
$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
    Write-Host '[1/4] 运行测试…' -ForegroundColor Cyan
    go test ./...
    if ($LASTEXITCODE -ne 0) { throw '测试未通过' }

    if (-not (Test-Path .\cclear.ico)) {
        Write-Host '[2/4] 生成图标…' -ForegroundColor Cyan
        & pwsh -NoProfile -File .\make-icon.ps1
    } else {
        Write-Host '[2/4] 图标已存在，跳过' -ForegroundColor DarkGray
    }

    Write-Host '[3/4] 编译…' -ForegroundColor Cyan
    go build -trimpath -ldflags "-H windowsgui -s -w" -o ..\Cclear.exe .
    if ($LASTEXITCODE -ne 0) { throw '编译失败' }

    Write-Host '[4/4] 写入图标资源…' -ForegroundColor Cyan
    & pwsh -NoProfile -File .\patch-exe.ps1

    $exe = Get-Item ..\Cclear.exe
    Write-Host ("完成：{0} ({1:N2} MB)" -f $exe.FullName, ($exe.Length / 1MB)) -ForegroundColor Green
}
finally {
    Pop-Location
}
