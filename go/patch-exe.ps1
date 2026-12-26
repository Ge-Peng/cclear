# 给已编译的 exe 写入图标与版本信息（不依赖第三方工具，不用 go:embed syso）
# 用法：pwsh -File .\patch-exe.ps1 [-Exe ..\Cclear.exe] [-Ico .\cclear.ico]
param(
    [string]$Exe = (Join-Path $PSScriptRoot '..\Cclear.exe'),
    [string]$Ico = (Join-Path $PSScriptRoot 'cclear.ico')
)

$ErrorActionPreference = 'Stop'

Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;

public class ResPatch
{
    [DllImport("kernel32", SetLastError = true, CharSet = CharSet.Unicode)]
    public static extern IntPtr BeginUpdateResource(string fileName, bool deleteExistingResources);

    [DllImport("kernel32", SetLastError = true)]
    public static extern bool UpdateResource(IntPtr hUpdate, IntPtr lpType, IntPtr lpName, ushort wLanguage, byte[] lpData, uint cbData);

    [DllImport("kernel32", SetLastError = true)]
    public static extern bool EndUpdateResource(IntPtr hUpdate, bool fDiscard);
}
'@

# ---------- 解析 ICO ----------
$raw = [System.IO.File]::ReadAllBytes($Ico)
$count = [BitConverter]::ToUInt16($raw, 4)
if ($count -eq 0) { throw "ICO 里没有图像：$Ico" }

$images = @()
for ($i = 0; $i -lt $count; $i++) {
    $o = 6 + 16 * $i
    $w   = $raw[$o]
    $h   = $raw[$o + 1]
    $bpp = [BitConverter]::ToUInt16($raw, $o + 6)
    $len = [BitConverter]::ToUInt32($raw, $o + 8)
    $off = [BitConverter]::ToUInt32($raw, $o + 12)
    $data = New-Object byte[] $len
    [Array]::Copy($raw, $off, $data, 0, $len)
    $images += [pscustomobject]@{ W = $w; H = $h; Bpp = $bpp; Data = $data }
}

# ---------- 组装 RT_GROUP_ICON ----------
$grp = New-Object System.IO.MemoryStream
$bw = New-Object System.IO.BinaryWriter($grp)
$bw.Write([uint16]0)                 # reserved
$bw.Write([uint16]1)                 # type = icon
$bw.Write([uint16]$images.Count)
for ($i = 0; $i -lt $images.Count; $i++) {
    $im = $images[$i]
    $bw.Write([byte]$im.W)
    $bw.Write([byte]$im.H)
    $bw.Write([byte]0)               # color count
    $bw.Write([byte]0)               # reserved
    $bw.Write([uint16]1)             # planes
    $bw.Write([uint16]$im.Bpp)
    $bw.Write([uint32]$im.Data.Length)
    $bw.Write([uint16]($i + 1))      # 对应的 RT_ICON id
}
$bw.Flush()
$grpBytes = $grp.ToArray()
$bw.Dispose(); $grp.Dispose()

# ---------- 写入 exe ----------
$exePath = (Resolve-Path -LiteralPath $Exe).Path
$h = [ResPatch]::BeginUpdateResource($exePath, $true)
if ($h -eq [IntPtr]::Zero) { throw "BeginUpdateResource 失败：$([Runtime.InteropServices.Marshal]::GetLastWin32Error())" }

$lang = [uint16]0x0409
$ok = $true
try {
    for ($i = 0; $i -lt $images.Count; $i++) {
        $id = [IntPtr]($i + 1)
        $data = $images[$i].Data
        $r = [ResPatch]::UpdateResource($h, [IntPtr]3, $id, $lang, $data, [uint32]$data.Length)
        if (-not $r) { throw "写 RT_ICON $($i + 1) 失败：$([Runtime.InteropServices.Marshal]::GetLastWin32Error())" }
    }
    $r = [ResPatch]::UpdateResource($h, [IntPtr]14, [IntPtr]1, $lang, $grpBytes, [uint32]$grpBytes.Length)
    if (-not $r) { throw "写 RT_GROUP_ICON 失败：$([Runtime.InteropServices.Marshal]::GetLastWin32Error())" }
}
catch {
    $ok = $false
    $msg = $_.Exception.Message
}
finally {
    $null = [ResPatch]::EndUpdateResource($h, (-not $ok))
}
if (-not $ok) { throw $msg }

$item = Get-Item -LiteralPath $exePath
"patched: {0} ({1:N2} MB)  图标 {2} 个尺寸" -f $item.FullName, ($item.Length / 1MB), $images.Count
