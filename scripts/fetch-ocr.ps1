[CmdletBinding()]
param(
    [string]$DestDir = "",
    [switch]$Force,
    [switch]$WithModels,
    [string]$DetUrl = "https://paddle-model-ecology.bj.bcebos.com/paddlex/official_inference_model/paddle3.0.0/PP-OCRv6_small_det_onnx_infer.tar",
    [string]$RecUrl = "https://paddle-model-ecology.bj.bcebos.com/paddlex/official_inference_model/paddle3.0.0/PP-OCRv6_small_rec_onnx_infer.tar",
    [string]$DictUrl = "https://paddle-model-ecology.bj.bcebos.com/paddlex/official_inference_model/paddle3.0.0/ppocrv6_dict.txt",
    [string]$RuntimeUrl = "https://pypi.tuna.tsinghua.edu.cn/packages/6d/6b/8267490476e8d4dd1883632c7e46a4634384c7ff1c35ae44edc8ab0bb7a9/onnxruntime-1.22.0-cp310-cp310-win_amd64.whl",
    [switch]$KeepTemp
)

# Optional helper: fetch external OCR files to override the embedded ones.
# mouseclick.exe already embeds PP-OCRv6 small det/rec models, the dictionary and
# the ONNX Runtime (+ VC++ runtime DLLs), and runs one-time initialization (with
# a progress prompt in the GUI) on first OCR use, so running this script is
# normally NOT required. By default it downloads only an
# external onnxruntime.dll (for replacing/updating the embedded runtime); pass
# -WithModels to also fetch external det.onnx / rec.onnx / ppocrv6_dict.txt.
# Nothing is uploaded; after running once, OCR works offline.
# All URLs or local file paths are accepted for the -...Url parameters.

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
try {
    [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
} catch {
    # Newer PowerShell/.NET may ignore or deprecate this; downloads still work.
}

function Write-Step {
    param([string]$Message)
    Write-Host "[fetch-ocr] $Message"
}

function Resolve-DefaultDestDir {
    if (-not [string]::IsNullOrWhiteSpace($env:MOUSECLICK_OCR_DIR)) {
        return $env:MOUSECLICK_OCR_DIR
    }
    if (-not [string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
        return (Join-Path $env:LOCALAPPDATA "mouseclick\ocr")
    }
    return (Join-Path (Split-Path -Parent $PSScriptRoot) "ocr")
}

function Get-File {
    param(
        [string]$Source,
        [string]$OutFile
    )
    if (Test-Path -LiteralPath $Source -PathType Leaf) {
        Copy-Item -LiteralPath $Source -Destination $OutFile -Force
        return
    }
    Write-Step "Downloading $Source"
    Invoke-WebRequest -Uri $Source -OutFile $OutFile -UseBasicParsing
}

function Expand-TarArchive {
    param(
        [string]$Archive,
        [string]$Destination
    )
    New-Item -ItemType Directory -Force -Path $Destination | Out-Null
    $tarCmd = Get-Command "tar.exe" -ErrorAction SilentlyContinue
    if ($null -eq $tarCmd) {
        throw "tar.exe was not found. Windows 10 1803+ / Windows 11 include it; otherwise extract $Archive manually."
    }
    & $tarCmd.Source -xf $Archive -C $Destination
    if ($LASTEXITCODE -ne 0) {
        throw "tar extraction failed for $Archive (exit code $LASTEXITCODE)"
    }
}

function Find-SingleFile {
    param(
        [string]$Root,
        [string]$Name
    )
    $items = @(Get-ChildItem -LiteralPath $Root -Recurse -File -Filter $Name)
    if ($items.Count -eq 0) {
        throw "$Name was not found under $Root"
    }
    return $items[0].FullName
}

function Install-ModelTar {
    param(
        [string]$Label,
        [string]$Url,
        [string]$TargetPath,
        [string]$TempRoot
    )
    if ((Test-Path -LiteralPath $TargetPath -PathType Leaf) -and (-not $Force)) {
        if ((Get-Item -LiteralPath $TargetPath).Length -gt 0) {
            Write-Step "$Label already exists: $TargetPath (use -Force to re-download)"
            return
        }
    }
    $work = Join-Path $TempRoot $Label
    New-Item -ItemType Directory -Force -Path $work | Out-Null
    $archive = Join-Path $work "$Label.tar"
    Get-File -Source $Url -OutFile $archive
    $extractDir = Join-Path $work "extract"
    Expand-TarArchive -Archive $archive -Destination $extractDir
    $onnx = Find-SingleFile -Root $extractDir -Name "inference.onnx"
    Copy-Item -LiteralPath $onnx -Destination $TargetPath -Force
    Write-Step "$Label installed: $TargetPath"
}

function Install-Dictionary {
    param(
        [string]$Url,
        [string]$TargetPath,
        [string]$TempRoot
    )
    if ((Test-Path -LiteralPath $TargetPath -PathType Leaf) -and (-not $Force)) {
        if ((Get-Item -LiteralPath $TargetPath).Length -gt 0) {
            Write-Step "Dictionary already exists: $TargetPath (use -Force to re-download)"
            return
        }
    }
    $work = Join-Path $TempRoot "dict"
    New-Item -ItemType Directory -Force -Path $work | Out-Null
    $tmp = Join-Path $work "ppocrv6_dict.txt"
    Get-File -Source $Url -OutFile $tmp
    Copy-Item -LiteralPath $tmp -Destination $TargetPath -Force
    Write-Step "Dictionary installed: $TargetPath"
}

function Install-RuntimeDll {
    param(
        [string]$Url,
        [string]$TargetDir,
        [string]$TempRoot
    )
    $targetDll = Join-Path $TargetDir "onnxruntime.dll"
    if ((Test-Path -LiteralPath $targetDll -PathType Leaf) -and (-not $Force)) {
        if ((Get-Item -LiteralPath $targetDll).Length -gt 0) {
            Write-Step "ONNX Runtime already exists: $targetDll (use -Force to re-download)"
            return
        }
    }
    $work = Join-Path $TempRoot "runtime"
    New-Item -ItemType Directory -Force -Path $work | Out-Null
    $wheel = Join-Path $work "onnxruntime.zip"
    Get-File -Source $Url -OutFile $wheel
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $extractDir = Join-Path $work "extract"
    [System.IO.Compression.ZipFile]::ExtractToDirectory($wheel, $extractDir)
    $capiDir = Join-Path $extractDir "onnxruntime\capi"
    $dll = Join-Path $capiDir "onnxruntime.dll"
    if (-not (Test-Path -LiteralPath $dll -PathType Leaf)) {
        throw "onnxruntime.dll was not found inside the runtime archive"
    }
    Copy-Item -LiteralPath $dll -Destination $targetDll -Force
    $shared = Join-Path $capiDir "onnxruntime_providers_shared.dll"
    if (Test-Path -LiteralPath $shared -PathType Leaf) {
        Copy-Item -LiteralPath $shared -Destination (Join-Path $TargetDir "onnxruntime_providers_shared.dll") -Force
    }
    Write-Step "ONNX Runtime installed: $targetDll"
}

if ([string]::IsNullOrWhiteSpace($DestDir)) {
    $DestDir = Resolve-DefaultDestDir
}
New-Item -ItemType Directory -Force -Path $DestDir | Out-Null
$DestDir = (Resolve-Path -LiteralPath $DestDir).Path

$detTarget = Join-Path $DestDir "det.onnx"
$recTarget = Join-Path $DestDir "rec.onnx"
$dictTarget = Join-Path $DestDir "ppocrv6_dict.txt"
$runtimeTarget = Join-Path $DestDir "onnxruntime.dll"

$requiredFiles = @($runtimeTarget)
if ($WithModels) {
    $requiredFiles = @($detTarget, $recTarget, $dictTarget, $runtimeTarget)
}

$allPresent = $true
foreach ($p in $requiredFiles) {
    if (-not (Test-Path -LiteralPath $p -PathType Leaf)) {
        $allPresent = $false
    } elseif ((Get-Item -LiteralPath $p).Length -le 0) {
        $allPresent = $false
    }
}
if ($allPresent -and (-not $Force)) {
    Write-Step "All requested external OCR files already exist in $DestDir"
    if ($WithModels) {
        Write-Step "det.onnx, rec.onnx, ppocrv6_dict.txt and onnxruntime.dll are ready."
    } else {
        Write-Step "onnxruntime.dll is ready (external override; embedded runtime remains the default)."
    }
    exit 0
}

$tempRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("mouseclick-ocr-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $tempRoot | Out-Null
try {
    Write-Step "Destination: $DestDir"
    Install-RuntimeDll -Url $RuntimeUrl -TargetDir $DestDir -TempRoot $tempRoot
    if ($WithModels) {
        Install-ModelTar -Label "PP-OCRv6 det" -Url $DetUrl -TargetPath $detTarget -TempRoot $tempRoot
        Install-ModelTar -Label "PP-OCRv6 rec" -Url $RecUrl -TargetPath $recTarget -TempRoot $tempRoot
        Install-Dictionary -Url $DictUrl -TargetPath $dictTarget -TempRoot $tempRoot
    } else {
        Write-Step "PP-OCRv6 models and ONNX Runtime are embedded in mouseclick.exe and released on first use."
        Write-Step "Skip external model download (pass -WithModels to fetch det.onnx / rec.onnx / ppocrv6_dict.txt)."
    }

    foreach ($p in $requiredFiles) {
        if (-not (Test-Path -LiteralPath $p -PathType Leaf)) {
            throw "Required file is missing after install: $p"
        }
        if ((Get-Item -LiteralPath $p).Length -le 0) {
            throw "Required file is empty after install: $p"
        }
    }
    Write-Step "Done. External OCR override files are ready in $DestDir"
    Write-Step "Default OCR folder matches mouseclick; set MOUSECLICK_OCR_DIR or OCRConfig.ModelDir to use another folder."
} finally {
    if ($KeepTemp) {
        Write-Step "Temporary files kept at $tempRoot"
    } else {
        Remove-Item -LiteralPath $tempRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
}
