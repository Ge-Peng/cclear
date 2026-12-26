Add-Type -AssemblyName System.Drawing

# 生成多尺寸 PNG 并打包成 ICO（几何绘制，任意尺寸都锐利）
$out = 'H:\工具\Cclear\go\cclear.ico'
$sizes = 16,24,32,48,64,128,256
$pngs = @()

function New-IconPng([int]$s) {
  $bmp = New-Object System.Drawing.Bitmap($s, $s, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
  $g.Clear([System.Drawing.Color]::Transparent)

  # 圆角方块底：深色渐变
  $r = [Math]::Max(2.0, $s * 0.22)
  $path = New-Object System.Drawing.Drawing2D.GraphicsPath
  $d = $r * 2
  $path.AddArc(0, 0, $d, $d, 180, 90)
  $path.AddArc($s - $d, 0, $d, $d, 270, 90)
  $path.AddArc($s - $d, $s - $d, $d, $d, 0, 90)
  $path.AddArc(0, $s - $d, $d, $d, 90, 90)
  $path.CloseFigure()

  $c1 = [System.Drawing.Color]::FromArgb(22, 32, 43)
  $c2 = [System.Drawing.Color]::FromArgb(11, 15, 20)
  $brush = New-Object System.Drawing.Drawing2D.LinearGradientBrush(
    (New-Object System.Drawing.Point(0,0)),
    (New-Object System.Drawing.Point(0,$s)), $c1, $c2)
  $g.FillPath($brush, $path)

  # 绿色 C 环（右侧留缺口）
  $inset = $s * 0.235
  $ringW = [Math]::Max(1.4, $s * 0.135)
  $rect = New-Object System.Drawing.RectangleF($inset, $inset, ($s - $inset*2), ($s - $inset*2))
  $pen = New-Object System.Drawing.Pen([System.Drawing.Color]::FromArgb(255,0,224,138), [single]$ringW)
  $pen.StartCap = [System.Drawing.Drawing2D.LineCap]::Round
  $pen.EndCap = [System.Drawing.Drawing2D.LineCap]::Round
  $g.DrawArc($pen, $rect, 42, 276)

  # 缺口处的小点（呼应 Cclear 的句点）
  if ($s -ge 32) {
    $dotR = $s * 0.072
    $cx = $s - $inset - ($ringW * 0.5)
    $cy = $s / 2.0
    $dot = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(255,0,224,138))
    $g.FillEllipse($dot, [single]($cx - $dotR), [single]($cy - $dotR), [single]($dotR*2), [single]($dotR*2))
    $dot.Dispose()
  }

  $g.Dispose()
  $ms = New-Object System.IO.MemoryStream
  $bmp.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png)
  $bmp.Dispose()
  $bytes = $ms.ToArray()
  $ms.Dispose()
  return ,$bytes
}

foreach ($s in $sizes) { $pngs += ,(New-IconPng $s) }

$fs = [System.IO.File]::Create($out)
$bw = New-Object System.IO.BinaryWriter($fs)
$bw.Write([uint16]0)            # reserved
$bw.Write([uint16]1)            # type = icon
$bw.Write([uint16]$sizes.Count)

$offset = 6 + 16 * $sizes.Count
for ($i = 0; $i -lt $sizes.Count; $i++) {
  $s = $sizes[$i]; $data = $pngs[$i]
  $dim = if ($s -ge 256) { 0 } else { $s }
  $bw.Write([byte]$dim)
  $bw.Write([byte]$dim)
  $bw.Write([byte]0)            # color count
  $bw.Write([byte]0)            # reserved
  $bw.Write([uint16]1)          # planes
  $bw.Write([uint16]32)         # bit count
  $bw.Write([uint32]$data.Length)
  $bw.Write([uint32]$offset)
  $offset += $data.Length
}
foreach ($data in $pngs) { $bw.Write($data) }
$bw.Flush(); $bw.Close(); $fs.Close()

"ico: $out  $((Get-Item $out).Length) bytes, sizes: $($sizes -join ',')"
