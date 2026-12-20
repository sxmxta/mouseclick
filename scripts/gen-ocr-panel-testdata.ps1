param(
    [int]$Count = 400,
    [string]$OutDir = "app/testdata/ocr_panel",
    [int]$Seed = 20261219
)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing

# 生成属性面板 OCR 测试数据：
#   - 内容格式对齐游戏实拍（图片1）：属性名： + 数值%（或纯整数），绿色像素字；
#   - 背景对齐游戏实拍（图片2）：近黑纹理 + 可选底部亮边；
#   - 每张图的真实属性/数值写入 manifest.json，供 Go 测试计算识别/规则匹配准确率。

$attrs = @(
    @{ n = '魔法值'; k = 'pct' }, @{ n = '冰咆哮等级'; k = 'int' }, @{ n = '魔法'; k = 'pct' },
    @{ n = '飓风破等级'; k = 'int' }, @{ n = '魔防'; k = 'pct' }, @{ n = '魔法恢复'; k = 'pct' },
    @{ n = '生命值'; k = 'pct' }, @{ n = '物防'; k = 'pct' }, @{ n = '防御'; k = 'pct' },
    @{ n = '魔御'; k = 'pct' }, @{ n = '开天斩等级'; k = 'int' }, @{ n = '裂神符等级'; k = 'int' },
    @{ n = '鞭尸几率'; k = 'pct' }, @{ n = '准确'; k = 'int' }, @{ n = '敏捷'; k = 'int' },
    @{ n = '幸运'; k = 'int' }, @{ n = '攻击速度'; k = 'pct' }, @{ n = '体力恢复'; k = 'pct' },
    @{ n = '中毒恢复'; k = 'pct' }, @{ n = '负重'; k = 'int' }, @{ n = '腕力'; k = 'int' },
    @{ n = '等级'; k = 'int' }, @{ n = '经验值'; k = 'big' }, @{ n = '暴击几率'; k = 'pct' },
    @{ n = '吸血'; k = 'pct' }, @{ n = '神圣战甲术等级'; k = 'int' }, @{ n = '幽灵盾等级'; k = 'int' },
    @{ n = '魔法盾等级'; k = 'int' }, @{ n = '烈火剑法等级'; k = 'int' }, @{ n = '逐日剑法等级'; k = 'int' },
    @{ n = '狮子吼等级'; k = 'int' }, @{ n = '护体神盾等级'; k = 'int' }, @{ n = '半月弯刀等级'; k = 'int' },
    @{ n = '野蛮冲撞等级'; k = 'int' }, @{ n = '抗拒火环等级'; k = 'int' }, @{ n = '瞬息移动等级'; k = 'int' },
    @{ n = '地狱雷光等级'; k = 'int' }, @{ n = '诱惑之光等级'; k = 'int' }, @{ n = '圣言术等级'; k = 'int' },
    @{ n = '灭天火等级'; k = 'int' }, @{ n = '流星火雨等级'; k = 'int' }, @{ n = '火墙等级'; k = 'int' },
    @{ n = '魔法盾强度'; k = 'pct' }, @{ n = '护身戒指等级'; k = 'int' }, @{ n = '开天斩伤害'; k = 'pct' }
)

function New-PanelValue([System.Random]$rng, [string]$kind) {
    switch ($kind) {
        'pct' { return ('{0}%' -f $rng.Next(2, 300)) }
        'big' { return ('{0}' -f $rng.Next(1000, 100000)) }
        default { return ('{0}' -f $rng.Next(1, 300)) }
    }
}

function Clamp-Byte([int]$v) {
    if ($v -lt 0) { return 0 }
    if ($v -gt 255) { return 255 }
    return $v
}

$root = Split-Path -Parent $PSScriptRoot
if ([System.IO.Path]::IsPathRooted($OutDir)) {
    $outPath = $OutDir
} else {
    $outPath = Join-Path $root $OutDir
}
New-Item -ItemType Directory -Path $outPath -Force | Out-Null
Get-ChildItem $outPath -Filter 'panel_*.png' -ErrorAction SilentlyContinue | Remove-Item -Force
$manifestPath = Join-Path $outPath 'manifest.json'
if (Test-Path $manifestPath) { Remove-Item $manifestPath -Force }

$cases = New-Object System.Collections.ArrayList
$started = Get-Date

for ($i = 0; $i -lt $Count; $i++) {
    $rng = [System.Random]::new($Seed + $i * 7919)

    $lineCount = 5 + $rng.Next(0, 3)
    $fontSize = 12
    if ($rng.Next(0, 100) -lt 18) { $fontSize = 13 }
    if ($rng.Next(0, 100) -lt 5) { $fontSize = 14 }
    $lineH = 18 + $rng.Next(0, 6)
    $top = 6 + $rng.Next(0, 7)
    $left = 8 + $rng.Next(0, 7)
    $plusX = 112 + $rng.Next(0, 13)
    $valueGap = 10 + $rng.Next(0, 6)
    $fullColon = $rng.Next(0, 100) -lt 82
    $withPlus = $rng.Next(0, 100) -lt 70

    $w = 300 + $rng.Next(-10, 31)
    $h = $top + $lineCount * $lineH + 14 + $rng.Next(0, 12)

    # 突出“布局固定、文字/数值随机”的特点：每张图的可见行数/字体/间距小幅变化。
    $indexes = 0..($attrs.Count - 1)
    for ($k = $indexes.Count - 1; $k -gt 0; $k--) {
        $j = $rng.Next($k + 1)
        $tmp = $indexes[$k]; $indexes[$k] = $indexes[$j]; $indexes[$j] = $tmp
    }

    $baseR = $rng.Next(8, 20); $baseG = $rng.Next(8, 20); $baseB = $rng.Next(6, 18)
    $bmp = New-Object System.Drawing.Bitmap($w, $h)
    $gfx = [System.Drawing.Graphics]::FromImage($bmp)
    $gfx.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::SingleBitPerPixelGridFit
    $gfx.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::None
    $gfx.Clear([System.Drawing.Color]::FromArgb($baseR, $baseG, $baseB))

    # 暗色斑驳纹理（对齐实拍背景），保持稀疏以兼顾 PNG 体积。
    $blotches = 100 + $rng.Next(0, 140)
    for ($k = 0; $k -lt $blotches; $k++) {
        $bx = $rng.Next($w); $by = $rng.Next($h); $bs = 1 + $rng.Next(0, 6)
        $col = [System.Drawing.Color]::FromArgb(
            25 + $rng.Next(0, 45),
            (Clamp-Byte ($baseR + $rng.Next(-4, 9))),
            (Clamp-Byte ($baseG + $rng.Next(-4, 9))),
            (Clamp-Byte ($baseB + $rng.Next(-4, 9))))
        $brush = New-Object System.Drawing.SolidBrush($col)
        $gfx.FillEllipse($brush, $bx, $by, $bs, $bs)
        $brush.Dispose()
    }
    if ($rng.Next(0, 100) -lt 35) {
        $lineY = $h - 2 - $rng.Next(0, 3)
        $pen = New-Object System.Drawing.Pen([System.Drawing.Color]::FromArgb(60 + $rng.Next(0, 60), 60 + $rng.Next(0, 50), 55, 50))
        $gfx.DrawLine($pen, 0, $lineY, $w - 1, $lineY)
        $pen.Dispose()
    }

    $green = 210 + $rng.Next(0, 46)
    $tint = 0
    if ($rng.Next(0, 100) -lt 15) { $tint = 18 }
    $font = [System.Drawing.Font]::new('SimSun', [single]$fontSize, [System.Drawing.FontStyle]::Regular, [System.Drawing.GraphicsUnit]::Pixel)
    $brushText = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb($tint, $green, 0))

    $lines = New-Object System.Collections.ArrayList
    for ($li = 0; $li -lt $lineCount; $li++) {
        $y = $top + $li * $lineH + $rng.Next(-1, 2)
        $attr = $attrs[$indexes[$li]]
        $colon = if ($fullColon) { '：' } else { ':' }
        $labelText = $attr.n + $colon
        $labelW = $gfx.MeasureString($labelText, $font).Width
        $drawPlusX = $plusX
        if ($left + $labelW + 6 -gt $drawPlusX) {
            $drawPlusX = [int][Math]::Ceiling($left + $labelW + 8)
        }
        $gfx.DrawString($labelText, $font, $brushText, [single]$left, [single]$y)
        $value = New-PanelValue $rng $attr.k
        $expected = $value
        # 模拟 OCR 把小数点插进整数（如 148% → 1.48%），真值仍是原整数。
        if ($value -match '^(\d)(\d+)(%?)$' -and $rng.Next(0, 100) -lt 8) {
            $value = $matches[1] + '.' + $matches[2] + $matches[3]
        }
        $valueX = $drawPlusX
        if ($withPlus) {
            $gfx.DrawString('+', $font, $brushText, [single]$drawPlusX, [single]$y)
            $valueX = $drawPlusX + $valueGap
        }
        $gfx.DrawString($value, $font, $brushText, [single]$valueX, [single]$y)

        $entry = [PSCustomObject]@{ attr = $attr.n; value = $expected }
        [void]$lines.Add($entry)
    }

    $brushText.Dispose()
    $font.Dispose()
    $gfx.Dispose()

    $name = 'panel_{0:D4}.png' -f ($i + 1)
    $bmp.Save((Join-Path $outPath $name), [System.Drawing.Imaging.ImageFormat]::Png)
    $bmp.Dispose()

    $case = [PSCustomObject]@{
        image  = $name
        width  = $w
        height = $h
        lines  = $lines.ToArray()
    }
    [void]$cases.Add($case)
}

$json = ConvertTo-Json -InputObject $cases.ToArray() -Depth 6
$utf8 = [System.Text.UTF8Encoding]::new($false)
[System.IO.File]::WriteAllText($manifestPath, $json, $utf8)

$elapsed = (Get-Date) - $started
Write-Output ('已生成 {0} 张面板测试图到 {1}（耗时 {2:N1}s，清单 manifest.json）' -f $Count, $outPath, $elapsed.TotalSeconds)
