# 构建 Cclear.exe（免安装单文件）
# 用法：在 PowerShell 中执行 .\build.ps1
$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
    Write-Host '[1/3] 运行测试…' -ForegroundColor Cyan
    go test ./...
    if ($LASTEXITCODE -ne 0) { throw '测试未通过' }

    Write-Host '[2/3] 编译…' -ForegroundColor Cyan
    go build -trimpath -ldflags "-H windowsgui -s -w" -o ..\Cclear.exe .
    if ($LASTEXITCODE -ne 0) { throw '编译失败' }

    $exe = Get-Item ..\Cclear.exe
    Write-Host ("[3/3] 完成：{0} ({1:N2} MB)" -f $exe.FullName, ($exe.Length / 1MB)) -ForegroundColor Green
}
finally {
    Pop-Location
}
