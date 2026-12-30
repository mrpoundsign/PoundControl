# Builds the native Windows D3D12/DirectWrite PoundControl-blood.exe.
# Prerequisites on Windows:
#   - Blood v0.0.26 installed (install.ps1 from https://github.com/anomalyco/blood/releases)
#   - Visual Studio Build Tools (C++ desktop workload + Windows 10/11 SDK) + LLVM/Clang 16+
$ErrorActionPreference = "Stop"

$RootDir = Resolve-Path (Join-Path $PSScriptRoot "..\..")
$BloodDir = Join-Path $RootDir "blood"
$OutBin = Join-Path $RootDir "build\bin\PoundControl-blood.exe"
$StageDir = "C:\Users\mrpou\Documents\Projects\Builds\PoundControl\rewrite_poundcontrol_blood"
$SrcMirror = Join-Path $StageDir "_src"

New-Item -ItemType Directory -Force -Path (Split-Path $OutBin) | Out-Null
New-Item -ItemType Directory -Force -Path $StageDir | Out-Null

# Keep Linux and Windows .blood/ caches separate by building from a clean NTFS mirror.
if (Get-Command robocopy -ErrorAction SilentlyContinue) {
    robocopy $BloodDir $SrcMirror /MIR /XD .blood target /NFL /NDL /NJH /NJS /NC /NS | Out-Null
    if ($LASTEXITCODE -ge 8) { throw "robocopy failed with exit code $LASTEXITCODE" }
} else {
    $SrcMirror = $BloodDir
}

# Resolve blood.exe from PATH or fall back to standard Windows install path.
$BloodExe = $null
$BloodCmd = Get-Command blood -ErrorAction SilentlyContinue
if ($BloodCmd) {
    $BloodExe = $BloodCmd.Source
} elseif ($env:LOCALAPPDATA) {
    $Fallback = Join-Path $env:LOCALAPPDATA "Programs\Blood\bin\blood.exe"
    if (Test-Path $Fallback) {
        $BloodExe = $Fallback
    }
}
if (-not $BloodExe) {
    $UserFallback = "C:\Users\mrpou\AppData\Local\Programs\Blood\bin\blood.exe"
    if (Test-Path $UserFallback) {
        $BloodExe = $UserFallback
    } else {
        throw "Could not locate blood.exe on PATH or under %LOCALAPPDATA%\Programs\Blood\bin\blood.exe"
    }
}

Push-Location $SrcMirror
try {
    Write-Host "==> Using Blood: $BloodExe"
    Write-Host "==> Fetching verified Blood dependencies..."
    & $BloodExe pkg fetch
    if ($LASTEXITCODE -ne 0) { throw "blood pkg fetch failed with exit code $LASTEXITCODE" }
    Write-Host "==> Building PoundControl-blood.exe (Windows D3D12 + DirectWrite)..."
    & $BloodExe build --release pc-desktop -o (Join-Path $StageDir "PoundControl-blood.exe")
    if ($LASTEXITCODE -ne 0) { throw "blood build failed with exit code $LASTEXITCODE" }
} finally {
    Pop-Location
}

Copy-Item -Force (Join-Path $StageDir "PoundControl-blood.exe") $OutBin

# Copy optional local runtime DLLs if present next to build/bin.
Get-ChildItem (Join-Path $RootDir "build\bin") -Filter "*.dll" -ErrorAction SilentlyContinue | ForEach-Object {
    Copy-Item -Force $_.FullName (Join-Path $StageDir $_.Name)
}

Write-Host "Built:  $OutBin"
Write-Host "Staged: $(Join-Path $StageDir 'PoundControl-blood.exe')"
Write-Host "Run it with: & '$(Join-Path $StageDir 'PoundControl-blood.exe')'"
